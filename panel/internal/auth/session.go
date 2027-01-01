package auth

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"

	"github.com/aethyriion/aethyrwatch/panel/internal/store"
	"github.com/aethyriion/aethyrwatch/panel/internal/wire"
)

const (
	recheck  = 5 * time.Minute  // how old the provider's word about a person may be
	grace    = 30 * time.Minute // and how old while it does not answer, so that staff can act during a short outage
	answerIn = 5 * time.Second
)

// Session gives who is signed in, or an error of the store. It asks the provider again about the person when its last word is old.
func (a *Auth) Session(r *http.Request) (*store.Session, error) {
	c, err := r.Cookie(sessionCookie)
	if err != nil || c.Value == "" {
		return nil, store.ErrNone
	}
	s, err := a.Store.Session(r.Context(), c.Value, sessionIdle)
	if err != nil || s.Age < recheck {
		return s, err
	}
	// The requests that come together wait for one answer, and one that is given up must not spoil it for the others.
	v, err, _ := a.checks.Do(c.Value, func() (any, error) { return a.check(context.WithoutCancel(r.Context()), c.Value) })
	if err != nil {
		return nil, err
	}
	now := *v.(*store.Session)
	return &now, nil
}

func (a *Auth) check(ctx context.Context, cookie string) (*store.Session, error) {
	s, err := a.Store.Session(ctx, cookie, sessionIdle)
	if err != nil || s.Age < recheck {
		return s, err
	}
	name, role, err := a.ask(ctx, cookie, s)
	switch {
	case errors.Is(err, errRefused):
		if err := a.Store.EndSession(ctx, cookie); err != nil {
			return nil, err
		}
		a.Log.Warn("a session ended: the person is not in the staff any more, or signed out at the provider", "name", s.Name)
		a.tell()
		return nil, store.ErrNone
	case err != nil && s.Age < grace:
		return s, nil
	case err != nil:
		return nil, store.ErrNone // the session stays, for when the provider answers again
	}
	if err := a.Store.ConfirmSession(ctx, cookie, name, role); err != nil {
		return nil, err
	}
	if role != s.Role {
		a.Log.Warn("a session has another role now", "name", name, "role", role)
		a.tell()
	}
	s.Name, s.Role = name, role
	return s, nil
}

// ask gives the provider's word about a session's person. Any error but errRefused means that it gave none.
func (a *Auth) ask(ctx context.Context, cookie string, s *store.Session) (string, wire.Role, error) {
	a.state.Lock()
	wait := time.Now().Before(a.quiet)
	a.state.Unlock()
	if wait {
		return "", "", errors.New("the provider did not answer a moment ago")
	}
	token, err := open(cookie, s.Token)
	if err != nil {
		return "", "", errRefused
	}
	p, err := a.userinfo(ctx, token)
	if err == nil && p.Subject != s.Subject {
		return "", "", errRefused
	}
	if err == nil {
		return p.staff()
	}
	if !errors.Is(err, errRefused) {
		pause := a.Pause
		if pause == 0 {
			pause = 30 * time.Second
		}
		a.state.Lock()
		a.quiet = time.Now().Add(pause) // or every click would wait for an answer that does not come
		a.state.Unlock()
		a.Log.Error("the sign-in provider does not answer: sessions go on for a short time", "error", err)
	}
	return "", "", err
}

// userinfo reads what the provider says now. Authentik works the groups out at each request, and deletes the token when the
// person is disabled or their session there ends.
func (a *Auth) userinfo(ctx context.Context, token string) (*person, error) {
	provider, _, err := a.connect(ctx)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, provider.UserInfoEndpoint(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	res, err := (&http.Client{Timeout: answerIn, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}).Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	switch res.StatusCode {
	case http.StatusOK:
	case http.StatusUnauthorized:
		return nil, errRefused
	default: // something in front of it can answer as well
		return nil, fmt.Errorf("its userinfo address answers %d", res.StatusCode)
	}
	var p person
	if err := json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&p); err != nil {
		return nil, errors.New("its userinfo address gives no JSON")
	}
	return &p, nil
}

// BackChannel ends sessions when the provider says that a person's session there ended.
func (a *Auth) BackChannel(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !a.Tries.Allow(a.client(r)) {
		http.Error(w, "too many tries", http.StatusTooManyRequests)
		return
	}
	provider, _, err := a.connect(r.Context())
	if err != nil {
		http.Error(w, "the provider does not answer", http.StatusServiceUnavailable)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	token, err := provider.Verifier(&oidc.Config{ClientID: a.Config.ClientID}).VerifyLogout(r.Context(), r.PostFormValue("logout_token"))
	if err != nil {
		a.Log.Warn("a sign-out from the provider was refused", "error", err)
		http.Error(w, "the logout token is not valid", http.StatusBadRequest)
		return
	}
	ended, err := a.Store.EndSessions(r.Context(), token.Subject, token.SessionID)
	if err != nil {
		a.Log.Error("sessions cannot be ended", "error", err)
		http.Error(w, "the sessions cannot be ended now", http.StatusServiceUnavailable)
		return
	}
	a.Log.Info("the provider ended a person's session", "sessions", ended)
	a.tell()
}

// Changed gives a channel that is closed when any session ends or gets another role.
func (a *Auth) Changed() <-chan struct{} {
	a.state.Lock()
	defer a.state.Unlock()
	if a.changed == nil {
		a.changed = make(chan struct{})
	}
	return a.changed
}

func (a *Auth) tell() {
	a.state.Lock()
	defer a.state.Unlock()
	if a.changed != nil {
		close(a.changed)
		a.changed = nil
	}
}

// The access token is sealed with a key made from the session's cookie, which the database has only as a hash: the database
// alone, or with all of the panel's secrets, does not give the token.
func sealer(cookie string) (cipher.AEAD, error) {
	key, err := hkdf.Key(sha256.New, []byte(cookie), nil, "aethyrwatch panel: access token", 32)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCMWithRandomNonce(block)
}

func seal(cookie, token string) ([]byte, error) {
	c, err := sealer(cookie)
	if err != nil {
		return nil, err
	}
	return c.Seal(nil, nil, []byte(token), nil), nil
}

func open(cookie string, sealed []byte) (string, error) {
	c, err := sealer(cookie)
	if err != nil {
		return "", err
	}
	token, err := c.Open(nil, nil, sealed, nil)
	return string(token), err
}

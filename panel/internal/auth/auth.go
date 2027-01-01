// Package auth signs staff in through OpenID Connect and keeps their sessions.
package auth

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"log/slog"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"
	"golang.org/x/sync/singleflight"

	"github.com/aethyriion/aethyrwatch/panel/internal/config"
	"github.com/aethyriion/aethyrwatch/panel/internal/limit"
	"github.com/aethyriion/aethyrwatch/panel/internal/store"
	"github.com/aethyriion/aethyrwatch/panel/internal/wire"
)

const (
	// The browser takes a __Host- cookie only from this very host, over https, for the whole site.
	sessionCookie = "__Host-panel_session"
	loginCookie   = "__Host-panel_login"

	sessionLife = 12 * time.Hour
	sessionIdle = 2 * time.Hour
	loginLife   = 10 * time.Minute

	// CSRFHeader must carry the session's token on every change.
	CSRFHeader = "X-CSRF-Token"
)

// Auth signs people in.
type Auth struct {
	Config *config.Config
	Store  *store.Store
	Log    *slog.Logger
	Tries  *limit.Limiter
	Pause  time.Duration // between two tries while the provider does not answer; 30 seconds when it is 0

	mu       sync.Mutex
	provider *oidc.Provider
	endURL   string

	checks  singleflight.Group
	state   sync.Mutex
	quiet   time.Time     // no check before this
	changed chan struct{} // closed when a session ends or changes

	refusals limit.Budget // that went into the audit log
}

// connect finds the provider at the first sign-in, so that the panel starts without it.
func (a *Auth) connect(ctx context.Context) (*oidc.Provider, *oauth2.Config, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.provider == nil {
		// The provider reads its keys later with this context, so it must not end with the request.
		ctx = oidc.ClientContext(context.WithoutCancel(ctx), &http.Client{Timeout: answerIn})
		p, err := oidc.NewProvider(ctx, a.Config.Issuer)
		if err != nil {
			return nil, nil, err
		}
		var more struct {
			End string `json:"end_session_endpoint"`
		}
		_ = p.Claims(&more)
		a.provider, a.endURL = p, more.End
	}
	return a.provider, &oauth2.Config{ClientID: a.Config.ClientID, ClientSecret: string(a.Config.ClientSecret), Endpoint: a.provider.Endpoint(),
		RedirectURL: a.Config.PanelURL + "/auth/callback", Scopes: []string{oidc.ScopeOpenID, "profile"}}, nil
}

func setCookie(w http.ResponseWriter, name, value string, life time.Duration) {
	http.SetCookie(w, &http.Cookie{Name: name, Value: value, Path: "/", MaxAge: int(life.Seconds()), Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode})
}

func dropCookie(w http.ResponseWriter, name string) {
	http.SetCookie(w, &http.Cookie{Name: name, Path: "/", MaxAge: -1, Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode})
}

// Random gives 32 random bytes as text.
func Random() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b) // it never fails
	return base64.RawURLEncoding.EncodeToString(b)
}

// Login sends the browser to the provider. What must match on its return is in a cookie that scripts cannot read.
func (a *Auth) Login(w http.ResponseWriter, r *http.Request) {
	if !a.Tries.Allow(a.client(r)) {
		page(w, http.StatusTooManyRequests, "Too many tries", "Wait a minute, then sign in again.")
		return
	}
	_, conf, err := a.connect(r.Context())
	if err != nil {
		a.Log.Error("the sign-in provider does not answer", "error", err)
		page(w, http.StatusBadGateway, "Sign-in does not work now", "The sign-in service does not answer. Try again in a minute.")
		return
	}
	state, nonce, verifier := Random(), Random(), oauth2.GenerateVerifier()
	setCookie(w, loginCookie, strings.Join([]string{state, nonce, verifier}, "."), loginLife)
	http.Redirect(w, r, conf.AuthCodeURL(state, oidc.Nonce(nonce), oauth2.S256ChallengeOption(verifier)), http.StatusSeeOther)
}

// Callback ends a sign-in.
func (a *Auth) Callback(w http.ResponseWriter, r *http.Request) {
	if !a.Tries.Allow(a.client(r)) {
		page(w, http.StatusTooManyRequests, "Too many tries", "Wait a minute, then sign in again.")
		return
	}
	dropCookie(w, loginCookie)
	cookie := Random()
	session, err := a.finish(r, cookie)
	if errors.Is(err, errRefused) {
		a.refused(r.Context(), session)
		page(w, http.StatusForbidden, "This account cannot use the panel", "Only staff can sign in here. If you should have access, ask an admin.")
		return
	}
	if err != nil {
		a.Log.Warn("a sign-in failed", "error", err)
		page(w, http.StatusBadRequest, "The sign-in did not work", "It may have taken too long. Try again.")
		return
	}
	if err := a.Store.AddSession(r.Context(), cookie, *session); err != nil {
		a.Log.Error("a session cannot be kept", "error", err)
		page(w, http.StatusServiceUnavailable, "Sign-in does not work now", "The panel's database does not answer. Try again in a minute.")
		return
	}
	if _, err := a.Store.Audit.Add(r.Context(), store.Entry{Actor: session.Name, Subject: session.Subject, Role: session.Role, Action: "sign-in", Text: "Signed in", Result: store.OK}); err != nil {
		a.Log.Error("a sign-in is not in the audit log, so it does not count", "error", err)
		_ = a.Store.EndSession(context.WithoutCancel(r.Context()), cookie)
		page(w, http.StatusServiceUnavailable, "Sign-in does not work now", "The panel's database does not answer. Try again in a minute.")
		return
	}
	setCookie(w, sessionCookie, cookie, time.Until(session.Expires))
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

var errRefused = errors.New("not in a staff group")

// Anybody with an Authentik account can be refused as often as they like, and the audit log only grows.
var refusalRate = limit.Rate{Most: 20, Every: 30 * time.Minute}

func (a *Auth) refused(ctx context.Context, who *store.Session) {
	a.Log.Warn("a sign-in was refused: the person is in neither group", "subject", who.Subject)
	if a.refusals.Take(1, refusalRate) > 0 {
		return
	}
	if _, err := a.Store.Audit.Add(ctx, store.Entry{Actor: who.Name, Subject: who.Subject, Role: store.Visitor, Action: "sign-in", Text: "Tried to sign in",
		Detail: "the person is in neither staff group", Result: store.Failed}); err != nil {
		a.Log.Error("a refused sign-in is not in the audit log", "error", err)
	}
}

// finish gives the new session. With errRefused, it has only who the person is.
func (a *Auth) finish(r *http.Request, cookie string) (*store.Session, error) {
	c, err := r.Cookie(loginCookie)
	if err != nil {
		return nil, errors.New("there is no sign-in under way")
	}
	parts := strings.Split(c.Value, ".")
	if len(parts) != 3 || parts[0] == "" || parts[1] == "" {
		return nil, errors.New("the sign-in cookie is not valid")
	}
	state, nonce, verifier := parts[0], parts[1], parts[2]
	if !equal(r.URL.Query().Get("state"), state) {
		return nil, errors.New("the state does not match")
	}
	code := r.URL.Query().Get("code")
	if code == "" {
		return nil, errors.New("the provider sent no code")
	}
	provider, conf, err := a.connect(r.Context())
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	token, err := conf.Exchange(ctx, code, oauth2.VerifierOption(verifier))
	if err != nil {
		if e, ok := errors.AsType[*oauth2.RetrieveError](err); ok {
			return nil, errors.New("the provider refused the code: " + e.ErrorCode) // the error itself has the whole answer
		}
		return nil, errors.New("the provider did not take the code")
	}
	raw, _ := token.Extra("id_token").(string)
	id, err := provider.Verifier(&oidc.Config{ClientID: a.Config.ClientID}).Verify(ctx, raw)
	if err != nil {
		return nil, err
	}
	if !equal(id.Nonce, nonce) {
		return nil, errors.New("the nonce does not match")
	}
	var p person
	if err := id.Claims(&p); err != nil {
		return nil, err
	}
	name, role, err := p.staff()
	if err != nil {
		return &store.Session{Name: name, Subject: id.Subject}, err
	}
	sealed, err := seal(cookie, token.AccessToken)
	if err != nil {
		return nil, err
	}
	// Without its access token a session cannot be checked, so it ends no later than that.
	expires := time.Now().Add(sessionLife)
	if !token.Expiry.IsZero() && token.Expiry.Before(expires) {
		expires = token.Expiry
	}
	return &store.Session{Name: name, Role: role, CSRF: Random(), Expires: expires, Subject: id.Subject, SID: p.SID, Token: sealed}, nil
}

// person is what the provider says about somebody, in the ID token and at its userinfo address.
type person struct {
	Subject string   `json:"sub"`
	SID     string   `json:"sid"`
	Name    string   `json:"preferred_username"`
	Groups  []string `json:"groups"`
}

func (p person) staff() (string, wire.Role, error) {
	name := strings.TrimSpace(p.Name)
	if name == "" || len(name) > 64 || strings.ContainsFunc(name, func(r rune) bool { return r < ' ' || r == 0x7f }) {
		return "", "", errors.New("the provider gave no usable name")
	}
	switch {
	case slices.Contains(p.Groups, "admins"):
		return name, wire.Admin, nil
	case slices.Contains(p.Groups, "moderators"):
		return name, wire.Moderator, nil
	}
	return name, "", errRefused
}

func equal(a, b string) bool { return a != "" && subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1 }

func (a *Auth) client(r *http.Request) netip.Addr { return limit.Client(r, a.Config.ClientIP) }

// SameOrigin reports whether a browser sent the request from the panel's own pages.
func (a *Auth) SameOrigin(r *http.Request) bool { return r.Header.Get("Origin") == a.Config.PanelURL }

// MayChange checks what every change needs besides a session: our own page and the session's token.
func (a *Auth) MayChange(r *http.Request, s *store.Session) bool {
	return a.SameOrigin(r) && equal(r.Header.Get(CSRFHeader), s.CSRF)
}

// Logout ends the session. It answers with where to go to end the provider's session as well.
func (a *Auth) Logout(w http.ResponseWriter, r *http.Request) (string, error) {
	if c, err := r.Cookie(sessionCookie); err == nil {
		if err := a.Store.EndSession(r.Context(), c.Value); err != nil {
			return "", err
		}
		a.tell()
	}
	dropCookie(w, sessionCookie)
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.endURL, nil
}

// page is for the few answers that come before the app is loaded.
func page(w http.ResponseWriter, status int, title, text string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = w.Write([]byte(`<!doctype html><html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width"><title>` + title +
		`</title><link rel="stylesheet" href="/message.css"></head><body><main><h1>` + title + `</h1><p>` + text +
		`</p><a href="/auth/login">Sign in</a></main></body></html>`))
}

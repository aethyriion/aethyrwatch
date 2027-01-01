// Package fake has stand-ins for the services around the panel: for its development mode and its tests. The production build has
// none of this in it; a test checks that.
package fake

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"html"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
)

// IDP is an OpenID provider that asks for no password.
type IDP struct {
	Issuer, ClientID, ClientSecret string
	// Nonce replaces the nonce in the next tokens, for a test that the panel looks at it.
	Nonce string

	key    *rsa.PrivateKey
	mu     sync.Mutex
	people map[string][]string // who can sign in, with their groups
	codes  map[string]grant
	tokens map[string]string // the access tokens' names
	down   bool
	asked  int
}

type grant struct{ name, nonce, challenge, redirect string }

// SetGroups changes somebody's groups.
func (p *IDP) SetGroups(name string, groups ...string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.people[name] = groups
}

// Disable takes somebody's tokens away, as Authentik does when a user is disabled or their session there ends.
func (p *IDP) Disable(name string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	maps.DeleteFunc(p.tokens, func(_, of string) bool { return of == name })
}

// SetDown makes the provider answer like a proxy with nothing behind it.
func (p *IDP) SetDown(down bool) { p.mu.Lock(); defer p.mu.Unlock(); p.down = down }

// Asked counts the questions about a signed-in person.
func (p *IDP) Asked() int { p.mu.Lock(); defer p.mu.Unlock(); return p.asked }

// Tokens lists the access tokens.
func (p *IDP) Tokens() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Collect(maps.Keys(p.tokens))
}

// Sign makes a token with these claims beside the usual ones.
func (p *IDP) Sign(claims map[string]any) string {
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.RS256, Key: jose.JSONWebKey{Key: p.key, KeyID: "1"}}, nil)
	if err != nil {
		panic(err)
	}
	now := time.Now()
	all := map[string]any{"iss": p.Issuer, "aud": p.ClientID, "iat": now.Unix(), "exp": now.Add(5 * time.Minute).Unix(), "jti": rand.Text()}
	maps.Copy(all, claims)
	token, err := jwt.Signed(signer).Claims(all).Serialize()
	if err != nil {
		panic(err)
	}
	return token
}

// NewIDP makes a provider with a new key.
func NewIDP(issuer string) *IDP {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		panic(err)
	}
	return &IDP{Issuer: issuer, ClientID: "panel", ClientSecret: rand.Text(), key: key, codes: map[string]grant{}, tokens: map[string]string{},
		people: map[string][]string{"mira": {"admins"}, "ivo": {"moderators"}, "guest": {"players"}}}
}

func (p *IDP) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	answer := func(v any) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(v)
	}
	p.mu.Lock()
	down := p.down
	p.mu.Unlock()
	if down {
		http.Error(w, "no server is available", http.StatusServiceUnavailable)
		return
	}
	switch r.URL.Path {
	case "/.well-known/openid-configuration":
		answer(map[string]any{"issuer": p.Issuer, "authorization_endpoint": p.Issuer + "/authorize", "token_endpoint": p.Issuer + "/token", "userinfo_endpoint": p.Issuer + "/userinfo",
			"jwks_uri": p.Issuer + "/keys", "end_session_endpoint": p.Issuer + "/end", "id_token_signing_alg_values_supported": []string{"RS256"}})
	case "/keys":
		answer(jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{Key: &p.key.PublicKey, KeyID: "1", Algorithm: "RS256", Use: "sig"}}})
	case "/authorize":
		p.authorize(w, r)
	case "/token":
		p.token(w, r, answer)
	case "/userinfo":
		token, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		p.mu.Lock()
		name, ok := p.tokens[token]
		groups := p.people[name]
		p.asked++
		p.mu.Unlock()
		if !ok {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		answer(map[string]any{"sub": name, "preferred_username": name, "groups": groups})
	case "/end":
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprint(w, "<h1>Signed out</h1>")
	default:
		http.NotFound(w, r)
	}
}

func (p *IDP) authorize(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	who := q.Get("as")
	if q.Get("client_id") != p.ClientID || q.Get("code_challenge_method") != "S256" || q.Get("state") == "" || q.Get("nonce") == "" {
		http.Error(w, "the request is not what the panel must send", http.StatusBadRequest)
		return
	}
	p.mu.Lock()
	people := maps.Clone(p.people)
	p.mu.Unlock()
	if _, ok := people[who]; !ok {
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprint(w, "<h1>Development sign-in</h1>")
		for _, name := range []string{"mira", "ivo", "guest"} {
			q.Set("as", name)
			fmt.Fprintf(w, `<p><a href="/authorize?%s">%s %v</a></p>`, html.EscapeString(q.Encode()), name, people[name])
		}
		return
	}
	code := rand.Text()
	p.mu.Lock()
	p.codes[code] = grant{who, q.Get("nonce"), q.Get("code_challenge"), q.Get("redirect_uri")}
	p.mu.Unlock()
	http.Redirect(w, r, q.Get("redirect_uri")+"?"+url.Values{"code": {code}, "state": {q.Get("state")}}.Encode(), http.StatusSeeOther)
}

func (p *IDP) token(w http.ResponseWriter, r *http.Request, answer func(any)) {
	id, secret, ok := r.BasicAuth()
	if !ok {
		id, secret = r.FormValue("client_id"), r.FormValue("client_secret")
	}
	p.mu.Lock()
	g, known := p.codes[r.FormValue("code")]
	delete(p.codes, r.FormValue("code"))
	p.mu.Unlock()
	sum := sha256.Sum256([]byte(r.FormValue("code_verifier")))
	fits := subtle.ConstantTimeCompare([]byte(base64.RawURLEncoding.EncodeToString(sum[:])), []byte(g.challenge)) == 1
	if !known || !fits || id != p.ClientID || secret != p.ClientSecret || r.FormValue("redirect_uri") != g.redirect {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		answer(map[string]string{"error": "invalid_grant"})
		return
	}
	if p.Nonce != "" {
		g.nonce = p.Nonce
	}
	access := rand.Text()
	p.mu.Lock()
	p.tokens[access] = g.name
	groups := p.people[g.name]
	p.mu.Unlock()
	answer(map[string]any{"access_token": access, "token_type": "Bearer", "expires_in": 12 * 60 * 60, "id_token": p.Sign(map[string]any{
		"sub": g.name, "sid": "session-of-" + g.name, "nonce": g.nonce, "preferred_username": g.name, "groups": groups})})
}

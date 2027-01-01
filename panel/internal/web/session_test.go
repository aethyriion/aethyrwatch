package web_test

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/jackc/pgx/v5"
)

// older makes the sign-in service's last word about everybody older.
func (p *panel) older(by string) {
	p.t.Helper()
	db, err := pgx.Connect(p.t.Context(), p.database)
	if err != nil {
		p.t.Fatal(err)
	}
	defer db.Close(context.Background())
	if _, err := db.Exec(p.t.Context(), `UPDATE sessions SET checked = checked - $1::interval`, by); err != nil {
		p.t.Fatal(err)
	}
}

// stream opens a browser's live stream. What it gives tells the code with which the panel closes it.
func (b *person) stream() <-chan websocket.StatusCode {
	b.p.t.Helper()
	ws, _, err := websocket.Dial(b.p.t.Context(), "wss"+strings.TrimPrefix(b.p.url, "https")+"/api/live", &websocket.DialOptions{HTTPClient: b.http, HTTPHeader: http.Header{"Origin": {b.p.url}}})
	if err != nil {
		b.p.t.Fatal(err)
	}
	b.p.t.Cleanup(func() { ws.CloseNow() })
	ws.SetReadLimit(1 << 20)
	first, closed := make(chan struct{}), make(chan websocket.StatusCode, 1)
	go func() {
		for n := 0; ; n++ {
			if _, _, err := ws.Read(b.p.t.Context()); err != nil {
				closed <- websocket.CloseStatus(err)
				return
			}
			if n == 0 {
				close(first)
			}
		}
	}()
	select {
	case <-first:
	case <-time.After(10 * time.Second):
		b.p.t.Fatal("the live stream says nothing")
	}
	return closed
}

func (p *panel) closes(closed <-chan websocket.StatusCode, with websocket.StatusCode) {
	p.t.Helper()
	select {
	case code := <-closed:
		if code != with {
			p.t.Errorf("the live stream closed with %d, not %d", code, with)
		}
	case <-time.After(5 * time.Second):
		p.t.Errorf("the live stream stays open")
	}
}

func stays(t *testing.T, closed <-chan websocket.StatusCode) {
	t.Helper()
	select {
	case code := <-closed:
		t.Errorf("the live stream closed with %d", code)
	case <-time.After(300 * time.Millisecond):
	}
}

// Catches: somebody who keeps the panel, or a right in it, after Authentik took it away.
func TestStaffChanges(t *testing.T) {
	p := start(t)
	p.agent("chicago")
	mira, ivo := p.signIn("mira"), p.signIn("ivo")
	miras, ivos := mira.stream(), ivo.stream()

	// A word that is not old is not asked for again.
	for range 3 {
		if code, _ := mira.get("/api/me"); code != 200 {
			t.Fatal(code)
		}
	}
	if n := p.idp.Asked(); n != 0 {
		t.Errorf("the sign-in service was asked %d times about fresh sessions", n)
	}

	// Many requests at once are one question, and nobody gets through on the old word.
	p.idp.SetGroups("mira", "moderators")
	p.older("6 minutes")
	var wg sync.WaitGroup
	codes := make([]int, 8)
	for i := range codes {
		wg.Go(func() { codes[i], _ = mira.get("/api/audit") })
	}
	wg.Wait()
	for _, code := range codes {
		if code != 403 {
			t.Errorf("a demoted admin read the audit log: %d", code)
		}
	}
	if n := p.idp.Asked(); n != 1 {
		t.Errorf("%d questions for eight requests", n)
	}
	p.closes(miras, 4403)
	stays(t, ivos)
	if code, text := mira.get("/api/me"); code != 200 || !strings.Contains(text, `"moderator"`) {
		t.Error("the session did not go on with the lower role:", code, text)
	}

	// Out of both groups: out of the panel, for a change too.
	miras = mira.stream()
	p.idp.SetGroups("mira", "players")
	p.older("6 minutes")
	if code, _ := mira.post("/api/servers/chicago/actions/kick", `{"name":"kesk"}`); code != 401 {
		t.Error("somebody who left the staff kicked a player:", code)
	}
	p.closes(miras, 4401)
	p.idp.SetGroups("mira", "admins")
	if code, _ := mira.get("/api/me"); code != 401 {
		t.Error("an ended session came back:", code)
	}

	// A disabled user has no token any more.
	p.idp.Disable("ivo")
	p.older("6 minutes")
	if code, _ := ivo.get("/api/me"); code != 401 {
		t.Error("a disabled user is still in:", code)
	}
	p.closes(ivos, 4401)
}

// Catches: an open page, with no click in it, that keeps its stream after the person left the staff.
func TestOpenPage(t *testing.T) {
	if testing.Short() {
		t.Skip("it waits for the stream's own check")
	}
	p := start(t)
	p.agent("chicago")
	closed := p.signIn("ivo").stream()
	p.idp.SetGroups("ivo")
	p.older("6 minutes")
	select {
	case code := <-closed:
		if code != 4401 {
			t.Error(code)
		}
	case <-time.After(35 * time.Second):
		t.Error("the live stream stays open")
	}
}

// Catches: staff locked out by a short outage of Authentik, and staff let in by a long one.
func TestOutage(t *testing.T) {
	p := start(t)
	p.agent("chicago")
	mira := p.signIn("mira")
	stream := mira.stream()
	p.idp.SetDown(true)
	p.older("29 minutes")
	if code, text := mira.post("/api/servers/chicago/actions/announce", `{"text":"hello"}`); code != 200 {
		t.Error("an admin cannot act in a short outage:", code, text)
	}
	stays(t, stream)
	p.older("2 minutes")
	if code, _ := mira.get("/api/me"); code != 401 {
		t.Error("the grace time does not end:", code)
	}
	if code, _ := mira.post("/api/servers/chicago/actions/announce", `{"text":"hello"}`); code != 401 {
		t.Error("the grace time does not end for a change:", code)
	}
	// The outage is over: the same session goes on, and with what is true now.
	p.idp.SetGroups("mira", "moderators")
	p.idp.SetDown(false)
	if code, text := mira.get("/api/me"); code != 200 || !strings.Contains(text, `"moderator"`) {
		t.Error("the session did not go on after the outage:", code, text)
	}
}

func TestBackChannelLogout(t *testing.T) {
	p := start(t)
	p.agent("chicago")
	event := map[string]any{"http://schemas.openid.net/event/backchannel-logout": map[string]any{}}
	send := func(token string) int {
		t.Helper()
		res, err := client(nil).PostForm(p.url+"/auth/backchannel-logout", url.Values{"logout_token": {token}})
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return res.StatusCode
	}
	mira, ivo := p.signIn("mira"), p.signIn("ivo")
	miras, ivos := mira.stream(), ivo.stream()
	for name, claims := range map[string]map[string]any{
		"no event":         {"sid": "session-of-mira"},
		"nobody":           {"events": event},
		"another client":   {"sid": "session-of-mira", "events": event, "aud": "grafana"},
		"another provider": {"sid": "session-of-mira", "events": event, "iss": "https://evil.example"},
		"an old one":       {"sid": "session-of-mira", "events": event, "exp": time.Now().Add(-time.Hour).Unix()},
		"an ID token":      {"sid": "session-of-mira", "events": event, "nonce": "x"},
	} {
		if code := send(p.idp.Sign(claims)); code != 400 {
			t.Errorf("%s: %d", name, code)
		}
	}
	if code := send("x"); code != 400 {
		t.Error("no token at all:", code)
	}
	stays(t, miras)
	if code := send(p.idp.Sign(map[string]any{"sub": "mira", "sid": "session-of-mira", "events": event})); code != 200 {
		t.Error("a right one:", code)
	}
	p.closes(miras, 4401)
	if code, _ := mira.get("/api/me"); code != 401 {
		t.Error("the session goes on:", code)
	}
	stays(t, ivos)
	if code := send(p.idp.Sign(map[string]any{"sub": "ivo", "events": event})); code != 200 {
		t.Error("with the person alone:", code)
	}
	p.closes(ivos, 4401)
}

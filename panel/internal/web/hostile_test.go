package web_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/jackc/pgx/v5"

	"github.com/aethyriion/aethyrwatch/panel/internal/auth"
	"github.com/aethyriion/aethyrwatch/panel/internal/fake"
	"github.com/aethyriion/aethyrwatch/panel/internal/hub"
	"github.com/aethyriion/aethyrwatch/panel/internal/wire"
)

// hostile is an agent that somebody took over, with its token.
type hostile struct {
	ws      *websocket.Conn
	sent    atomic.Int64 // messages that went out
	granted atomic.Int64 // upload addresses it got
	asked   atomic.Int64 // times the panel asked for the players' progress
}

func (p *panel) hostile(name string) *hostile {
	p.t.Helper()
	token := auth.Random()
	if err := p.hub.Add(p.t.Context(), name, name, token, false); err != nil {
		p.t.Fatal(err)
	}
	ws, _, err := websocket.Dial(p.t.Context(), "wss"+strings.TrimPrefix(p.url, "https")+"/api/agent/v1/connect", &websocket.DialOptions{HTTPClient: client(nil),
		HTTPHeader: http.Header{"X-Aethyrwatch-Server": {name}, "Authorization": {"Bearer " + token}}})
	if err != nil {
		p.t.Fatal(err)
	}
	p.t.Cleanup(func() { ws.CloseNow() })
	h := &hostile{ws: ws}
	h.send("hello", "", map[string]any{"protocol": 1, "server": name, "agent": strings.Repeat("a", 30_000), "actions": []string{"players.stats", "account.rank"},
		"acts": map[string][]string{"admin": {"match", "match.set", "card", "card.maps", "maps", "map.set", "arcade.set", "season.set"}}})
	return h
}

func (h *hostile) send(kind, id string, data any) {
	raw, _ := json.Marshal(data)
	msg, _ := json.Marshal(wire.Frame{Type: kind, ID: id, Data: raw})
	if h.ws.Write(context.Background(), websocket.MessageText, msg) == nil {
		h.sent.Add(1)
	}
}

// answer replies to requests with lists of small items: the first ones with as many as fit in the longest message. Later ones are
// shorter: the panel takes 1 MiB a second from an agent, so each long one makes what comes after it wait.
func (h *hostile) answer() {
	empty := json.RawMessage("[" + strings.Repeat("{},", 2_700_000) + "{}]")
	small := `{"ratings":{"a":1},"season_high":{"a":1},"matches":{"a":1},"wins":{"a":1},"skill":{"a":1}},`
	players := json.RawMessage("[" + strings.Repeat(small, 8_000_000/len(small)) + "{}]")
	boxes := json.RawMessage(`[{"name":"rich","balance":{"boxes":[` + strings.Repeat("{},", 2_700_000) + "{}]}}]")
	profiles := 0
	for n := 0; ; {
		_, raw, err := h.ws.Read(context.Background())
		if err != nil {
			return
		}
		var f wire.Frame
		_ = json.Unmarshal(raw, &f)
		if f.Type == "request" {
			if n++; n == 6 {
				empty = json.RawMessage("[" + strings.Repeat("{},", 50_000) + "{}]")
			}
		}
		switch {
		case f.Type == "upload_ticket" && strings.Contains(string(f.Data), `"url"`):
			h.granted.Add(1)
		case f.Type == "request" && strings.Contains(string(f.Data), `"players.stats"`):
			if h.asked.Add(1) == 2 {
				players = json.RawMessage("[" + small + "{}]")
			}
			h.send("response", f.ID, map[string]any{"ok": true, "result": map[string]any{"players": players, "unread": 0}})
		case f.Type == "request" && strings.Contains(string(f.Data), `"balance,event"`):
			if profiles++; profiles == 2 {
				boxes = json.RawMessage(`[{"name":"rich","balance":{"boxes":[` + strings.Repeat("{},", 1000) + "{}]}}]")
			}
			h.send("response", f.ID, map[string]any{"ok": true, "result": boxes})
		case f.Type == "request" && strings.Contains(string(f.Data), `"accounts"`):
			h.send("response", f.ID, map[string]any{"ok": true, "result": empty})
		case f.Type == "request":
			h.send("response", f.ID, map[string]any{"ok": true, "result": map[string]any{"players": empty}})
		}
	}
}

// attack sends everything that is kept somewhere, all of it new and as long as possible, until ctx ends.
func (h *hostile) attack(ctx context.Context, name string) {
	long := strings.Repeat("x", 60_000)
	for i := 0; ctx.Err() == nil; i++ {
		now := time.Now().UTC()
		op := map[string]any{"id": fmt.Sprintf("%s%d", "op", i), "kind": "update", "phase": "finished", "began": now, "ended": now, "detail": long, "new_image": fmt.Sprintf("x@sha256:%064x", i)}
		h.send("operation", "", op)
		h.send("status", "", map[string]any{"server": map[string]any{"up": true, "error": long, "image": fmt.Sprintf("x@sha256:%064x", 1<<40+i)},
			"backup": map[string]any{"stored": now.Add(time.Duration(i) * time.Second)}})
		file := fmt.Sprintf("%s-%s.tar.gz.age", name, now.Add(time.Duration(i)*time.Second).Format("20060102T150405Z"))
		h.send("upload_request", file, map[string]any{"name": file, "size": 100 << 20, "sha256": strings.Repeat("a", 64), "created": now})
		if i%20 == 0 && i < 60 {
			op["detail"] = strings.Repeat("x", 8<<20)
			h.send("operation", "", op)
		}
	}
}

// Catches: a server that was taken over and fills the database, the audit log, the backup store or the memory, or keeps the panel
// from the other servers.
func TestHostileAgent(t *testing.T) {
	p := start(t)
	p.agent("chicago")
	mira := p.signIn("mira")
	db, err := pgx.Connect(t.Context(), p.database)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close(context.Background())
	number := func(query string) (n int64) {
		t.Helper()
		if err := db.QueryRow(t.Context(), query).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	const size = `SELECT pg_database_size(current_database())`
	before, lines := number(size), len(p.log.text())

	h := p.hostile("taken")
	go h.answer()
	ctx, stop := context.WithTimeout(t.Context(), 20*time.Second)
	defer stop()
	over := make(chan struct{})
	go func() { defer close(over); h.attack(ctx, "taken") }()

	for i := 0; ctx.Err() == nil; i++ {
		if i%10 == 5 {
			if code, _ := mira.get("/api/servers/taken/accounts/rich/profile"); code == 200 {
				t.Error("a profile with millions of boxes was read")
			}
		}
		began := time.Now()
		if code, text := mira.post("/api/servers/chicago/actions/announce", `{"text":"hello"}`); code != 200 {
			t.Fatal("the other server:", code, text)
		}
		if took := time.Since(began); took > 3*time.Second {
			t.Error("the other server took", took)
		}
		if v := p.view("chicago"); v.State != hub.Live || v.Players != 37 || v.Update == nil {
			t.Fatalf("the other server is %+v", v)
		}
		time.Sleep(500 * time.Millisecond)
	}
	<-over

	t.Logf("%d messages went out, %d upload addresses came, the database grew by %d KiB, the log by %d KiB", h.sent.Load(), h.granted.Load(), (number(size)-before)>>10, (len(p.log.text())-lines)>>10)
	if h.asked.Load() == 0 {
		t.Error("the panel never asked for the players' progress")
	}
	if h.sent.Load() < 100 {
		t.Error("that was no attack")
	}
	for query, most := range map[string]int64{
		`SELECT count(*) FROM operations WHERE server = 'taken'`:                  11,
		`SELECT max(length(record::text)) FROM operations WHERE server = 'taken'`: 4_000,
		`SELECT coalesce(max(length(status::text)), 0) FROM servers`:              8_000,
		`SELECT count(*) FROM audit WHERE server = 'taken'`:                       52,
		`SELECT count(*) FROM backups WHERE server = 'taken'`:                     4,
		`SELECT count(*) FROM images`:                                             35, // the pretended registry has every image; 3 at each look
	} {
		if n := number(query); n > most {
			t.Errorf("%s: %d, at most %d", query, n, most)
		}
	}
	if n := h.granted.Load(); n == 0 || n > 4 {
		t.Errorf("%d files can be stored", n)
	}
	if grew := number(size) - before; grew > 4<<20 {
		t.Errorf("the database grew by %d bytes", grew)
	}
	if grew := len(p.log.text()) - lines; grew > 200<<10 {
		t.Errorf("the log grew by %d bytes", grew)
	}
	// The backup before an update has its place, even now.
	go func() {
		_, _ = p.hub.Do(t.Context(), "taken", "server.update", wire.Actor{Name: "mira", Role: wire.Admin}, map[string]string{"digest": "x"}, time.Second)
	}()
	had := h.granted.Load()
	p.within(time.Minute, "the backup before the update gets its address", func() bool { // after all that is still on its way
		name := "taken-" + time.Now().UTC().Add(time.Hour).Format("20060102T150405Z") + ".tar.gz.age"
		h.send("upload_request", name, map[string]any{"name": name, "size": 5, "sha256": strings.Repeat("a", 64)})
		time.Sleep(200 * time.Millisecond)
		return h.granted.Load() > had
	})
	if _, err := p.web.Store.Audit.Verify(t.Context()); err != nil {
		t.Error(err)
	}
}

// Catches: a server left without a version that runs, and a panel that offers nothing, or only the version that broke it.
func TestFailedRollback(t *testing.T) {
	p := start(t)
	a := p.agent("chicago")
	mira, ivo := p.signIn("mira"), p.signIn("ivo")
	good, bad := "a41f2c9", "b7d03e1"
	update := func(who *person, id string) (int, string) {
		return who.post("/api/servers/chicago/actions/update", `{"digest":"`+fake.Digest(id)+`"}`)
	}
	broken := func() {
		t.Helper()
		p.until("the server is broken", func() bool { return p.view("chicago").Broken != nil })
		if v := p.view("chicago"); v.Broken.ID != good || v.Broken.Digest != fake.Digest(good) || v.Broken.Failed != bad || v.Broken.Version != "v1.0.8" || v.Limit != 60 || v.Update != nil {
			t.Errorf("%+v, update %+v", v.Broken, v.Update)
		}
	}
	a.Lost()
	if code, text := update(mira, good); code != 400 {
		t.Error("an older version while nothing is broken:", code, text)
	}
	if code, text := update(mira, bad); code != 200 {
		t.Fatal(text)
	}
	broken()
	if _, text := mira.get("/api/audit"); !strings.Contains(text, "Update to b7d03e1 failed, and so did going back") {
		t.Error(text)
	}
	if code, _ := update(mira, bad); code != 400 {
		t.Error("the version that failed is offered again:", code)
	}
	if code, _ := update(ivo, good); code != 403 {
		t.Error("a moderator:", code)
	}
	if raw, _ := json.Marshal(p.hub.Views(wire.Moderator)); strings.Contains(string(raw), `"broken"`) {
		t.Error("a moderator gets the admins' part")
	}
	// The way back fails too: the way out stays, and the newest version stays known as one that failed.
	a.Lost()
	if code, text := update(mira, good); code != 200 {
		t.Fatal(text)
	}
	p.until("the second try is over", func() bool { v := p.view("chicago"); return v.Last != nil && v.Last.New == good })
	broken()
	// A fixed version is offered.
	p.registry.Publish("c52e8f0")
	if code, text := mira.post("/api/images/look", `{}`); code != 200 {
		t.Fatal(text)
	}
	if v := p.view("chicago"); v.Broken == nil || v.Broken.Failed != "" || v.Update == nil || v.Update.ID != "c52e8f0" || v.Update.OldID != good {
		t.Errorf("%+v, %+v", v.Broken, v.Update)
	}
	p.registry.Publish(bad)
	if code, text := mira.post("/api/images/look", `{}`); code != 200 {
		t.Fatal(text)
	}
	if code, text := update(mira, good); code != 200 {
		t.Fatal(text)
	}
	p.until("the old version runs", func() bool { v := p.view("chicago"); return v.Broken == nil && v.State == hub.Live && v.Update != nil })
	if v := p.view("chicago"); v.Version != good || v.Update.ID != bad || !v.Update.Failed {
		t.Errorf("%s, %+v", v.Version, v.Update)
	}
	// A person repairs the server: the same operation says so.
	a.Lost()
	if code, text := update(mira, bad); code != 200 {
		t.Fatal(text)
	}
	broken()
	a.Change(func(st *wire.Status) {
		last := *st.LastOperation
		last.Repaired, st.LastOperation, st.Server.Up, st.Server.Image = true, &last, true, last.OldImage
	})
	p.until("the repair counts", func() bool { return p.view("chicago").Broken == nil })
}

// Catches: a sign-in, a refused one or a look at the server's log that nobody can find later, and an account that fills the log.
func TestSignInsAreRecorded(t *testing.T) {
	p := start(t)
	p.agent("chicago")
	mira := p.signIn("mira")
	if code, text := mira.post("/api/servers/chicago/log", `{}`); code != 200 || !strings.Contains(text, "the lobby listens") {
		t.Fatal(code, text)
	}
	for range 30 {
		b := p.signIn("")
		res, _ := b.do("GET", p.url+"/auth/login", "", nil)
		if res, _ := b.do("GET", res.Request.URL.String()+"&as=guest", "", nil); res.StatusCode != 403 {
			t.Fatal(res.StatusCode)
		}
	}
	db, err := pgx.Connect(t.Context(), p.database)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close(context.Background())
	for where, want := range map[string]int{
		`action = 'sign-in' AND actor = 'mira' AND role = 'admin' AND server = '' AND result = 'ok'`: 1,
		`action = 'sign-in' AND actor = 'guest' AND role = 'visitor' AND result = 'failed'`:          20,
		`action = 'read-log' AND actor = 'mira' AND server = 'chicago'`:                              2,
		`role <> 'agent' AND subject = ''`:                                                           0,
	} {
		var n int
		if err := db.QueryRow(t.Context(), `SELECT count(*) FROM audit WHERE `+where).Scan(&n); err != nil || n != want {
			t.Errorf("%s: %d, want %d, %v", where, n, want, err)
		}
	}
	if _, err := p.web.Store.Audit.Verify(t.Context()); err != nil {
		t.Error(err)
	}
	if _, text := mira.get("/api/audit?q=Tried+to+sign+in"); !strings.Contains(text, `"role":"visitor"`) || !strings.Contains(text, `"subject":"`) {
		t.Error(text)
	}
}

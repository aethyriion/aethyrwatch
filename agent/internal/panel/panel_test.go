package panel

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/aethyriion/aethyrwatch/agent/internal/backup"
	"github.com/aethyriion/aethyrwatch/agent/internal/operation"
	"github.com/aethyriion/aethyrwatch/agent/internal/policy"
	"github.com/aethyriion/aethyrwatch/agent/internal/profile"
	"github.com/aethyriion/aethyrwatch/agent/internal/redact"
	"github.com/aethyriion/aethyrwatch/agent/internal/status"
)

const (
	code     = "magenta-otter-42"
	password = "correct horse battery"
	token    = "0123456789abcdef0123456789abcdef"
)

type fake struct {
	mu        sync.Mutex
	acts      []string
	passwords []string
	busy      bool
	noList    bool
	masks     bool              // the settings have <set> in place of the code, as OpenWatch's do
	kept      map[string]string // the server's own file; nil: it cannot be read
	made      time.Time         // the newest backup
	erased    int               // how many acts had run when the leftovers were erased
}

func (f *fake) Call(_ context.Context, act string, args map[string]string) (json.RawMessage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch act {
	case "settings":
		if f.noList {
			return nil, errors.New("broken")
		}
		shown := code
		if f.masks {
			shown = "<set>"
		}
		return json.RawMessage(`{"settings":[{"name":"OW174_SIGNUP_CODE","value":"` + shown + `"},{"name":"OW174_CHAT_STAR","value":"noob"}]}`), nil
	case "log.tail":
		f.acts = append(f.acts, act)
		return json.RawMessage(`{"lines":[{"text":"a sign-up with ` + code + `"},{"text":"[lobby #1 Mira] [whisper] Mira -> Alpha: 3 characters"}]}`), nil
	case "account.kick":
		f.acts = append(f.acts, act)
		return nil, errors.New("no account " + args["name"] + " " + code)
	}
	f.acts = append(f.acts, act)
	return json.RawMessage(`"done"`), nil
}

func (f *fake) SetPassword(_ context.Context, name string, p []byte, create bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.passwords = append(f.passwords, name+"/"+string(p))
	if name == "Taken" {
		return errors.New("cannot make it with " + string(p))
	}
	return nil
}

func (f *fake) Start(_ context.Context, kind operation.Kind, digest, actor string, now bool) (operation.Record, error) {
	return operation.Record{ID: "op", Kind: kind, NewImage: digest, Actor: actor}, nil
}
func (f *fake) Cancel() error { return nil }
func (f *fake) Busy() bool    { return f.busy }

// panel is a panel with one agent connected to it.
type panel struct {
	t    *testing.T
	conn *websocket.Conn
	log  *bytes.Buffer
	n    int
}

func connect(t *testing.T, f *fake) (*panel, *Agent) {
	t.Helper()
	conns := make(chan *websocket.Conn, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+token || r.Header.Get("X-Aethyrwatch-Server") != "chicago" {
			t.Error("the agent did not name itself")
		}
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		c.SetReadLimit(maxOutgoing)
		conns <- c
		<-r.Context().Done()
	}))

	t.Cleanup(srv.Close)
	log := &bytes.Buffer{}
	a := &Agent{URL: "ws" + strings.TrimPrefix(srv.URL, "http"), Token: token, Server: "chicago", Version: "test", Acts: f, Accounts: f, Operations: f,
		Kept: func() (map[string]string, error) {
			if f.kept == nil {
				return nil, errors.New("no file")
			}
			return f.kept, nil
		},
		Backup: func(context.Context) (backup.File, error) { return backup.File{Name: "b"}, nil },
		Report: func(context.Context) status.Report { return status.Report{} },
		Made:   func() time.Time { f.mu.Lock(); defer f.mu.Unlock(); return f.made },
		Erase:  func() { f.mu.Lock(); defer f.mu.Unlock(); f.erased = len(f.acts) },
		Players: func() (profile.Players, error) {
			return profile.Players{Players: []profile.Player{{Account: "Alpha", Level: 7}}, Unread: 1}, nil
		},
		Rank: func(name string) (profile.Rank, error) {
			return profile.Rank{Season: 32, Ratings: map[string]int{"tank": 2100}}, nil
		},
		Redact: &redact.Redactor{}, Log: slog.New(slog.NewTextHandler(log, nil))}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); _ = a.Run(ctx) }()
	t.Cleanup(func() { cancel(); <-done })
	p := &panel{t: t, conn: <-conns, log: log}
	if hello := p.read("hello"); !strings.Contains(string(hello.Data), `"server.update"`) {
		t.Errorf("hello: %s", hello.Data)
	}
	for ready := false; !ready; time.Sleep(time.Millisecond) { // the agent keeps the connection for Ticket just after its hello
		a.mu.Lock()
		ready = a.conn != nil
		a.mu.Unlock()
		if t.Context().Err() != nil {
			t.Fatal("the agent did not keep the connection")
		}
	}
	return p, a
}

// read gives the next message of a type.
func (p *panel) read(kind string) Frame {
	p.t.Helper()
	ctx, cancel := context.WithTimeout(p.t.Context(), 5*time.Second)
	defer cancel()
	for {
		_, raw, err := p.conn.Read(ctx)
		if err != nil {
			p.t.Fatalf("waiting for %s: %v", kind, err)
		}
		var f Frame
		if err := json.Unmarshal(raw, &f); err != nil {
			p.t.Fatal(err)
		}
		if f.Type == kind {
			return f
		}
	}
}

func (p *panel) send(f any) {
	p.t.Helper()
	raw, _ := json.Marshal(f)
	if err := p.conn.Write(p.t.Context(), websocket.MessageText, raw); err != nil {
		p.t.Fatal(err)
	}
}

type answer struct {
	OK, Sensitive bool
	Error         string
	raw           string
}

func (p *panel) ask(role policy.Role, action string, args any) answer {
	p.t.Helper()
	p.n++
	return p.askAs(strings.Repeat("i", p.n), time.Now().Add(time.Minute), role, action, args)
}

func (p *panel) askAs(id string, expires time.Time, role policy.Role, action string, args any) answer {
	p.t.Helper()
	raw, _ := json.Marshal(args)
	data, _ := json.Marshal(Request{Action: action, Actor: Actor{Name: "mira", Role: role}, Expires: expires, Args: raw})
	p.send(Frame{Type: "request", ID: id, Data: data})
	f := p.read("response")
	if f.ID != id {
		p.t.Fatalf("the answer is for %q", f.ID)
	}
	a := answer{raw: string(f.Data)}
	if err := json.Unmarshal(f.Data, &a); err != nil {
		p.t.Fatal(err)
	}
	return a
}

type obj = map[string]any

func TestSecretsOnlyInTheirOwnRead(t *testing.T) {
	f := &fake{}
	p, a := connect(t, f)
	for _, ask := range []obj{
		{"act": "settings"}, {"act": "log.tail"}, {"act": "account.kick", "args": obj{"name": "Alpha"}},
		{"act": "setting.set", "args": obj{"name": "OW174_SIGNUP_CODE", "value": "a-new-code"}},
	} {
		if got := p.ask(policy.Admin, "act", ask); strings.Contains(got.raw, code) || strings.Contains(got.raw, "a-new-code") || got.Sensitive {
			t.Errorf("%v shows the code: %s", ask, got.raw)
		}
	}
	if got := p.ask(policy.Moderator, "secrets.read", nil); got.OK || strings.Contains(got.raw, code) {
		t.Errorf("a moderator got %s", got.raw)
	}
	if got := p.ask(policy.Admin, "secrets.read", nil); !got.OK || !got.Sensitive || !strings.Contains(got.raw, code) {
		t.Errorf("an admin got %s", got.raw)
	}
	a.Tell(operation.Record{Detail: "it said " + code})
	if got := p.read("operation"); strings.Contains(string(got.Data), code) {
		t.Errorf("an operation shows the code: %s", got.Data)
	}
	if strings.Contains(p.log.String(), code) || strings.Contains(p.log.String(), "a-new-code") {
		t.Error("the agent's log shows the code")
	}
}

// Catches: "<set>" shown as if it were the code, and the code in a log that the server did not mask.
func TestMaskedCode(t *testing.T) {
	p, _ := connect(t, &fake{masks: true, kept: map[string]string{"OW174_SIGNUP_CODE": code}})
	if got := p.ask(policy.Admin, "secrets.read", nil); !got.OK || !got.Sensitive || !strings.Contains(got.raw, code) {
		t.Errorf("an admin got %s", got.raw)
	}
	if got := p.ask(policy.Admin, "act", obj{"act": "log.tail"}); !got.OK || strings.Contains(got.raw, code) {
		t.Errorf("the log shows the code: %s", got.raw)
	}
	if got := p.ask(policy.Moderator, "secrets.read", nil); got.OK || strings.Contains(got.raw, code) {
		t.Errorf("a moderator got %s", got.raw)
	}
	p, a := connect(t, &fake{masks: true})
	if got := p.ask(policy.Admin, "secrets.read", nil); got.OK || !strings.Contains(got.Error, "cannot be read") {
		t.Errorf("without the file, an admin got %s", got.raw)
	}
	if text := a.Redact.Text("it is <set> now"); text != "it is <set> now" {
		t.Errorf("the mask itself counts as a secret: %s", text)
	}
}

func TestNothingIsShownWhenTheSecretsAreUnknown(t *testing.T) {
	f := &fake{noList: true}
	p, _ := connect(t, f)
	if got := p.ask(policy.Admin, "act", obj{"act": "log.tail"}); got.OK || strings.Contains(got.raw, code) {
		t.Errorf("got %s", got.raw)
	}
}

func TestRank(t *testing.T) {
	p, _ := connect(t, &fake{})
	if got := p.ask(policy.Moderator, "players.stats", obj{}); got.OK {
		t.Error("a moderator reads everybody's figures")
	}
	if got := p.ask(policy.Admin, "players.stats", obj{}); !got.OK || !strings.Contains(got.raw, `"account":"Alpha"`) || !strings.Contains(got.raw, `"unread":1`) {
		t.Error(got.raw)
	}
	if got := p.ask(policy.Moderator, "account.rank", obj{"name": "Alpha"}); got.OK || strings.Contains(got.raw, "2100") {
		t.Errorf("a moderator got %s", got.raw)
	}
	if got := p.ask(policy.Admin, "account.rank", obj{"name": "Alpha", "file": "x"}); got.OK {
		t.Errorf("an unknown argument was taken: %s", got.raw)
	}
	if got := p.ask(policy.Admin, "account.rank", obj{"name": "Alpha"}); !got.OK || !strings.Contains(got.raw, `{"ratings":{"tank":2100},"season":32}`) {
		t.Errorf("an admin got %s", got.raw)
	}
}

func TestPasswords(t *testing.T) {
	f := &fake{}
	p, _ := connect(t, f)
	if got := p.ask(policy.Moderator, "account.create", obj{"name": "Alpha", "password": password}); got.OK {
		t.Error("a moderator made an account")
	}
	if got := p.ask(policy.Admin, "account.create", obj{"name": "Alpha", "password": password}); !got.OK || strings.Contains(got.raw, password) {
		t.Errorf("got %s", got.raw)
	}
	if got := p.ask(policy.Admin, "account.password", obj{"name": "Taken", "password": password}); got.OK || strings.Contains(got.raw, password) {
		t.Errorf("got %s", got.raw)
	}
	if len(f.passwords) != 2 || len(f.acts) != 0 {
		t.Errorf("passwords %v, acts %v", f.passwords, f.acts)
	}
	if strings.Contains(p.log.String(), password) {
		t.Error("the agent's log shows the password")
	}
}

func TestRefusals(t *testing.T) {
	f := &fake{}
	p, _ := connect(t, f)
	kick := obj{"act": "players"}
	in := func(d time.Duration) time.Time { return time.Now().Add(d) }
	for name, got := range map[string]answer{
		"unknown action":   p.askAs("a", in(time.Minute), policy.Admin, "shell", obj{"cmd": "id"}),
		"no id":            p.askAs("", in(time.Minute), policy.Admin, "act", kick),
		"late":             p.askAs("b", in(-time.Second), policy.Admin, "act", kick),
		"no expiry":        p.askAs("c", time.Time{}, policy.Admin, "act", kick),
		"far expiry":       p.askAs("d", in(time.Hour), policy.Admin, "act", kick),
		"unknown role":     p.askAs("e", in(time.Minute), "root", "act", kick),
		"unlisted act":     p.askAs("f", in(time.Minute), policy.Admin, "act", obj{"act": "addon.on"}),
		"unknown argument": p.askAs("g", in(time.Minute), policy.Admin, "server.update", obj{"digest": "x", "image": "evil"}),
		"moderator update": p.askAs("h", in(time.Minute), policy.Moderator, "server.update", obj{"digest": "x"}),
	} {
		if got.OK || got.Error == "" {
			t.Errorf("%s: %s", name, got.raw)
		}
	}
	if len(f.acts) != 0 {
		t.Errorf("these ran: %v", f.acts)
	}
	if got := p.askAs("once", in(time.Minute), policy.Moderator, "act", kick); !got.OK {
		t.Errorf("a good request: %s", got.raw)
	}
	if got := p.askAs("once", in(time.Minute), policy.Moderator, "act", kick); got.OK {
		t.Error("a request ran twice")
	}
	f.busy = true
	if got := p.ask(policy.Admin, "act", obj{"act": "login.set", "args": obj{"limit": "5"}}); got.OK {
		t.Error("the limit was changed under an operation")
	}
}

func TestDeletedAccountsAreErased(t *testing.T) {
	f := &fake{}
	p, _ := connect(t, f)
	ask := obj{"act": "account.delete", "args": obj{"name": "Alpha"}}
	if got := p.ask(policy.Moderator, "act", ask); got.OK || f.erased != 0 {
		t.Errorf("a moderator: %s", got.raw)
	}
	if got := p.ask(policy.Admin, "act", ask); !got.OK || f.erased != 1 { // after the act, and before the answer
		t.Errorf("%s, erased after %d acts", got.raw, f.erased)
	}
	f.busy = true
	if got := p.ask(policy.Admin, "act", ask); got.OK || len(f.acts) != 1 {
		t.Error("an account was deleted under an operation, which may roll back")
	}
}

func TestEveryAccountNeedsAFreshBackup(t *testing.T) {
	f := &fake{}
	p, _ := connect(t, f)
	level, sr := obj{"act": "level.all", "args": obj{"level": "5"}}, obj{"act": "sr.all", "args": obj{"queue": "all", "sr": "2500"}}
	set := func(at time.Time) { f.mu.Lock(); defer f.mu.Unlock(); f.made = at }
	for name, at := range map[string]time.Time{"none": {}, "an old one": time.Now().Add(-16 * time.Minute), "one from the future": time.Now().Add(time.Hour)} {
		set(at)
		if got := p.ask(policy.Admin, "act", level); got.OK || !strings.Contains(got.Error, "backup") {
			t.Errorf("with %s: %s", name, got.raw)
		}
		if got := p.ask(policy.Admin, "act", sr); got.OK {
			t.Errorf("with %s: %s", name, got.raw)
		}
	}
	set(time.Now().Add(-time.Minute))
	if got := p.ask(policy.Moderator, "act", level); got.OK || len(f.acts) != 0 {
		t.Errorf("a moderator: %s, ran %v", got.raw, f.acts)
	}
	if got := p.ask(policy.Admin, "act", level); !got.OK {
		t.Errorf("with a fresh one: %s", got.raw)
	}
	f.busy = true
	if got := p.ask(policy.Admin, "act", sr); got.OK || len(f.acts) != 1 {
		t.Error("every rank was set under an operation, which may roll back")
	}
}

func TestTicket(t *testing.T) {
	p, a := connect(t, &fake{})
	for _, c := range []struct {
		reply obj
		ok    bool
	}{{obj{"url": "https://x.store.example/1"}, true}, {obj{"error": "no"}, false}, {obj{"error": "stored already", "stored": "abc"}, true}} {
		got := make(chan error, 1)
		go func() {
			k, err := a.Ticket(t.Context(), backup.File{Name: "file"})
			if err == nil && k.URL != "https://x.store.example/1" && k.Stored != "abc" {
				err = errors.New("wrong address " + k.URL)
			}
			got <- err
		}()
		data, _ := json.Marshal(c.reply)
		p.send(Frame{Type: "upload_ticket", ID: p.read("upload_request").ID, Data: data})
		if err := <-got; (err == nil) != c.ok {
			t.Errorf("%v: %v", c.reply, err)
		}
	}
}

func TestOnlyTLS(t *testing.T) {
	for _, bad := range []string{"ws://panel.example/x", "https://panel.example/x", "ws://127.0.0.1.evil.test/", ""} {
		if (&Agent{URL: bad}).Run(t.Context()) == nil {
			t.Errorf("%q was taken", bad)
		}
	}
}

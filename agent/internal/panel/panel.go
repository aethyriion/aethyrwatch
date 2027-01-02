// Package panel is the agent's one connection: a WebSocket it opens to the panel. agent/PROTOCOL.md describes the messages.
package panel

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/aethyriion/aethyrwatch/agent/internal/backup"
	"github.com/aethyriion/aethyrwatch/agent/internal/openwatch"
	"github.com/aethyriion/aethyrwatch/agent/internal/operation"
	"github.com/aethyriion/aethyrwatch/agent/internal/policy"
	"github.com/aethyriion/aethyrwatch/agent/internal/profile"
	"github.com/aethyriion/aethyrwatch/agent/internal/redact"
	"github.com/aethyriion/aethyrwatch/agent/internal/status"
)

// Protocol is the version of the messages.
const Protocol = 1

const (
	maxIncoming   = 256 << 10
	maxOutgoing   = 8 << 20
	reportEvery   = 10 * time.Second
	freshBackup   = 15 * time.Minute // how old the backup before a change of every account may be
	pingEvery     = 25 * time.Second // Cloudflare ends a quiet connection after 100 s
	writeTimeout  = 30 * time.Second
	ticketTimeout = time.Minute
	maxLife       = 5 * time.Minute // the furthest ahead a request may expire
	parallel      = 8
)

// Acts calls an act of the game server.
type Acts interface {
	Call(ctx context.Context, act string, args map[string]string) (json.RawMessage, error)
}

// Accounts sets passwords.
type Accounts interface {
	SetPassword(ctx context.Context, name string, password []byte, create bool) error
}

// Operations restarts and updates.
type Operations interface {
	Start(ctx context.Context, kind operation.Kind, digest, actor string, now bool) (operation.Record, error)
	Cancel() error
	Busy() bool
}

// Agent answers the panel's requests.
type Agent struct {
	URL, Token string
	Server     string
	Version    string
	Acts       Acts
	Kept       func() (map[string]string, error) // the settings in the server's own file, which has what its acts mask
	Accounts   Accounts
	Operations Operations
	Backup     func(ctx context.Context) (backup.File, error)
	Made       func() time.Time // when the newest backup was made; zero: there is none
	Report     func(ctx context.Context) status.Report
	Erase      func() // erases what the server leaves of deleted accounts
	Rank       func(name string) (profile.Rank, error)
	Players    func() (profile.Players, error)
	Redact     *redact.Redactor
	Log        *slog.Logger

	mu      sync.Mutex
	conn    *websocket.Conn
	tickets map[string]chan ticketReply
	seen    []string // the ids of the last requests: none runs twice
}

// Frame is every message, in both directions.
type Frame struct {
	Type string          `json:"type"`
	ID   string          `json:"id,omitempty"`
	Data json.RawMessage `json:"data"`
}

// Request is what the panel asks. Expires keeps a request that was held up from running late.
type Request struct {
	Action  string          `json:"action"`
	Actor   Actor           `json:"actor"`
	Expires time.Time       `json:"expires"`
	Args    json.RawMessage `json:"args"`
}

// Actor is the staff member who asked.
type Actor struct {
	Name string      `json:"name"`
	Role policy.Role `json:"role"`
}

type response struct {
	OK     bool   `json:"ok"`
	Result any    `json:"result,omitempty"`
	Error  string `json:"error,omitempty"`
	// Sensitive tells the panel to show the result once and to keep it out of its logs, its audit and its database.
	Sensitive bool `json:"sensitive,omitempty"`
}

type ticketReply struct {
	backup.Ticket
	Error string `json:"error"`
}

// Run keeps the connection open until ctx ends.
func (a *Agent) Run(ctx context.Context) error {
	u, err := url.Parse(a.URL)
	if err != nil || u.Scheme != "wss" && !(u.Scheme == "ws" && (u.Hostname() == "127.0.0.1" || u.Hostname() == "::1")) {
		return errors.New("the panel's address must begin with wss://")
	}
	wait := time.Second
	for {
		began := time.Now()
		err := a.session(ctx)
		if ctx.Err() != nil {
			return nil
		}
		if time.Since(began) > time.Minute {
			wait = time.Second
		}
		pause := wait/2 + rand.N(wait/2+1)
		a.Log.Warn("no connection to the panel", "error", err, "retry_in", pause.Round(time.Millisecond))
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(pause):
		}
		wait = min(2*wait, time.Minute)
	}
}

func (a *Agent) session(ctx context.Context) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	dial, stop := context.WithTimeout(ctx, 30*time.Second)
	defer stop()
	conn, _, err := websocket.Dial(dial, a.URL, &websocket.DialOptions{
		HTTPClient: &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error {
			return errors.New("the panel must not redirect: the token would go along")
		}},
		HTTPHeader: http.Header{"Authorization": {"Bearer " + a.Token}, "X-Aethyrwatch-Server": {a.Server}},
	})
	if err != nil {
		return err
	}
	defer conn.CloseNow()
	conn.SetReadLimit(maxIncoming)

	hello := map[string]any{"protocol": Protocol, "server": a.Server, "agent": a.Version, "actions": Actions(),
		"acts": map[policy.Role][]string{policy.Moderator: policy.Acts(policy.Moderator), policy.Admin: policy.Acts(policy.Admin)}}
	if err := a.write(ctx, conn, "hello", "", hello, false); err != nil {
		return err
	}
	a.mu.Lock()
	a.conn = conn
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		a.conn = nil
		a.mu.Unlock()
	}()
	a.Log.Info("connected to the panel")

	go func() {
		defer cancel()
		for {
			if err := a.write(ctx, conn, "status", "", a.Report(ctx), false); err != nil {
				return
			}
			if !sleep(ctx, reportEvery) {
				return
			}
		}
	}()
	go func() {
		defer cancel()
		for sleep(ctx, pingEvery) {
			ping, stop := context.WithTimeout(ctx, 15*time.Second)
			err := conn.Ping(ping)
			stop()
			if err != nil {
				return
			}
		}
	}()

	slots := make(chan struct{}, parallel)
	for {
		_, raw, err := conn.Read(ctx)
		if err != nil {
			return err
		}
		var f Frame
		if json.Unmarshal(raw, &f) != nil {
			return errors.New("the panel sent something that is no message")
		}
		switch f.Type {
		case "request":
			select {
			case slots <- struct{}{}:
			default:
				_ = a.write(ctx, conn, "response", f.ID, response{Error: "the agent is busy, try again"}, false)
				continue
			}
			go func() {
				defer func() { <-slots }()
				// An act that runs goes on when the connection breaks; only its answer is lost.
				r := a.handle(context.WithoutCancel(ctx), f)
				if err := a.write(ctx, conn, "response", f.ID, r, r.Sensitive); err != nil {
					a.Log.Warn("an answer was lost", "id", f.ID)
				}
			}()
		case "upload_ticket":
			var t ticketReply
			if json.Unmarshal(f.Data, &t) != nil {
				t.Error = "the ticket is not valid"
			}
			a.mu.Lock()
			ch := a.tickets[f.ID]
			delete(a.tickets, f.ID)
			a.mu.Unlock()
			if ch != nil {
				ch <- t
			}
		}
		// Other types are from a newer panel.
	}
}

func sleep(ctx context.Context, d time.Duration) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(d):
		return true
	}
}

// write sends one message. All of them pass the redactor here; raw is for the one action that reads the secrets.
func (a *Agent) write(ctx context.Context, conn *websocket.Conn, kind, id string, data any, raw bool) error {
	body, err := json.Marshal(data)
	if err != nil {
		return err
	}
	if !raw {
		body = a.Redact.JSON(body)
	}
	if len(body) > maxOutgoing {
		if kind != "response" {
			return errors.New("the message is too large")
		}
		body = []byte(`{"ok":false,"error":"the answer is over 8 MiB"}`)
	}
	msg, err := json.Marshal(Frame{Type: kind, ID: id, Data: body})
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, writeTimeout)
	defer cancel()
	return conn.Write(ctx, websocket.MessageText, msg)
}

// Tell sends an operation's step. Without a connection it is dropped: the next status has the operation too.
func (a *Agent) Tell(r operation.Record) {
	a.mu.Lock()
	conn := a.conn
	a.mu.Unlock()
	if conn != nil {
		_ = a.write(context.Background(), conn, "operation", "", r, false)
	}
}

// Ticket asks the panel where a backup may be put.
func (a *Agent) Ticket(ctx context.Context, f backup.File) (backup.Ticket, error) {
	ctx, cancel := context.WithTimeout(ctx, ticketTimeout)
	defer cancel()
	ch := make(chan ticketReply, 1)
	a.mu.Lock()
	conn := a.conn
	if a.tickets == nil {
		a.tickets = map[string]chan ticketReply{}
	}
	a.tickets[f.Name] = ch
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		delete(a.tickets, f.Name)
		a.mu.Unlock()
	}()
	if conn == nil {
		return backup.Ticket{}, errors.New("the backup is not stored: there is no connection to the panel")
	}
	if err := a.write(ctx, conn, "upload_request", f.Name, f, false); err != nil {
		return backup.Ticket{}, err
	}
	select {
	case t := <-ch:
		if t.Error != "" && t.Stored == "" {
			return backup.Ticket{}, errors.New("the panel gave no upload address: " + t.Error)
		}
		return t.Ticket, nil
	case <-ctx.Done():
		return backup.Ticket{}, errors.New("the panel gave no upload address in time")
	}
}

type action struct {
	role policy.Role
	run  func(a *Agent, ctx context.Context, by Actor, args json.RawMessage) (any, error)
}

// actions is the whole list of what the agent does. There is no shell in it, and no way to add one from the panel.
var actions = map[string]action{
	"act":          {policy.Moderator, (*Agent).act},
	"secrets.read": {policy.Admin, (*Agent).secrets},
	"account.create": {policy.Admin, func(a *Agent, ctx context.Context, _ Actor, raw json.RawMessage) (any, error) {
		return a.password(ctx, raw, true)
	}},
	"account.password": {policy.Admin, func(a *Agent, ctx context.Context, _ Actor, raw json.RawMessage) (any, error) {
		return a.password(ctx, raw, false)
	}},
	"account.rank":   {policy.Admin, (*Agent).rank},
	"players.stats":  {policy.Admin, func(a *Agent, _ context.Context, _ Actor, _ json.RawMessage) (any, error) { return a.Players() }},
	"server.restart": {policy.Admin, (*Agent).restart},
	"server.update":  {policy.Admin, (*Agent).update},
	"operation.cancel": {policy.Admin, func(a *Agent, _ context.Context, _ Actor, _ json.RawMessage) (any, error) {
		return nil, a.Operations.Cancel()
	}},
	"backup": {policy.Admin, func(a *Agent, ctx context.Context, _ Actor, _ json.RawMessage) (any, error) {
		if a.Operations.Busy() {
			return nil, operation.ErrBusy
		}
		return a.Backup(ctx)
	}},
}

// Actions lists the actions, sorted.
func Actions() []string {
	var list []string
	for name := range actions {
		list = append(list, name)
	}
	slices.Sort(list)
	return list
}

func (a *Agent) handle(ctx context.Context, f Frame) response {
	var req Request
	if json.Unmarshal(f.Data, &req) != nil {
		return response{Error: "the request is not valid"}
	}
	result, err := a.do(ctx, f.ID, req)
	// The arguments are never logged: they can hold a password or the sign-up code.
	a.Log.Info("request", "id", f.ID, "action", req.Action, "actor", req.Actor.Name, "role", req.Actor.Role, "ok", err == nil)
	if err != nil {
		return response{Error: err.Error()}
	}
	return response{OK: true, Result: result, Sensitive: req.Action == "secrets.read"}
}

func (a *Agent) do(ctx context.Context, id string, req Request) (any, error) {
	act, ok := actions[req.Action]
	switch left := time.Until(req.Expires); {
	case !ok:
		return nil, fmt.Errorf("the agent has no action %q", req.Action)
	case id == "" || req.Actor.Name == "":
		return nil, errors.New("a request needs an id and an actor")
	case !req.Actor.Role.May(act.role):
		return nil, fmt.Errorf("the action %q needs the role %s", req.Action, act.role)
	case left <= 0:
		return nil, errors.New("the request came too late")
	case left > maxLife:
		return nil, errors.New("the request expires too far ahead")
	case !a.first(id):
		return nil, errors.New("the request ran already")
	}
	return act.run(a, ctx, req.Actor, req.Args)
}

func (a *Agent) first(id string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if slices.Contains(a.seen, id) {
		return false
	}
	if a.seen = append(a.seen, id); len(a.seen) > 1000 {
		a.seen = a.seen[len(a.seen)-1000:]
	}
	return true
}

func parse(raw json.RawMessage, into any) error {
	d := json.NewDecoder(strings.NewReader(string(raw)))
	d.DisallowUnknownFields()
	if d.Decode(into) != nil {
		return errors.New("the arguments are not valid")
	}
	return nil
}

func (a *Agent) act(ctx context.Context, by Actor, raw json.RawMessage) (any, error) {
	var in struct {
		Act  string            `json:"act"`
		Args map[string]string `json:"args"`
	}
	if err := parse(raw, &in); err != nil {
		return nil, err
	}
	if err := policy.Check(by.Role, in.Act, in.Args); err != nil {
		return nil, err
	}
	if in.Act == "login.set" && a.Operations.Busy() {
		return nil, errors.New("the sign-in limit belongs to the running operation until it is over")
	}
	if in.Act == "account.delete" {
		if a.Operations.Busy() { // a rollback would bring the account back
			return nil, errors.New("no account can be deleted until the running operation is over")
		}
		defer a.Erase() // also after an error: the act can fail after it set the profile aside
	}
	if policy.ForAll(in.Act) {
		if a.Operations.Busy() { // a rollback would bring the old values back
			return nil, errors.New("nothing can be set for every account until the running operation is over")
		}
		if age := time.Since(a.Made()); age < 0 || age > freshBackup {
			return nil, errors.New("make a backup first: this overwrites a value of every account, and there is no other way back")
		}
	}
	// The secrets are read before anything that could show them, and before one is replaced, since the log keeps the old one.
	if _, err := a.learn(ctx); err != nil && !errors.Is(err, openwatch.ErrNoServer) {
		return nil, err
	}
	if in.Act == "setting.set" && redact.IsSecret(in.Args["name"]) {
		a.Redact.Learn(in.Args["value"])
	}
	out, err := a.Acts.Call(ctx, in.Act, in.Args)
	if err == nil && in.Act == "log.tail" {
		return redact.WithoutChat(out)
	}
	return out, err
}

// masked is what the server says in place of the sign-up code.
const masked = "<set>"

// learn reads the secret settings and tells the redactor. A masked one that cannot be read stays masked.
func (a *Agent) learn(ctx context.Context) (map[string]string, error) {
	raw, err := a.Acts.Call(ctx, "settings", nil)
	if err != nil {
		return nil, err
	}
	var list struct {
		Settings []struct{ Name, Value string } `json:"settings"`
	}
	if json.Unmarshal(raw, &list) != nil || len(list.Settings) == 0 {
		return nil, errors.New("the server's settings cannot be read, so nothing can be shown safely")
	}
	found := map[string]string{}
	for _, s := range list.Settings {
		if !redact.IsSecret(s.Name) {
			continue
		}
		if s.Value == masked {
			if kept, err := a.Kept(); err == nil && kept[s.Name] != "" {
				s.Value = kept[s.Name]
			}
		}
		if found[s.Name] = s.Value; s.Value != masked { // or the redactor would take the word out of every text
			a.Redact.Learn(s.Value)
		}
	}
	return found, nil
}

func (a *Agent) secrets(ctx context.Context, _ Actor, _ json.RawMessage) (any, error) {
	found, err := a.learn(ctx)
	if err != nil {
		return nil, err
	}
	for _, v := range found {
		if v == masked {
			return nil, errors.New("the code cannot be read on this server: replace it to have one that you know")
		}
	}
	return found, nil
}

func (a *Agent) password(ctx context.Context, raw json.RawMessage, create bool) (any, error) {
	var in struct {
		Name     string `json:"name"`
		Password string `json:"password"`
	}
	if err := parse(raw, &in); err != nil {
		return nil, err
	}
	password := []byte(in.Password)
	defer clear(password)
	if err := a.Accounts.SetPassword(ctx, in.Name, password, create); err != nil {
		return nil, errors.New(strings.ReplaceAll(err.Error(), in.Password, redact.Mark))
	}
	return map[string]string{"account": in.Name}, nil
}

func (a *Agent) rank(_ context.Context, _ Actor, raw json.RawMessage) (any, error) {
	var in struct {
		Name string `json:"name"`
	}
	if err := parse(raw, &in); err != nil {
		return nil, err
	}
	return a.Rank(in.Name)
}

func (a *Agent) restart(ctx context.Context, by Actor, raw json.RawMessage) (any, error) {
	var in struct {
		Now bool `json:"now"`
	}
	if err := parse(raw, &in); err != nil {
		return nil, err
	}
	return a.Operations.Start(ctx, operation.Restart, "", by.Name, in.Now)
}

func (a *Agent) update(ctx context.Context, by Actor, raw json.RawMessage) (any, error) {
	var in struct {
		Digest string `json:"digest"`
	}
	if err := parse(raw, &in); err != nil {
		return nil, err
	}
	return a.Operations.Start(ctx, operation.Update, in.Digest, by.Name, false)
}

// ReadToken reads the server's token from a file only root can read.
func ReadToken(path string) (string, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	token := strings.TrimSpace(string(raw))
	if len(token) < 32 {
		return "", errors.New("the panel token is shorter than 32 characters")
	}
	return token, nil
}

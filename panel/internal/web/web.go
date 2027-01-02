// Package web serves the app, its API and the public status.
package web

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/coder/websocket"

	"github.com/aethyriion/aethyrwatch/panel/internal/auth"
	"github.com/aethyriion/aethyrwatch/panel/internal/config"
	"github.com/aethyriion/aethyrwatch/panel/internal/hub"
	"github.com/aethyriion/aethyrwatch/panel/internal/images"
	"github.com/aethyriion/aethyrwatch/panel/internal/limit"
	"github.com/aethyriion/aethyrwatch/panel/internal/store"
	"github.com/aethyriion/aethyrwatch/panel/internal/wire"
)

const (
	maxBody = 16 << 10
	// answerWithin is how long a browser waits. A proxy in front gives up after 100 s.
	answerWithin = 75 * time.Second
	defaultWait  = 45 * time.Second
	publicFor    = 15 * time.Second
	auditPage    = 50
)

// Server is the panel's HTTP side.
type Server struct {
	Config *config.Config
	Store  *store.Store
	Hub    *hub.Hub
	Images *images.Watcher
	Auth   *auth.Auth
	Files  fs.FS // the built app
	Log    *slog.Logger

	public, agents limit.Limiter
}

// signedIn is a handler for one signed-in staff member.
type signedIn func(w http.ResponseWriter, r *http.Request, s *store.Session) error

// problem is an error with its HTTP status. Other errors are shown as 500, without their text.
type problem struct {
	status int
	text   string
}

func (p problem) Error() string { return p.text }

// Handler is the site on the public port. Every route that needs a session names the role it needs.
func (s *Server) Handler() (http.Handler, error) {
	s.public.PerMinute, s.agents.PerMinute = 120, 30
	app, policy, err := s.app()
	if err != nil {
		return nil, err
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /auth/login", s.Auth.Login)
	mux.HandleFunc("GET /auth/callback", s.Auth.Callback)
	mux.HandleFunc("POST /auth/backchannel-logout", s.Auth.BackChannel)
	mux.HandleFunc("GET /api/agent/v1/connect", s.connect)
	mux.HandleFunc("GET /api/public/status", s.publicStatus)
	mux.HandleFunc("GET /api/public/status/{server}", s.publicStatus)
	for _, r := range s.routes() {
		if strings.Contains(r.pattern, "{server}") {
			r.handler = s.byID(r.handler)
		}
		mux.Handle(r.pattern, s.guard(r.role, r.handler))
	}
	mux.HandleFunc("/api/", func(w http.ResponseWriter, _ *http.Request) {
		fail(w, problem{http.StatusNotFound, "there is no such address"})
	})
	mux.Handle("/", app)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", policy)
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "same-origin")
		h.Set("Cross-Origin-Opener-Policy", "same-origin")
		h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
		if strings.HasPrefix(s.Config.PanelURL, "https://") {
			h.Set("Strict-Transport-Security", "max-age=31536000")
		}
		mux.ServeHTTP(w, r)
	}), nil
}

type route struct {
	pattern string
	role    wire.Role
	handler signedIn
}

func (s *Server) routes() []route {
	list := []route{
		{"GET /api/me", wire.Moderator, s.me},
		{"GET /api/live", wire.Moderator, s.live},
		{"POST /api/logout", wire.Moderator, s.logout},
		{"GET /api/servers/{server}/accounts", wire.Moderator, s.accounts},
		{"GET /api/servers/{server}/accounts/{name}/profile", wire.Admin, s.profile},
		{"GET /api/servers/{server}/matches/{match}", wire.Moderator, s.match},
		{"GET /api/servers/{server}/matches/{match}/tools", wire.Admin, s.game(s.tools)},
		{"GET /api/servers/{server}/switches", wire.Admin, s.game(s.switches)},
		{"GET /api/servers/{server}/game-audit", wire.Admin, s.game(s.gameAudit)},
		{"GET /api/servers/{server}/suspects", wire.Moderator, s.suspects},
		{"GET /api/servers/{server}/accounts/{name}/avoids", wire.Moderator, s.avoids},
		{"GET /api/servers/{server}/accounts/{name}/items/{hero}", wire.Admin, s.game(s.items)},
		{"GET /api/servers/{server}/player-options", wire.Admin, s.game(s.options)},
		{"GET /api/servers/{server}/settings", wire.Admin, s.settings},
		{"GET /api/servers/{server}/queues", wire.Admin, s.game(s.queues)},
		{"GET /api/servers/{server}/queues/{card}", wire.Admin, s.game(s.queueMaps)},
		{"GET /api/servers/{server}/arcade", wire.Admin, s.game(s.arcade)},
		{"GET /api/servers/{server}/season", wire.Admin, s.game(s.season)},
		{"GET /api/servers/{server}/rewards", wire.Admin, s.game(s.rewards)},
		{"GET /api/servers/{server}/changes", wire.Admin, s.changed},
		{"POST /api/servers/{server}/log", wire.Admin, s.serverLog},
		{"POST /api/servers/{server}/invite", wire.Admin, s.invite},
		{"POST /api/images/look", wire.Admin, s.look},
		{"GET /api/audit", wire.Admin, s.audit},
		{"POST /api/audit/verify", wire.Admin, s.verify},
		{"GET /api/tokens", wire.Admin, s.tokens},
		{"POST /api/tokens", wire.Admin, s.addServer},
		{"POST /api/tokens/{server}", wire.Admin, s.rotate},
		{"POST /api/tokens/{server}/details", wire.Admin, s.describe},
	}
	for name, a := range actions {
		list = append(list, route{"POST /api/servers/{server}/actions/" + name, a.role, func(w http.ResponseWriter, r *http.Request, who *store.Session) error {
			return s.act(w, r, who, name, a)
		}})
	}
	return list
}

// guard lets only staff with the role through. A change must also come from our own page, with the session's token.
func (s *Server) guard(role wire.Role, next signedIn) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		who, err := s.Auth.Session(r)
		switch {
		case errors.Is(err, store.ErrNone):
			err = problem{http.StatusUnauthorized, "sign in first"}
		case err != nil:
		case r.Method != http.MethodGet && !s.Auth.MayChange(r, who):
			err = problem{http.StatusForbidden, "this did not come from the panel's own page: load it again"}
		case !who.Role.May(role):
			err = problem{http.StatusForbidden, "only an admin may do this"}
		default:
			r.Body = http.MaxBytesReader(w, r.Body, maxBody)
			err = next(w, r, who)
		}
		if err == nil {
			return
		}
		if _, ok := errors.AsType[problem](err); !ok {
			s.Log.Error("a request failed", "path", r.Pattern, "error", err)
		}
		fail(w, err)
	})
}

func fail(w http.ResponseWriter, err error) {
	p, ok := errors.AsType[problem](err)
	if !ok {
		p = problem{http.StatusInternalServerError, "the panel has a problem: try again in a minute"}
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(p.status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": p.text})
}

func reply(w http.ResponseWriter, v any) error {
	w.Header().Set("Content-Type", "application/json")
	return json.NewEncoder(w).Encode(v)
}

// body reads a JSON body. A form of another site cannot send this content type.
func body(r *http.Request, into any) error {
	if r.Header.Get("Content-Type") != "application/json" {
		return problem{http.StatusUnsupportedMediaType, "the body must be JSON"}
	}
	d := json.NewDecoder(r.Body)
	d.DisallowUnknownFields()
	if err := d.Decode(into); err != nil {
		return problem{http.StatusBadRequest, "the request is not valid"}
	}
	return nil
}

func (s *Server) me(w http.ResponseWriter, _ *http.Request, who *store.Session) error {
	me := map[string]any{"name": who.Name, "role": who.Role, "csrf": who.CSRF}
	if who.Role == wire.Admin && s.Config.MetricsURL != "" {
		me["metrics"] = s.Config.MetricsURL
	}
	return reply(w, me)
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request, _ *store.Session) error {
	next, err := s.Auth.Logout(w, r)
	if err != nil {
		return err
	}
	return reply(w, map[string]string{"next": next})
}

// byID finds the server of an address, which has its ID. The handler gets the name instead: the agents, the audit log and the
// backups go by that.
func (s *Server) byID(next signedIn) signedIn {
	return func(w http.ResponseWriter, r *http.Request, who *store.Session) error {
		name, ok := s.Hub.Name(r.PathValue("server"))
		if !ok {
			return problem{http.StatusNotFound, "there is no such server"}
		}
		r.SetPathValue("server", name)
		return next(w, r, who)
	}
}

// view finds a server that the staff can see.
func (s *Server) view(r *http.Request, role wire.Role) (*hub.View, error) {
	for _, v := range s.Hub.Views(role) {
		if v.Name == r.PathValue("server") {
			return &v, nil
		}
	}
	return nil, problem{http.StatusNotFound, "there is no such server"}
}

// ask reads something from a server for a page.
func (s *Server) ask(r *http.Request, who *store.Session, act string, args map[string]string, into any) error {
	if err := s.reader(r.Context(), r.PathValue("server"), who, 20*time.Second).act(act, args, into); err != nil {
		return refusal(err)
	}
	return nil
}

func (s *Server) reader(ctx context.Context, server string, who *store.Session, wait time.Duration) reader {
	return func(action string, args, into any) error {
		res, err := s.Hub.Do(ctx, server, action, wire.Actor{Name: who.Name, Role: who.Role}, args, wait)
		if err != nil {
			return err
		}
		if json.Unmarshal(res.Result, into) != nil {
			return problem{http.StatusBadGateway, "the server's answer is not valid"}
		}
		return nil
	}
}

// refusal turns the hub's errors into answers.
func refusal(err error) error {
	switch e, ok := errors.AsType[hub.AgentError](err); {
	case ok:
		return problem{http.StatusConflict, string(e)}
	case errors.Is(err, hub.ErrUnknown):
		return problem{http.StatusGatewayTimeout, err.Error()}
	case errors.Is(err, hub.ErrOffline), errors.Is(err, hub.ErrTooNew):
		return problem{http.StatusServiceUnavailable, err.Error()}
	}
	return err
}

// record runs something that the audit log must have: first the entry, then the work, then its result.
func (s *Server) record(who *store.Session, server, name, text, detail string, work func(context.Context) (better string, err error)) error {
	// The work goes on when the browser leaves, because the agent does not stop either.
	ctx := context.Background()
	e := store.Entry{Actor: who.Name, Subject: who.Subject, Role: who.Role, Server: server, Action: name, Text: text, Detail: detail, Result: store.Asked}
	seq, err := s.Store.Audit.Add(ctx, e)
	if err != nil {
		return err // nothing is done that the log does not have
	}
	better, werr := work(ctx)
	e.Request, e.Text, e.Detail, e.Result = seq, better, "", store.OK
	if werr != nil {
		e.Result, e.Detail = store.Failed, werr.Error()
		if errors.Is(werr, hub.ErrUnknown) {
			e.Result = store.Unknown
		}
	}
	if _, err := s.Store.Audit.Add(ctx, e); err != nil {
		s.Log.Error("a result is not in the audit log", "entry", seq, "error", err)
	}
	return werr
}

// progress are the acts that change what a player's history shows.
var progress = map[string]bool{"account.balance": true, "account.sr": true}

func (s *Server) act(w http.ResponseWriter, r *http.Request, who *store.Session, name string, a action) error {
	v, err := s.view(r, who.Role)
	if err != nil {
		return err
	}
	var in input
	if err := body(r, &in); err != nil {
		return err
	}
	c, err := a.build(&in, v)
	if err != nil {
		return problem{http.StatusBadRequest, strings.ReplaceAll(err.Error(), "\n", "; ")}
	}
	switch v.State {
	case hub.Offline:
		return refusal(hub.ErrOffline)
	case hub.TooNew:
		return refusal(hub.ErrTooNew)
	}
	if c.wait == 0 {
		c.wait = defaultWait
	}
	done := make(chan error, 1)
	var result json.RawMessage
	go func() {
		done <- s.record(who, v.Name, name, c.text, c.detail, func(ctx context.Context) (string, error) {
			if c.look != nil {
				if say := c.look(s.reader(ctx, v.Name, who, 5*time.Second)); say != nil {
					c.done = say
				}
			}
			if c.backup {
				if _, err := s.Hub.Do(ctx, v.Name, "backup", wire.Actor{Name: who.Name, Role: who.Role}, nil, 10*time.Minute); err != nil {
					return "", hub.AgentError("nothing was changed, because the backup before it failed: " + err.Error())
				}
			}
			res, err := s.Hub.Do(ctx, v.Name, c.action, wire.Actor{Name: who.Name, Role: who.Role}, c.args, c.wait)
			if err != nil {
				return "", err
			}
			result = res.Result
			better := ""
			if c.done != nil {
				better = c.done(res.Result)
			}
			if a, _ := c.args.(wire.Act); progress[a.Act] || a.Act == "account.delete" {
				s.Hub.Changed(ctx, v.Name, a.Args["name"], cmp.Or(better, c.text), a.Act == "account.delete")
			}
			return better, nil
		})
		s.Hub.Refresh(v.Name)
	}()
	select {
	case err := <-done:
		if err != nil {
			return refusal(err)
		}
		if res := small(result); res != nil {
			return reply(w, map[string]any{"result": res})
		}
		return reply(w, map[string]any{})
	case <-time.After(answerWithin):
		w.WriteHeader(http.StatusAccepted) // it still runs, and the audit log will have its result
		return nil
	}
}

// small keeps the few figures that the app shows from an answer.
func small(raw json.RawMessage) any {
	var v struct {
		SentHome *int   `json:"sent_home,omitempty"`
		Players  *int   `json:"players,omitempty"`
		Size     *int64 `json:"size,omitempty"`
		Changed  *int   `json:"changed,omitempty"`
	}
	if json.Unmarshal(raw, &v) != nil {
		return nil
	}
	return v
}

func (s *Server) accounts(w http.ResponseWriter, r *http.Request, who *store.Session) error {
	var list wire.Few[struct {
		Name           string `json:"name"`
		Banned         bool   `json:"banned"`
		Admin          bool   `json:"admin"`
		InLobby        bool   `json:"in_lobby"`
		SuspendedUntil string `json:"suspended_until,omitempty"`
		Reason         string `json:"reason,omitempty"`
	}]
	if err := s.ask(r, who, "accounts", nil, &list); err != nil {
		return err
	}
	return reply(w, map[string]any{"accounts": list})
}

func (s *Server) settings(w http.ResponseWriter, r *http.Request, who *store.Session) error {
	var all struct {
		Settings wire.Few[struct{ Name, Value string }] `json:"settings"`
	}
	var events wire.Few[struct {
		Name      string `json:"name"`
		Available bool   `json:"available"`
		Active    bool   `json:"active"`
	}]
	if err := errors.Join(s.ask(r, who, "settings", nil, &all), s.ask(r, who, "events", nil, &events)); err != nil {
		return err
	}
	value := map[string]string{}
	for _, v := range all.Settings {
		value[v.Name] = v.Value
	}
	// Of the invite code only whether there is one, even though the agent has taken it out already.
	return reply(w, map[string]any{"code_set": value[setCode] != "", "block": value[setBlock], "stars": value[setStar], "per_core": value[setPerCore], "events": events})
}

// serverLog gives the end of the server's own log, from which the agent takes every secret. It is a POST because reading it is noted in the audit
// log: another site must not be able to make a signed-in admin's browser do that.
func (s *Server) serverLog(w http.ResponseWriter, r *http.Request, who *store.Session) error {
	var log struct {
		Lines wire.Few[struct {
			Time  string `json:"time"`
			Level string `json:"level"`
			Text  string `json:"text"`
		}] `json:"lines"`
	}
	v, err := s.view(r, who.Role)
	if err != nil {
		return err
	}
	err = s.record(who, v.Name, "read-log", "Read the server log", "", func(context.Context) (string, error) {
		return "", s.ask(r, who, "log.tail", map[string]string{"limit": "200"}, &log)
	})
	if err != nil {
		return err
	}
	return reply(w, log)
}

// masked is what OpenWatch says in place of the invite code. Agents before 0.4.1 pass that on.
const masked = "<set>"

// invite shows the invite code to one admin. It goes into this one answer and nowhere else.
func (s *Server) invite(w http.ResponseWriter, r *http.Request, who *store.Session) error {
	v, err := s.view(r, who.Role)
	if err != nil {
		return err
	}
	var code string
	err = s.record(who, v.Name, "reveal-invite", "Showed the invite code", "", func(ctx context.Context) (string, error) {
		res, err := s.Hub.Do(ctx, v.Name, "secrets.read", wire.Actor{Name: who.Name, Role: who.Role}, nil, defaultWait)
		if err != nil {
			return "", err
		}
		var secrets map[string]string
		if json.Unmarshal(res.Result, &secrets) != nil {
			return "", hub.AgentError("the server's answer is not valid")
		}
		if code = secrets[setCode]; code == masked {
			code = ""
			return "", hub.AgentError("this server's agent is too old to read the code: OpenWatch only says that there is one. Replace it to have one that you know")
		}
		return "", nil
	})
	if err != nil {
		return refusal(err)
	}
	return reply(w, map[string]string{"code": code})
}

func (s *Server) look(w http.ResponseWriter, r *http.Request, _ *store.Session) error {
	if err := s.Images.Look(r.Context()); err != nil {
		s.Log.Warn("the image registry cannot be read", "error", err)
		if p := s.Images.Problem(); p != "" {
			return problem{http.StatusBadGateway, p}
		}
		return problem{http.StatusBadGateway, "the image registry does not answer"}
	}
	return reply(w, map[string]any{})
}

func (s *Server) audit(w http.ResponseWriter, r *http.Request, _ *store.Session) error {
	q := r.URL.Query()
	before, _ := strconv.ParseInt(q.Get("before"), 10, 64)
	size, err := strconv.Atoi(q.Get("limit"))
	if err != nil || size < 1 || size > auditPage {
		size = auditPage
	}
	who := q.Get("who")
	if who != "" && who != "staff" && who != "agent" || len(q.Get("q")) > 200 {
		return problem{http.StatusBadRequest, "the filter is not valid"}
	}
	list, err := s.Store.Audit.List(r.Context(), store.Filter{Who: who, Text: q.Get("q"), Before: before, Limit: size + 1})
	if err != nil {
		return err
	}
	more := len(list) > size
	if more {
		list = list[:size]
	}
	return reply(w, map[string]any{"entries": list, "more": more})
}

// verify checks the panel's log, and the log that each game server keeps itself.
func (s *Server) verify(w http.ResponseWriter, r *http.Request, who *store.Session) error {
	type check struct {
		Name    string `json:"name"`
		OK      bool   `json:"ok"`
		Entries int64  `json:"entries"`
		Error   string `json:"error,omitempty"`
	}
	n, err := s.Store.Audit.Verify(r.Context())
	if err != nil && !errors.Is(err, store.ErrTampered) {
		return err
	}
	list := []check{{Name: "The panel", OK: err == nil, Entries: n}}
	if err != nil {
		s.Log.Error("the audit log was changed", "error", err)
		list[0].Error = err.Error()
	}
	for _, v := range s.Hub.Views(who.Role) {
		c := check{Name: v.Label}
		var res struct {
			Entries int64 `json:"entries"`
		}
		r.SetPathValue("server", v.Name)
		if err := s.ask(r, who, "audit.verify", nil, &res); err != nil {
			c.Error = err.Error()
		} else {
			c.OK, c.Entries = true, res.Entries
		}
		list = append(list, c)
	}
	return reply(w, map[string]any{"checks": list})
}

func (s *Server) tokens(w http.ResponseWriter, _ *http.Request, _ *store.Session) error {
	return reply(w, map[string]any{"tokens": s.Hub.Tokens()})
}

// addServer makes a server and its token. The answer is the only place that ever has the token.
func (s *Server) addServer(w http.ResponseWriter, r *http.Request, who *store.Session) error {
	var in struct {
		Name      string `json:"name"`
		Label     string `json:"label"`
		Temporary bool   `json:"temporary"`
	}
	if err := body(r, &in); err != nil {
		return err
	}
	if !wire.ServerName.MatchString(in.Name) {
		return problem{http.StatusBadRequest, "the name must be 2 to 31 lower-case letters, digits or hyphens, as in OTF"}
	}
	if err := need("label", in.Label, 40); err != nil {
		return problem{http.StatusBadRequest, err.Error()}
	}
	token := auth.Random()
	err := s.record(who, in.Name, "add-server", "Added the server "+in.Label+" and made its agent token", "", func(ctx context.Context) (string, error) {
		return "", s.Hub.Add(ctx, in.Name, in.Label, token, in.Temporary)
	})
	if errors.Is(err, store.ErrExists) {
		return problem{http.StatusConflict, err.Error()}
	}
	if err != nil {
		return err
	}
	return reply(w, map[string]string{"token": token})
}

func (s *Server) rotate(w http.ResponseWriter, r *http.Request, who *store.Session) error {
	name, token := r.PathValue("server"), auth.Random()
	err := s.record(who, name, "rotate-token", "Replaced the agent token", "", func(ctx context.Context) (string, error) {
		return "", s.Hub.Rotate(ctx, name, token)
	})
	if errors.Is(err, store.ErrNone) {
		return problem{http.StatusNotFound, "there is no such server"}
	}
	if err != nil {
		return err
	}
	return reply(w, map[string]string{"token": token})
}

// describe changes one thing that staff say of a server: its label, whether it is on the public page, or whether it is temporary.
func (s *Server) describe(w http.ResponseWriter, r *http.Request, who *store.Session) error {
	var in store.Describe
	if err := body(r, &in); err != nil {
		return err
	}
	name := r.PathValue("server")
	var action, text string
	given := 0
	if in.Label != nil {
		given++
		if err := need("label", *in.Label, 40); err != nil {
			return problem{http.StatusBadRequest, err.Error()}
		}
		action, text = "rename-server", "Renamed the server to "+*in.Label
	}
	if in.Public != nil {
		given++
		action, text = "public", map[bool]string{true: "Put the server on the public page", false: "Took the server off the public page"}[*in.Public]
	}
	if in.Temporary != nil {
		given++
		action, text = "temporary", map[bool]string{true: "Marked it as a test server", false: "Marked it as a real server"}[*in.Temporary]
	}
	if given != 1 {
		return problem{http.StatusBadRequest, "the request is not valid"}
	}
	err := s.record(who, name, action, text, "", func(ctx context.Context) (string, error) { return "", s.Hub.Describe(ctx, name, in) })
	if errors.Is(err, store.ErrNone) {
		return problem{http.StatusNotFound, "there is no such server"}
	}
	if err != nil {
		return err
	}
	return reply(w, map[string]any{})
}

// live sends every change to a browser. Nothing secret is in it: see hub.View.
func (s *Server) live(w http.ResponseWriter, r *http.Request, who *store.Session) error {
	if !s.Auth.SameOrigin(r) {
		return problem{http.StatusForbidden, "this did not come from the panel's own page"}
	}
	ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true}) // SameOrigin is stricter, and works behind a proxy
	if err != nil {
		return nil // Accept has answered
	}
	defer ws.CloseNow()
	ctx := ws.CloseRead(context.WithoutCancel(r.Context()))
	changed, stop := s.Hub.Watch()
	defer stop()
	sessions := s.Auth.Changed()
	check := time.NewTicker(25 * time.Second)
	defer check.Stop()
	// over closes the stream when the session has ended, here or at the sign-in service, or has another role now.
	over := func() bool {
		is, err := s.Auth.Session(r.WithContext(ctx))
		switch {
		case errors.Is(err, store.ErrNone):
			_ = ws.Close(4401, "signed out")
		case err == nil && is.Role != who.Role:
			_ = ws.Close(4403, "another role")
		default:
			return false
		}
		return true
	}
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-sessions:
			sessions = s.Auth.Changed()
			if over() {
				return nil
			}
		case <-check.C:
			if over() {
				return nil
			}
			ping, cancel := context.WithTimeout(ctx, 10*time.Second)
			err := ws.Ping(ping)
			cancel()
			if err != nil {
				return nil
			}
		case <-changed:
			raw, err := json.Marshal(map[string]any{"now": time.Now(), "servers": s.Hub.Views(who.Role)})
			if err != nil {
				return nil
			}
			send, cancel := context.WithTimeout(ctx, 10*time.Second)
			err = ws.Write(send, websocket.MessageText, raw)
			cancel()
			if err != nil {
				return nil
			}
			time.Sleep(200 * time.Millisecond) // many changes at once are one message
		}
	}
}

func (s *Server) connect(w http.ResponseWriter, r *http.Request) {
	if !s.agents.Allow(limit.Client(r, s.Config.ClientIP)) {
		http.Error(w, "too many tries", http.StatusTooManyRequests)
		return
	}
	s.Hub.Connect(w, r)
}

func (s *Server) publicStatus(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("Access-Control-Allow-Origin", s.Config.SiteOrigin)
	h.Set("Cross-Origin-Resource-Policy", "cross-origin")
	if !s.public.Allow(limit.Client(r, s.Config.ClientIP)) {
		h.Set("Retry-After", "60")
		fail(w, problem{http.StatusTooManyRequests, "too many requests"})
		return
	}
	name := r.PathValue("server")
	list := s.Hub.Public(name)
	var answer any = map[string]any{"servers": list}
	if name != "" {
		if len(list) == 0 {
			fail(w, problem{http.StatusNotFound, "there is no such server"})
			return
		}
		answer = list[0]
	}
	raw, _ := json.Marshal(answer)
	h.Set("Content-Type", "application/json")
	h.Set("Cache-Control", "public, max-age="+strconv.Itoa(int(publicFor.Seconds())))
	_, _ = w.Write(raw)
}

// announcer allows the one style attribute there is: SvelteKit hides its page announcer with it.
const announcer = "'unsafe-hashes' 'sha256-S8qMpvofolR8Mpjy4kQvEm7m1q8clzU4dfDH0AmvZjo='"

var inline = regexp.MustCompile(`(?s)<script>(.*?)</script>`)

// app serves the built files, and the start page for every other address. The start page has one inline script; the policy
// names it by its hash, so no other one runs.
func (s *Server) app() (http.Handler, string, error) {
	index, err := fs.ReadFile(s.Files, "index.html")
	if err != nil {
		return nil, "", errors.New("the app is not built: run npm run build in panel/ui")
	}
	scripts := "'self'"
	for _, m := range inline.FindAllSubmatch(index, -1) {
		hash := sha256.Sum256(m[1])
		scripts += " 'sha256-" + base64.StdEncoding.EncodeToString(hash[:]) + "'"
	}
	policy := "default-src 'none'; script-src " + scripts + "; style-src 'self'; style-src-attr " + announcer + "; img-src 'self'; font-src 'self'; connect-src 'self'; manifest-src 'self'; " +
		"base-uri 'none'; form-action 'none'; frame-ancestors 'none'"
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "only reading is possible here", http.StatusMethodNotAllowed)
			return
		}
		name := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
		raw, err := fs.ReadFile(s.Files, name)
		if name == "" || err != nil {
			if path.Ext(name) != "" {
				http.NotFound(w, r)
				return
			}
			name, raw = "index.html", index
		}
		if strings.HasPrefix(name, "_app/immutable/") {
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		} else {
			w.Header().Set("Cache-Control", "no-cache")
		}
		http.ServeContent(w, r, name, time.Time{}, io.NewSectionReader(bytes.NewReader(raw), 0, int64(len(raw))))
	}), policy, nil
}

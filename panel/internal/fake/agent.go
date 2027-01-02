package fake

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/aethyriion/aethyrwatch/panel/internal/wire"
)

// Agent is a game server with its agent. It plays the part well enough for every page, but moves no real player.
type Agent struct {
	URL, Token, Server string
	Protocol           int           // of the messages; 0: the panel's
	Old                bool          // it does not send what was added to the status later, and cannot edit profiles
	Middle             bool          // one from before 0.4.0: it edits profiles, and knows nothing of the game's rules
	Unread             int           // profiles that it cannot read
	Masked             bool          // one from before 0.4.1: it has OpenWatch's <set> in place of the invite code
	Every              time.Duration // between two statuses
	Pace               time.Duration // how long a step of an operation takes
	HTTP               *http.Client  // for the connection; nil: the usual one

	mu       sync.Mutex
	conn     *websocket.Conn
	st       wire.Status
	players  []player
	matches  []match
	bots     []bot
	accounts []account
	settings map[string]string
	event    string
	game     *game
	unwell   bool // the next update does not become healthy
	lost     bool // and neither does the rollback
	stuck    bool // no match ends by itself
	cancel   context.CancelFunc
	asked    []wire.Request
	drop     string
}

type player struct {
	Account string `json:"account"`
	Name    string `json:"name"`
	State   string `json:"state"`
	Match   string `json:"match,omitempty"`
	Hero    string `json:"hero,omitempty"`
}

type match struct {
	ID       string           `json:"id"`
	Label    string           `json:"label"`
	CardName string           `json:"card_name,omitempty"`
	Map      string           `json:"map"`
	Mode     string           `json:"mode"`
	Phase    string           `json:"phase"`
	Elapsed  int64            `json:"elapsed_s"`
	Players  []map[string]any `json:"players"`

	began time.Time
}

// bot is one that an admin put into a player's match.
type bot struct {
	Account string `json:"account"`
	Name    string `json:"name"`
	Hero    string `json:"hero"`
	Match   string `json:"match"`
	Entity  string `json:"entity"`
}

type account struct {
	Name           string `json:"name"`
	Password       bool   `json:"password"`
	Banned         bool   `json:"banned"`
	Admin          bool   `json:"admin"`
	InLobby        bool   `json:"in_lobby"`
	SuspendedUntil string `json:"suspended_until,omitempty"`
	Reason         string `json:"reason,omitempty"`

	Event   string   `json:"event,omitempty"`
	Balance *balance `json:"balance,omitempty"`
	sr      map[string]int
	items   int // how many of the 120 it has
	avoids  []string
	single  []string // the items that were given one at a time
}

type balance struct {
	Level        int   `json:"level"`
	Credits      int   `json:"credits"`
	CompPoints   int   `json:"comp_points"`
	LeagueTokens int   `json:"league_tokens"`
	Boxes        []box `json:"boxes"`
}

type box struct {
	Type  int    `json:"type"`
	Name  string `json:"name"`
	Count int    `json:"count"`
}

var names = []string{"kesk", "orrin", "tamsin", "vael", "pike", "junob", "halden", "mossy", "reeve", "ondra", "sable", "quill", "bram", "isolde", "corvin", "lark",
	"wren", "dax", "nyra", "tobin", "fable", "gale", "hollis", "indra", "jory", "kestrel", "lumen", "marlo", "nettle", "oslo", "perrin", "quince", "rook", "sorrel", "thorn", "umber", "vesper"}

// NewAgent makes a server with players in matches. sizes are the matches' players; the rest search or are in the menu.
func NewAgent(url, token, server string, total, searching, limit int, sizes ...int) *Agent {
	now := time.Now()
	stored := now.Add(-3 * time.Hour).Truncate(time.Second).UTC()
	a := &Agent{URL: url, Token: token, Server: server, Every: 2 * time.Second, Pace: 3 * time.Second, event: "off",
		settings: map[string]string{"OW174_SIGNUP_CODE": "magenta-otter-42", "OW174_CHAT_BLOCK": strings.TrimSpace(strings.Repeat("word ", 14)),
			"OW174_CHAT_STAR": strings.TrimSpace(strings.Repeat("star ", 31)), "OW174_MATCHES_PER_CORE": "1"}}
	a.st = wire.Status{Server: wire.Server{Up: true, Image: Image("a41f2c9"), Started: now.Add(-6*24*time.Hour - time.Hour).UTC().Format(time.RFC3339), Release: "v1.0.8", Protocol: 1, Limit: limit},
		Host:   wire.Host{CPUs: 8, CPUPercent: 61, StealPercent: 0.1, Load1: 4.9, MemoryTotal: 16e9, MemoryAvailable: 6.2e9, ServerMemory: 9e9, DiskTotal: 20e9, DiskFree: 17.2e9},
		Backup: wire.Backup{Made: &stored, Stored: &stored}, Counters: wire.Counters{Ticks: 1_000_000, TicksSkipped: 120, MatchesRefused: 3}}
	a.game = newGame()
	in := make([]int, len(sizes))
	for i := range total {
		n := names[i%len(names)]
		if i >= len(names) {
			n += strconv.Itoa(i / len(names))
		}
		a.players = append(a.players, player{Account: n, Name: fmt.Sprintf("%s#%d", n, 1100+i*37%2900), State: "menu"})
	}
	maps := []string{"Map A, Mode 1", "Map C, Mode 2", "Map B, Mode 1", "Map D, Mode 3"}
	queues := []string{"Casual", "Casual", "Ranked", ""}
	ages := []time.Duration{760, 252, 1085, 20}
	for i := range sizes {
		m, mode, _ := strings.Cut(maps[i%4], ", ")
		a.matches = append(a.matches, match{ID: fmt.Sprintf("%016X-%016X", i+1, 0xA0+i), Label: fmt.Sprintf("match %d", i+1), CardName: queues[i%4], Map: m, Mode: mode,
			Phase: map[bool]string{true: "loading", false: "playing"}[i%4 == 3], began: now.Add(-ages[i%4] * time.Second)})
	}
	next, left := 0, searching
	for i := range a.players {
		p := &a.players[i]
		if i%5 == 3 && left > 0 {
			p.State, left = "queue", left-1
			continue
		}
		if i%5 == 0 && total-i > sum(sizes)-sum(in) && i > 0 {
			continue
		}
		for range sizes {
			if k := next % len(sizes); in[k] < sizes[k] {
				p.State, p.Match, p.Hero = "match", a.matches[k].ID, "Hero"
				in[k]++
				next++
				break
			}
			next++
		}
	}
	for _, p := range a.players {
		a.accounts = append(a.accounts, account{Name: p.Account, Password: true, InLobby: true})
	}
	until := time.Date(now.Year(), now.Month(), now.Day(), 14, 2, 0, 0, time.UTC).Add(7 * 24 * time.Hour).Format(time.RFC3339)
	a.accounts = append(a.accounts, account{Name: "mira", Password: true, Admin: true}, account{Name: "ivo", Password: true, Admin: true},
		account{Name: "dorn", Password: true, SuspendedUntil: until, Reason: "abusive chat, two warnings"}, account{Name: "sedge", Password: true, SuspendedUntil: until},
		account{Name: "fenwick", Password: true, Banned: true, Reason: "aim assistance"}, account{Name: "gorse", Password: true, Banned: true}, account{Name: "Wren", Password: true}, account{Name: "bracken", Password: true, Banned: true})
	for i := len(a.accounts); i < 212; i++ {
		a.accounts = append(a.accounts, account{Name: fmt.Sprintf("player%d", i), Password: true})
	}
	for i := range a.accounts {
		v := &a.accounts[i]
		v.Event, v.items, v.avoids = "off", 40, []string{"gorse", "fenwick"}
		v.Balance = &balance{Level: 12 + i*7%180, Credits: 150 * (i % 20), CompPoints: 5 * (i % 9), Boxes: []box{{0, "Standard", 3}}}
		v.sr = map[string]int{"tank": 1800 + i*13%900, "support": 2100 + i*17%900}
	}
	slices.SortFunc(a.accounts, func(x, y account) int { return strings.Compare(x.Name, y.Name) })
	return a
}

func sum(list []int) (n int) {
	for _, v := range list {
		n += v
	}
	return n
}

// Change alters the server from outside, and reports it at once.
func (a *Agent) Change(f func(st *wire.Status)) {
	a.mu.Lock()
	f(&a.st)
	a.mu.Unlock()
	a.report()
}

// Unwell makes the next update fail its health check. Stuck keeps the matches from ending by themselves.
func (a *Agent) Unwell() { a.mu.Lock(); a.unwell = true; a.mu.Unlock() }

// Lost makes the next update fail together with its rollback.
func (a *Agent) Lost()  { a.mu.Lock(); a.lost = true; a.mu.Unlock() }
func (a *Agent) Stuck() { a.mu.Lock(); a.stuck = true; a.mu.Unlock() }

// Asked gives the requests for an action that came so far, or all of them.
func (a *Agent) Asked(action string) []wire.Request {
	a.mu.Lock()
	defer a.mu.Unlock()
	return slices.DeleteFunc(slices.Clone(a.asked), func(r wire.Request) bool { return action != "" && r.Action != action })
}

// Drop breaks the connection at the next request that has text in it, before its answer. Without a text it breaks at once.
func (a *Agent) Drop(text string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.drop = text; text == "" && a.conn != nil {
		a.conn.CloseNow()
	}
}

// Run keeps the agent connected until ctx ends.
func (a *Agent) Run(ctx context.Context) {
	for ctx.Err() == nil {
		_ = a.session(ctx)
		select {
		case <-ctx.Done():
		case <-time.After(500 * time.Millisecond):
		}
	}
}

func (a *Agent) session(ctx context.Context) error {
	conn, _, err := websocket.Dial(ctx, a.URL, &websocket.DialOptions{HTTPClient: a.HTTP, HTTPHeader: http.Header{"Authorization": {"Bearer " + a.Token}, "X-Aethyrwatch-Server": {a.Server}}})
	if err != nil {
		return err
	}
	defer conn.CloseNow()
	conn.SetReadLimit(wire.MaxToAgent)
	a.mu.Lock()
	a.conn = conn
	protocol, old, middle := max(a.Protocol, wire.Protocol), a.Old, a.Middle
	a.mu.Unlock()
	hello := map[string]any{"protocol": protocol, "server": a.Server, "agent": "fake"}
	if !old {
		hello["actions"] = []string{"account.rank", "act", "players.stats"}
		hello["acts"] = map[string][]string{"admin": {"account.balance", "account.border", "account.give", "account.sr", "account.take", "heroes"}}
	}
	if !old && !middle {
		acts := hello["acts"].(map[string][]string)
		acts["admin"] = append(acts["admin"], gameActs...)
	}
	a.send("hello", "", hello)
	go func() {
		for ctx.Err() == nil && a.report() == nil {
			time.Sleep(a.Every)
		}
	}()
	for {
		_, raw, err := conn.Read(ctx)
		if err != nil {
			return err
		}
		var f wire.Frame
		if err := json.Unmarshal(raw, &f); err != nil {
			return err
		}
		if f.Type == "request" {
			go a.answer(ctx, f)
		}
	}
}

func (a *Agent) send(kind, id string, data any) error {
	raw, _ := json.Marshal(data)
	msg, _ := json.Marshal(wire.Frame{Type: kind, ID: id, Data: raw})
	a.mu.Lock()
	conn := a.conn
	a.mu.Unlock()
	if conn == nil {
		return nil
	}
	return conn.Write(context.Background(), websocket.MessageText, msg)
}

func (a *Agent) report() error {
	a.mu.Lock()
	a.st.Time = time.Now().UTC()
	a.st.Ticks += int64(a.Every / (16 * time.Millisecond))
	if a.st.Backup.Stored != nil {
		age := int64(time.Since(*a.st.Backup.Stored).Seconds())
		a.st.Backup.StoredAge = &age
	}
	a.recount()
	st := a.st
	a.mu.Unlock()
	return a.send("status", "", st)
}

func (a *Agent) recount() {
	s := &a.st.Server
	s.Players, s.SignedIn, s.Searching, s.Matches = len(a.players), len(a.players), 0, len(a.matches)
	in := 0
	for i := range a.matches {
		a.matches[i].Players = []map[string]any{}
	}
	for _, p := range a.players {
		if p.State == "queue" {
			s.Searching++
		}
		if p.Match != "" {
			in++
		}
		for i := range a.matches {
			if m := &a.matches[i]; m.ID == p.Match {
				m.Players = append(m.Players, map[string]any{"account": p.Account, "name": p.Name, "hero": "Hero " + string("AB"[len(m.Players)%2]), "team": len(m.Players)%2 + 1, "state": "playing"})
			}
		}
	}
	if !a.Old {
		s.InMatches = &in // a new one each time: a status that was sent has the other
	}
	for i := range a.matches {
		a.matches[i].Elapsed = int64(time.Since(a.matches[i].began).Seconds())
	}
}

func (a *Agent) answer(ctx context.Context, f wire.Frame) {
	var req struct {
		wire.Request
		Args json.RawMessage `json:"args"`
	}
	_ = json.Unmarshal(f.Data, &req)
	req.Request.Args = req.Args
	a.mu.Lock()
	a.asked = append(a.asked, req.Request)
	drop := a.drop != "" && strings.Contains(string(req.Args), a.drop)
	if drop {
		a.drop = ""
	}
	a.mu.Unlock()
	if drop {
		a.Drop("")
		return
	}
	res, err := a.do(ctx, req.Action, req.Actor, req.Args)
	if err != nil {
		_ = a.send("response", f.ID, wire.Response{Error: err.Error()})
		return
	}
	raw, _ := json.Marshal(res)
	_ = a.send("response", f.ID, wire.Response{OK: true, Result: raw, Sensitive: req.Action == "secrets.read"})
}

func (a *Agent) do(ctx context.Context, action string, by wire.Actor, raw json.RawMessage) (any, error) {
	var args struct {
		Name, Digest string
		Now          bool
		Act          string
		Args         map[string]string
	}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &args); err != nil {
			return nil, err
		}
	}
	switch action {
	case "act":
		return a.act(args.Act, args.Args)
	case "secrets.read":
		a.mu.Lock()
		defer a.mu.Unlock()
		code := a.settings["OW174_SIGNUP_CODE"]
		if a.Masked && code != "" {
			code = "<set>"
		}
		return map[string]string{"OW174_SIGNUP_CODE": code}, nil
	case "account.create":
		a.mu.Lock()
		defer a.mu.Unlock()
		if slices.ContainsFunc(a.accounts, func(v account) bool { return v.Name == args.Name }) {
			return nil, fmt.Errorf("there is an account %s already", args.Name)
		}
		a.accounts = append(a.accounts, account{Name: args.Name, Password: true})
		return map[string]string{"account": args.Name}, nil
	case "account.rank":
		a.mu.Lock()
		defer a.mu.Unlock()
		at := slices.IndexFunc(a.accounts, func(v account) bool { return v.Name == args.Name })
		if at < 0 || a.accounts[at].sr == nil {
			return map[string]any{"season": 0, "ratings": map[string]int{}}, nil
		}
		return map[string]any{"season": 32, "ratings": maps.Clone(a.accounts[at].sr)}, nil
	case "players.stats":
		a.mu.Lock()
		defer a.mu.Unlock()
		list := []wire.PlayerStats{}
		for i, v := range a.accounts {
			p := wire.PlayerStats{Account: v.Name, Shown: v.Name, LastOnline: time.Now().Unix()}
			if b := v.Balance; b != nil {
				p.Level, p.Credits, p.CompPoints, p.LeagueTokens = int64(b.Level), int64(b.Credits), int64(b.CompPoints), int64(b.LeagueTokens)
			}
			p.Season, p.Ratings, p.Skill = 32, map[string]int64{}, map[string]float64{}
			p.Matches, p.Wins = map[string]int64{"tank": int64(20 + i%30)}, map[string]int64{"tank": int64(10 + i%14)}
			for q, sr := range v.sr {
				p.Ratings[q], p.Skill[q] = int64(sr), float64(sr)+40
			}
			list = append(list, p)
		}
		return map[string]any{"players": list, "unread": a.Unread}, nil
	case "account.password":
		return map[string]string{"account": args.Name}, nil
	case "backup":
		return a.backup(), nil
	case "server.restart":
		return a.operate(ctx, wire.Restart, "", by.Name, args.Now)
	case "server.update":
		return a.operate(ctx, wire.Update, args.Digest, by.Name, false)
	case "operation.cancel":
		a.mu.Lock()
		defer a.mu.Unlock()
		if a.cancel == nil {
			return nil, fmt.Errorf("no operation is waiting for matches")
		}
		a.cancel()
		return nil, nil
	}
	return nil, fmt.Errorf("the agent has no action %q", action)
}

func (a *Agent) backup() wire.BackupFile {
	now := time.Now().UTC().Truncate(time.Second)
	f := wire.BackupFile{Name: a.Server + "-" + now.Format("20060102T150405Z") + ".tar.gz.age", Size: 3_100_000, SHA256: strings.Repeat("0", 64), Created: now}
	_ = a.send("upload_request", f.Name, f)
	time.Sleep(300 * time.Millisecond)
	a.Change(func(st *wire.Status) {
		if st.Backup.Made, st.Backup.Stored = &now, &now; !a.Old {
			st.Backup.Size = &f.Size
		}
	})
	return f
}

// act carries out an act of the game server. The answer is made while nothing can change what is in it.
func (a *Agent) act(name string, in map[string]string) (any, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	res, err := a.perform(name, in)
	if err != nil {
		return nil, err
	}
	raw, err := json.Marshal(res)
	return json.RawMessage(raw), err
}

// Admin answers an act as the game server itself does on its admin port: with the secrets that OpenWatch does not mask.
func (a *Agent) Admin(name string, in map[string]string) (any, error) {
	if name == "settings" {
		a.mu.Lock()
		defer a.mu.Unlock()
		list := []map[string]string{}
		for k, v := range a.settings {
			if k == "OW174_SIGNUP_CODE" && v != "" {
				v = "<set>"
			}
			list = append(list, map[string]string{"name": k, "value": v})
		}
		return map[string]any{"settings": list}, nil
	}
	return a.act(name, in)
}

func (a *Agent) perform(name string, in map[string]string) (any, error) {
	a.recount()
	at := slices.IndexFunc(a.accounts, func(v account) bool { return v.Name == in["name"] })
	if strings.HasPrefix(name, "account.") && at < 0 {
		return nil, fmt.Errorf("there is no account %s", in["name"])
	}
	leave := func(match string) {
		if match != "" {
			a.endMatch(match)
		}
		a.players = slices.DeleteFunc(a.players, func(p player) bool { return p.Account == in["name"] })
		a.accounts[at].InLobby = false
	}
	plays := ""
	for _, p := range a.players {
		if p.Account == in["name"] {
			plays = p.Match
		}
	}
	if res, err, ok := a.game.perform(name, in); ok {
		return res, err
	}
	switch name {
	case "players":
		return map[string]any{"players": a.players}, nil
	case "matches":
		return map[string]any{"matches": a.matches}, nil
	case "accounts":
		return a.accounts, nil
	case "suspects":
		return map[string]any{"suspects": []map[string]any{{"name": "pike", "strong": true, "signs": []string{"turns in steps that no mouse makes", "hits far above the usual for the hero"}, "matches": 9, "range": 1, "in_lobby": true},
			{"name": "vael", "strong": false, "signs": []string{"one sign", "another one"}, "matches": 4, "range": 4}}}, nil
	case "settings":
		list := []map[string]string{}
		for k, v := range a.settings {
			if k == "OW174_SIGNUP_CODE" && v != "" {
				v = "[redacted]"
			}
			list = append(list, map[string]string{"name": k, "value": v})
		}
		return map[string]any{"settings": list}, nil
	case "setting.set":
		a.settings[in["name"]] = in["value"]
		return map[string]string{"name": in["name"]}, nil
	case "changes":
		return a.game.changes(a.settings, a.st.Server.Limit), nil
	case "events":
		list := []map[string]any{}
		for _, e := range []string{"Event A", "Event B", "Event C"} {
			list = append(list, map[string]any{"name": e, "available": true, "active": e == a.event})
		}
		return list, nil
	case "event.all":
		a.event = in["event"]
		return map[string]string{"event": a.event}, nil
	case "server.info":
		return map[string]any{"players": a.st.Server.Players, "matches": a.st.Server.Matches, "searching": a.st.Server.Searching, "started": a.st.Server.Started}, nil
	case "login":
		return map[string]int{"limit": a.st.Server.Limit, "signed_in": len(a.players)}, nil
	case "login.set":
		a.st.Server.Limit, _ = strconv.Atoi(in["limit"])
		return map[string]int{"limit": a.st.Server.Limit}, nil
	case "notice.all":
		return map[string]int{"players": len(a.players)}, nil
	case "log.tail":
		now := time.Now().UTC().Format(time.RFC3339)
		return map[string]any{"lines": []map[string]string{{"time": now, "level": "INFO", "text": "the lobby listens"}, {"time": now, "level": "ERROR", "text": "the data pack cannot be read"}}}, nil
	case "level.all", "sr.all":
		if made := a.st.Backup.Made; made == nil || time.Since(*made) > 15*time.Minute {
			return nil, fmt.Errorf("make a backup first")
		}
	case "signins.clear":
		return map[string]any{"cleared": 3, "left": 37, "message": "3 unused sign-ins forgotten"}, nil
	case "audit.list":
		at := time.Now().Add(-time.Hour).UTC()
		entry := func(seq int, actor, act string, args map[string]any) map[string]any {
			return map[string]any{"seq": seq, "time": at.Add(time.Duration(seq) * time.Second).Format(time.RFC3339Nano), "actor": actor, "act": act, "args": args}
		}
		return map[string]any{"total": 1840, "entries": []any{entry(1837, "admin", "setting.set", map[string]any{"name": "OW174_SIGNUP_CODE", "value": "magenta-otter-42"}),
			entry(1838, "admin", "account.ban-address", map[string]any{"name": "fenwick", "address": "203.0.113.9"}), entry(1839, "chat admin halden", "account.kick", map[string]any{"name": "pike"}),
			entry(1840, "admin", "match.set", map[string]any{"players": "2"})}}, nil
	case "audit.verify":
		return map[string]int{"entries": 1840}, nil
	case "bodies":
		return map[string]any{"bodies": []map[string]any{{"guid": "0x02E0000000000001", "name": "Hero A", "role": "Tank", "npc": false}, {"guid": "0x02E0000000000002", "name": "Hero B", "role": "Support", "npc": false},
			{"guid": "0x02E0000000000A01", "name": "Training Bot", "npc": true}}}, nil
	case "bots":
		return map[string]any{"bots": a.bots}, nil
	case "match.snapshot":
		list := []map[string]any{}
		for i, p := range a.players {
			if p.Match == in["match"] {
				list = append(list, map[string]any{"id": fmt.Sprintf("0x%08X", i+1), "kind": "player", "account": p.Account, "team": i % 2, "position": []float64{float64(i), 0, -20.25}, "alive": true, "health": 200})
			}
		}
		for i, b := range a.bots {
			if b.Match == in["match"] {
				list = append(list, map[string]any{"id": "0x" + b.Entity, "kind": "bot", "account": b.Name, "team": 1, "position": []float64{5, 0, float64(i)}, "alive": true, "health": 150})
			}
		}
		return map[string]any{"match": in["match"], "entities": list}, nil
	case "bot":
		at := slices.IndexFunc(a.players, func(p player) bool { return p.Account == in["account"] && p.Match != "" })
		if at < 0 {
			return nil, fmt.Errorf("%s is in no match", in["account"])
		}
		a.bots = append(a.bots, bot{in["account"], fmt.Sprintf("Bot %d", len(a.bots)+1), "Hero A", a.players[at].Match, fmt.Sprintf("%08X", 0x101+len(a.bots))})
	case "bots.remove":
		n := len(a.bots)
		a.bots = slices.DeleteFunc(a.bots, func(b bot) bool { return b.Account == in["account"] })
		return n - len(a.bots), nil
	case "bot.hurt", "bot.ult", "bot.press", "bot.teleport", "hero", "teleport", "player.face", "player.heal", "player.cooldown", "ult", "phase-time", "match.join":
	case "match.end":
		n := a.endMatch(in["id"])
		if n < 0 {
			return nil, fmt.Errorf("there is no such match")
		}
		return map[string]any{"ended": true, "sent_home": n}, nil
	case "account.kick":
		leave("")
	case "account.ban":
		leave(plays)
		a.accounts[at].Banned, a.accounts[at].Reason, a.accounts[at].SuspendedUntil = true, in["reason"], ""
	case "account.unban":
		a.accounts[at].Banned, a.accounts[at].Reason = false, ""
	case "account.suspend":
		leave(plays)
		n, _ := strconv.Atoi(strings.TrimRight(in["until"], "dhm"))
		a.accounts[at].SuspendedUntil, a.accounts[at].Reason = time.Now().Add(time.Duration(n)*24*time.Hour).UTC().Format(time.RFC3339), in["reason"]
	case "account.unsuspend":
		a.accounts[at].SuspendedUntil, a.accounts[at].Reason = "", ""
	case "account.admin":
		a.accounts[at].Admin = in["on"] == "true"
	case "account.delete":
		leave("")
		a.accounts = slices.Delete(a.accounts, at, at+1)
	case "heroes":
		list := []map[string]string{}
		for _, h := range []string{"Hero C", "Hero A", "Hero B"} {
			list = append(list, map[string]string{"guid": "0x1", "name": h, "role": "Tank"})
		}
		for _, id := range []string{"0x02E0000000000A01", "0x02E0000000000A02"} { // the real list has robots too, and some share a name
			list = append(list, map[string]string{"guid": id, "name": "Training Bot", "role": ""})
		}
		return map[string]any{"heroes": list}, nil
	case "event.set":
		at := slices.IndexFunc(a.accounts, func(v account) bool { return v.Name == in["account"] })
		if at < 0 {
			return nil, fmt.Errorf("there is no account %s", in["account"])
		}
		a.accounts[at].Event = in["event"]
	case "account.balance":
		v := a.accounts[at]
		b := *cmp.Or(v.Balance, &balance{Level: 1})
		b.Boxes = slices.Clone(b.Boxes)
		for arg, to := range map[string]*int{"level": &b.Level, "credits": &b.Credits, "comp_points": &b.CompPoints, "league_tokens": &b.LeagueTokens} {
			if in[arg] != "" {
				*to, _ = strconv.Atoi(in[arg])
			}
		}
		if in["boxes"] != "" {
			kind, _ := strconv.Atoi(in["box_type"])
			n, _ := strconv.Atoi(in["boxes"])
			k := slices.IndexFunc(b.Boxes, func(x box) bool { return x.Type == kind })
			if k < 0 {
				k, b.Boxes = len(b.Boxes), append(b.Boxes, box{Type: kind, Name: "Box"})
			}
			if b.Boxes[k].Count += n; b.Boxes[k].Count < 0 {
				return nil, fmt.Errorf("the balance cannot be changed so: boxes would be %d, and it goes from 0", b.Boxes[k].Count)
			}
			b.Boxes = slices.DeleteFunc(b.Boxes, func(x box) bool { return x.Count == 0 })
		}
		a.accounts[at].Balance = &b
		return b, nil
	case "account.sr":
		sr, _ := strconv.Atoi(in["sr"])
		all := maps.Clone(a.accounts[at].sr)
		if all == nil {
			all = map[string]int{}
		}
		for _, q := range []string{"tank", "damage", "support", "open"} {
			if in["queue"] == q || in["queue"] == "all" {
				all[q] = sr
			}
		}
		a.accounts[at].sr = all
	case "items":
		at := slices.IndexFunc(a.accounts, func(v account) bool { return v.Name == in["account"] })
		if at < 0 {
			return nil, fmt.Errorf("there is no account %s", in["account"])
		}
		list := []map[string]any{}
		for i, rarity := range []string{"Common", "Rare", "Epic", "Legendary"} {
			id, name := fmt.Sprintf("0x%016X", 0x0250000000000001+i), ""
			if i == 0 {
				name = "Item A"
			}
			list = append(list, map[string]any{"guid": id, "name": name, "rarity": rarity, "owned": slices.Contains(a.accounts[at].single, id)})
		}
		return map[string]any{"groups": []any{map[string]any{"name": "Hero A", "kinds": []any{map[string]any{"kind": "skin", "items": list}}}}}, nil
	case "account.give", "account.take":
		if in["items"] != "all" {
			left := slices.DeleteFunc(slices.Clone(a.accounts[at].single), func(v string) bool { return v == in["items"] })
			if name == "account.give" {
				left = append(left, in["items"])
			}
			a.accounts[at].single = left
			return map[string]int{"changed": 1}, nil
		}
		was := a.accounts[at].items
		if a.accounts[at].items = 120; name == "account.take" {
			a.accounts[at].items = 0
		}
		return map[string]int{"changed": max(a.accounts[at].items-was, was-a.accounts[at].items)}, nil
	case "account.avoids":
		until := time.Now().Add(5 * 24 * time.Hour).Unix()
		list := []map[string]any{}
		for _, n := range a.accounts[at].avoids {
			list = append(list, map[string]any{"name": n, "until": until})
		}
		return map[string]any{"account": in["name"], "avoids": list, "avoided_by": []map[string]any{{"name": "sedge", "until": until}}}, nil
	case "account.unavoid":
		n := len(a.accounts[at].avoids)
		a.accounts[at].avoids = slices.DeleteFunc(slices.Clone(a.accounts[at].avoids), func(v string) bool { return in["player"] == "" || v == in["player"] })
		return map[string]any{"account": in["name"], "ended": n - len(a.accounts[at].avoids)}, nil
	case "account.ban-ip":
		leave(plays)
		a.accounts[at].Banned, a.accounts[at].Reason = true, in["reason"]
		return "ended 1 sign-ins, 0 login streams and 0 password sessions; 2 addresses barred", nil
	case "account.say", "account.notice":
		if !a.accounts[at].InLobby {
			return nil, fmt.Errorf("the account %s is not in the lobby", in["name"])
		}
	case "account.letter", "account.ban-address", "account.testban", "challenge.set", "event.greet", "team.set", "start":
	case "challenges":
		return []map[string]any{{"name": "remix_a", "title": "Challenge A", "event": "Event A"}, {"name": "remix_b", "title": "Challenge B", "event": "Event B"}}, nil
	case "account.silence", "account.unsilence", "account.rename", "account.border", "account.comp-suspend", "account.comp-unsuspend":
	default:
		return nil, fmt.Errorf("the act %q is not on the agent's list", name)
	}
	return "done", nil
}

func (a *Agent) endMatch(id string) int {
	n := len(a.matches)
	if a.matches = slices.DeleteFunc(a.matches, func(m match) bool { return m.ID == id }); len(a.matches) == n {
		return -1
	}
	home := 0
	for i := range a.players {
		if p := &a.players[i]; p.Match == id {
			p.State, p.Match, p.Hero = "menu", "", ""
			home++
		}
	}
	return home
}

// operate plays an operation through, with the phases and texts of the real agent.
func (a *Agent) operate(ctx context.Context, kind, digest, by string, now bool) (wire.Operation, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.st.Operation != nil {
		return wire.Operation{}, fmt.Errorf("another operation is running")
	}
	old, broken := a.st.Server.Image, a.st.LastOperation.Broken()
	if broken {
		old = a.st.LastOperation.OldImage
	}
	op := wire.Operation{ID: rand.Text()[:16], Kind: kind, Actor: by, Phase: wire.Preparing, OldImage: old, NewImage: old, Began: time.Now().UTC(), Limit: a.st.Server.Limit}
	if last := a.st.LastOperation; last != nil && last.LimitSaved {
		op.LimitSaved, op.Limit = true, last.Limit
	}
	if kind == wire.Update {
		op.NewImage = strings.Split(old, "@")[0] + "@" + digest
	}
	a.st.Operation = &op
	unwell, lost := a.unwell, a.lost
	a.unwell, a.lost = false, false
	go a.play(ctx, op, now || broken, unwell || lost, lost)
	return op, nil
}

func (a *Agent) play(ctx context.Context, op wire.Operation, now, unwell, lost bool) {
	limit := op.Limit
	step := func(phase, detail string) {
		op.Phase, op.Detail = phase, detail
		o := op
		a.Change(func(st *wire.Status) { st.Operation = &o })
		_ = a.send("operation", "", o)
		time.Sleep(a.Pace)
	}
	end := func(ok bool, detail string) {
		op.OK, op.LimitSaved = ok, false
		a.Change(func(st *wire.Status) { st.Server.Limit = limit })
		step(wire.Restoring, detail)
		op.Phase, op.Ended = wire.Finished, time.Now().UTC()
		o := op
		a.Change(func(st *wire.Status) { st.Operation, st.LastOperation = nil, &o })
		_ = a.send("operation", "", o)
	}
	if op.Kind == wire.Update {
		step(wire.Preparing, "downloading the new version and its data pack")
		step(wire.Preparing, "backing up")
		a.backup()
	}
	if !now {
		wait, cancel := context.WithCancel(ctx)
		defer cancel()
		a.mu.Lock()
		a.cancel = cancel
		a.mu.Unlock()
		op.LimitSaved = true
		a.Change(func(st *wire.Status) { st.Server.Limit = 1 })
		step(wire.Draining, "waiting for the matches to end")
		for wait.Err() == nil {
			a.mu.Lock()
			n := len(a.matches)
			a.mu.Unlock()
			if n == 0 {
				break
			}
			if d := fmt.Sprintf("waiting for %d matches", n); d != op.Detail {
				step(wire.Draining, d)
			}
			a.mu.Lock()
			if !a.stuck && len(a.matches) > 0 {
				a.endMatch(a.matches[0].ID)
			}
			a.mu.Unlock()
			select {
			case <-wait.Done():
			case <-time.After(a.Pace):
			}
		}
		a.mu.Lock()
		a.cancel = nil
		a.mu.Unlock()
		if wait.Err() != nil {
			end(false, "the server was not touched: cancelled")
			return
		}
	}
	step(wire.Stopping, "stopping the server")
	a.mu.Lock()
	a.players, a.matches = nil, nil
	a.mu.Unlock()
	if op.Kind == wire.Update {
		a.Change(func(st *wire.Status) {
			st.Server.Image, st.Server.Up, st.Server.Error = op.NewImage, false, "the server does not run"
		})
		step(wire.Swapping, "starting the new version")
		if unwell {
			why := "the new version is not healthy: no healthy answer within 4m0s: it did not answer"
			step(wire.RollingBack, why)
			if lost {
				op.Phase, op.Ended, op.RollbackFailed = wire.Finished, time.Now().UTC(), true
				op.Detail = why + "; THE ROLLBACK FAILED TOO: install another version, or repair the server by hand: no space left on device"
				o := op
				a.Change(func(st *wire.Status) { st.Operation, st.LastOperation = nil, &o })
				_ = a.send("operation", "", o)
				return
			}
			a.Change(func(st *wire.Status) { st.Server.Image, st.Server.Up, st.Server.Error = op.OldImage, true, "" })
			end(false, "rolled back: "+why)
			return
		}
	}
	a.Change(func(st *wire.Status) {
		st.Server.Up, st.Server.Error, st.Server.Started = true, "", time.Now().UTC().Format(time.RFC3339)
	})
	end(true, "done")
}

// NoInvite takes the invite code away.
func (a *Agent) NoInvite() { a.mu.Lock(); a.settings["OW174_SIGNUP_CODE"] = ""; a.mu.Unlock() }

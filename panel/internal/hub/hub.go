// Package hub holds the agents' connections and what is known of each server.
package hub

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/aethyriion/aethyrwatch/panel/internal/images"
	"github.com/aethyriion/aethyrwatch/panel/internal/store"
	"github.com/aethyriion/aethyrwatch/panel/internal/wire"
)

const (
	// silence is how long a server may send no status until it counts as offline.
	silence = 30 * time.Second
	// gone is how long a temporary server may be silent until it is not listed any more.
	gone = 10 * time.Minute
	// accountsEvery is how often the account list is read for its count while somebody looks.
	accountsEvery = time.Minute
)

// Tickets gives an agent an address for one backup.
type Tickets interface {
	Ticket(ctx context.Context, server string, f wire.BackupFile) (wire.Ticket, error)
}

// Hub is all servers.
type Hub struct {
	Store    *store.Store
	Images   *images.Watcher
	Upstream *images.Upstream // nil: nobody looks for imports
	Tickets  Tickets
	Log      *slog.Logger
	Location *time.Location

	mu       sync.Mutex
	servers  map[string]*server
	watchers map[chan struct{}]bool
}

// server is what is known of one server. The hub's lock guards it.
type server struct {
	store.Server
	use     *use
	conn    *conn
	agent   wire.Hello
	gains   []store.Gain // the last 25 hours, oldest first
	op      *store.Operation
	updated time.Time // when the running version was put in
	size    int64     // of the stored backup
	manual  int       // backups that staff asked for and that still run

	players  []Player
	matches  []Match
	suspects map[string]bool
	listsAt  time.Time
	countAt  time.Time

	progressAt time.Time // when the players' progress is read next
	onlineAt   time.Time // when it was last kept who plays
	gone       []string  // accounts that staff deleted, until the history has forgotten them
}

// Player is a connected player.
type Player struct {
	Account string `json:"account"`
	Name    string `json:"name"`
	State   string `json:"state"` // menu, queue or match
	Match   string `json:"match,omitempty"`
	Hero    string `json:"hero,omitempty"`
	Suspect bool   `json:"suspect,omitempty"`
}

// Match is a running match.
type Match struct {
	ID      string `json:"id"`
	Label   string `json:"label"`
	Queue   string `json:"queue"`
	Map     string `json:"map"`
	Mode    string `json:"mode"`
	Phase   string `json:"phase"`
	Began   int64  `json:"began"` // Unix seconds
	Players int    `json:"players"`
}

// New reads the servers from the database.
func New(ctx context.Context, s *store.Store, tickets Tickets, log *slog.Logger, loc *time.Location) (*Hub, error) {
	h := &Hub{Store: s, Tickets: tickets, Log: log, Location: loc, servers: map[string]*server{}, watchers: map[chan struct{}]bool{}}
	list, err := s.Servers(ctx)
	if err != nil {
		return nil, err
	}
	for _, v := range list {
		if err := h.add(ctx, v); err != nil {
			return nil, err
		}
	}
	return h, nil
}

func (h *Hub) add(ctx context.Context, v store.Server) error {
	s := &server{Server: v, use: &use{}}
	var err error
	if s.gains, err = h.Store.Gains(ctx, v.Name, time.Now().Add(-25*time.Hour)); err != nil {
		return err
	}
	if s.op, err = h.Store.LastOperation(ctx, v.Name); err != nil {
		return err
	}
	if s.updated, err = h.Store.LastUpdate(ctx, v.Name); err != nil {
		return err
	}
	if v.Status != nil && v.Status.Backup.Stored != nil {
		if s.size, err = h.Store.BackupSize(ctx, v.Name, *v.Status.Backup.Stored); err != nil {
			return err
		}
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.servers[v.Name] = s
	return nil
}

// Add makes a new server, whose agent has not connected yet.
func (h *Hub) Add(ctx context.Context, name, label, token string, temporary bool) error {
	hash := store.Hash(token)
	id, err := h.Store.AddServer(ctx, name, label, hash, temporary)
	if err != nil {
		return err
	}
	return h.add(ctx, store.Server{ID: id, Name: name, Label: label, TokenHash: hash, TokenMade: time.Now(), Temporary: temporary})
}

// Rotate replaces a server's token and ends the connection made with the old one.
func (h *Hub) Rotate(ctx context.Context, name, token string) error {
	hash := store.Hash(token)
	if err := h.Store.SetToken(ctx, name, hash); err != nil {
		return err
	}
	h.mu.Lock()
	s := h.servers[name]
	var old *conn
	if s != nil {
		s.TokenHash, s.TokenMade, old = hash, time.Now(), s.conn
		s.conn = nil
	}
	h.mu.Unlock()
	if old != nil {
		old.end("the token was replaced")
	}
	h.Tell()
	return nil
}

// Describe changes a server's label, or whether it is public or temporary.
func (h *Hub) Describe(ctx context.Context, name string, d store.Describe) error {
	if err := h.Store.Describe(ctx, name, d); err != nil {
		return err
	}
	h.mu.Lock()
	if s := h.servers[name]; s != nil {
		if d.Label != nil {
			s.Label = *d.Label
		}
		if d.Public != nil {
			s.Public = *d.Public
		}
		if d.Temporary != nil {
			s.Temporary = *d.Temporary
		}
	}
	h.mu.Unlock()
	h.Tell()
	return nil
}

// Name finds the server with an ID. The panel's addresses have the ID; everything behind them goes by the name that the agent
// signs in with.
func (h *Hub) Name(id string) (name string, ok bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, s := range h.servers {
		if s.ID == id {
			return s.Name, true
		}
	}
	return "", false
}

// Watch gives a channel that gets a signal when something changed. While anyone watches, the hub reads the players and the
// matches after each status; else only often enough for the players' history.
func (h *Hub) Watch() (changed <-chan struct{}, stop func()) {
	ch := make(chan struct{}, 1)
	ch <- struct{}{}
	h.mu.Lock()
	h.watchers[ch] = true
	var stale []string
	for name, s := range h.servers {
		if time.Since(s.listsAt) > silence {
			stale = append(stale, name)
		}
	}
	h.mu.Unlock()
	for _, name := range stale {
		h.Refresh(name)
	}
	return ch, func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		delete(h.watchers, ch)
	}
}

// Tell signals everyone who watches.
func (h *Hub) Tell() {
	h.mu.Lock()
	defer h.mu.Unlock()
	for ch := range h.watchers {
		select {
		case ch <- struct{}{}:
		default: // a signal is waiting there already
		}
	}
}

// Run does what time brings: it keeps the counters, tidies the database, and notices who fell silent.
func (h *Hub) Run(ctx context.Context) {
	every := time.NewTicker(5 * time.Second)
	defer every.Stop()
	live := map[string]bool{}
	var saved, tidied time.Time
	for {
		select {
		case <-ctx.Done():
			last, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
			defer cancel()
			h.save(last)
			return
		case now := <-every.C:
			for _, s := range h.List() {
				if is := s.answers(now); is != live[s.Name] {
					live[s.Name] = is
					h.Log.Info("server", "name", s.Name, "answers", is)
					h.Tell()
				}
			}
			h.keep(now)
			if now.Sub(saved) >= time.Minute {
				saved = now
				h.save(ctx)
			}
			if now.Sub(tidied) >= time.Hour {
				tidied = now
				if err := h.Store.Tidy(ctx); err != nil {
					h.Log.Warn("the database cannot be tidied", "error", err)
				}
			}
		}
	}
}

// save writes each server's last status and the gains of the last minutes.
func (h *Hub) save(ctx context.Context) {
	for _, s := range h.List() {
		if s.Status == nil {
			continue
		}
		// Two minutes: the last one, which is complete now, and the one that runs.
		gains := s.gains[max(0, len(s.gains)-3):]
		if err := h.Store.SaveStatus(ctx, s.Name, s.Status, s.StatusAt, s.Accounts, gains); err != nil {
			h.Log.Error("a status cannot be kept", "server", s.Name, "error", err)
		}
	}
}

// List gives a copy of every server, by label. The lists in it are never changed, only replaced.
func (h *Hub) List() []server {
	h.mu.Lock()
	defer h.mu.Unlock()
	list := make([]server, 0, len(h.servers))
	for _, s := range h.servers {
		c := *s
		c.gains = slices.Clone(s.gains)
		list = append(list, c)
	}
	slices.SortFunc(list, func(a, b server) int { return strings.Compare(a.Label+"\x00"+a.Name, b.Label+"\x00"+b.Name) })
	return list
}

func (s *server) answers(now time.Time) bool {
	return s.conn != nil && s.Status != nil && now.Sub(s.StatusAt) < silence
}

// took handles a new status.
func (h *Hub) took(ctx context.Context, c *conn, st *wire.Status) {
	now := time.Now()
	h.mu.Lock()
	s := h.servers[c.server]
	if s.conn != c {
		h.mu.Unlock()
		return
	}
	old := s.Status
	s.gains = gain(s.gains, old, st, now)
	s.Status, s.StatusAt = st, now
	manual, watched := s.manual > 0, len(h.watchers) > 0
	h.mu.Unlock()

	for _, op := range []*wire.Operation{st.LastOperation, st.Operation} {
		if op != nil {
			h.operation(ctx, c.server, op)
		}
	}
	if stored := st.Backup.Stored; stored != nil {
		size, err := int64(0), error(nil)
		if b := st.Backup; b.Size != nil && b.Made != nil && b.Made.Equal(*stored) {
			size = *b.Size // the agent's own word is about the newest one made
		} else {
			size, err = h.Store.BackupSize(ctx, c.server, *stored)
		}
		if err == nil {
			h.mu.Lock()
			s.size = size
			h.mu.Unlock()
		}
		if old != nil && (old.Backup.Stored == nil || stored.After(*old.Backup.Stored)) && !manual {
			text := "Stored the daily backup"
			if st.Operation != nil {
				text = "Stored the backup before the update"
			}
			h.note(ctx, c.server, c.use, "backup", text, "", store.OK)
		}
	}
	if watched {
		h.Refresh(c.server)
	}
	h.Tell()
}

// note writes an entry that nobody of the staff asked for.
func (h *Hub) note(ctx context.Context, server string, u *use, action, text, detail, result string) {
	if h.entry(ctx, server, u) {
		h.log(ctx, store.Entry{Server: server, Action: action, Text: text, Detail: detail, Result: result})
	}
}

func (h *Hub) log(ctx context.Context, e store.Entry) {
	e.Actor, e.Role = "agent", store.Agent
	if _, err := h.Store.Audit.Add(ctx, e); err != nil {
		h.Log.Error("an entry is not in the audit log", "server", e.Server, "action", e.Action, "error", err)
	}
}

// gain adds what the counters gained since the last status to the minute that runs.
func gain(gains []store.Gain, old, st *wire.Status, now time.Time) []store.Gain {
	if old == nil {
		return gains // nobody knows how long these totals took to grow
	}
	a, b := old.Counters, st.Counters
	if b.Ticks < a.Ticks || b.TicksSkipped < a.TicksSkipped || b.MatchesRefused < a.MatchesRefused {
		a = wire.Counters{} // the agent started again, and all of them went back to 0
	}
	minute := now.UTC().Truncate(time.Minute)
	if n := len(gains); n == 0 || gains[n-1].Minute.Before(minute) {
		gains = append(gains, store.Gain{Minute: minute})
	}
	g := &gains[len(gains)-1]
	g.Ticks += b.Ticks - a.Ticks
	g.Skipped += b.TicksSkipped - a.TicksSkipped
	g.Refused += b.MatchesRefused - a.MatchesRefused
	for len(gains) > 0 && now.Sub(gains[0].Minute) > 25*time.Hour {
		gains = gains[1:]
	}
	return gains
}

// Refresh reads the players and the matches of a server, and now and then its accounts, without waiting for it.
func (h *Hub) Refresh(name string) {
	h.mu.Lock()
	s := h.servers[name]
	if s == nil || s.conn == nil || s.Status == nil || !s.Status.Server.Up || !s.conn.reading.CompareAndSwap(false, true) {
		h.mu.Unlock()
		return
	}
	c, count := s.conn, time.Since(s.countAt) > accountsEvery
	h.mu.Unlock()
	go func() {
		defer c.reading.Store(false)
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		players, err := h.read(ctx, c, name, count)
		if err == nil {
			err = h.online(ctx, c, name, players)
		}
		if err != nil && !errors.Is(err, ErrOffline) && !errors.Is(err, ErrUnknown) {
			h.warn(c.use, "the lists cannot be read", "server", name, "error", err)
		}
		h.Tell()
	}()
}

// Reader is the panel itself, for what it reads without a staff member asking.
var Reader = wire.Actor{Name: "panel", Role: wire.Moderator}

func (h *Hub) read(ctx context.Context, c *conn, name string, count bool) ([]Player, error) {
	ask := func(act string, into any) error {
		res, err := c.do(ctx, "act", Reader, wire.Act{Act: act}, 15*time.Second)
		if err != nil {
			return err
		}
		return json.Unmarshal(res.Result, into)
	}
	var players struct {
		Players wire.Few[Player] `json:"players"`
	}
	var matches struct {
		Matches wire.Few[struct {
			Match
			CardName string            `json:"card_name"`
			Elapsed  int64             `json:"elapsed_s"`
			Players  []json.RawMessage `json:"players"`
		}] `json:"matches"`
	}
	if err := errors.Join(ask("players", &players), ask("matches", &matches)); err != nil {
		return nil, err
	}
	now := time.Now()
	list := make([]Match, 0, len(matches.Matches))
	for _, m := range matches.Matches {
		if m.Queue = m.CardName; m.Queue == "" {
			m.Queue = "Custom"
		}
		m.Label = title(m.Label)
		m.Began, m.Match.Players = now.Unix()-m.Elapsed, len(m.Players)
		list = append(list, m.Match)
	}
	var accounts wire.Few[struct{}]
	var suspects struct {
		Suspects wire.Few[struct{ Name string }] `json:"suspects"`
	}
	if count {
		if err := errors.Join(ask("accounts", &accounts), ask("suspects", &suspects)); err != nil {
			return nil, err
		}
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	s := h.servers[name]
	if count {
		n := len(accounts)
		s.Accounts, s.countAt, s.suspects = &n, now, map[string]bool{}
		for _, v := range suspects.Suspects {
			s.suspects[v.Name] = true
		}
	}
	for i := range players.Players {
		players.Players[i].Suspect = s.suspects[players.Players[i].Account]
	}
	if players.Players == nil {
		players.Players = []Player{} // nobody is there: nil would mean that the list is not known
	}
	s.players, s.matches, s.listsAt = players.Players, list, now
	return s.players, nil
}

func title(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

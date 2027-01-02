package hub

import (
	"slices"
	"time"

	"github.com/aethyriion/aethyrwatch/panel/internal/images"
	"github.com/aethyriion/aethyrwatch/panel/internal/store"
	"github.com/aethyriion/aethyrwatch/panel/internal/wire"
)

func digest(ref string) string { return images.Digest(ref) }

// drain is the longest an agent waits for matches. agent/PROTOCOL.md gives it.
const drain = 20 * time.Minute

// The states of a server.
const (
	Live       = "live"
	Down       = "down"       // its agent answers, the game server does not
	Updating   = "updating"   //
	Restarting = "restarting" //
	Starting   = "starting"   // a new machine: the first start is under way
	Offline    = "offline"    // its agent does not answer
	TooNew     = "too_new"    // its agent speaks a newer protocol
)

// View is a server as a browser sees it. A moderator's view has none of the fields marked as the admins'.
type View struct {
	ID     string    `json:"id"` // in addresses
	Name   string    `json:"name"`
	Label  string    `json:"label"`
	State  string    `json:"state"`
	SeenAt time.Time `json:"seen_at"`

	Players   int  `json:"players"`
	Matches   int  `json:"matches"`
	InMatches *int `json:"in_matches"` // nil: not known
	Searching int  `json:"searching"`
	SignedIn  int  `json:"signed_in"`
	Waiting   int  `json:"waiting"`
	Limit     int  `json:"limit"`
	Accounts  *int `json:"accounts"`

	// The lists are nil until they were read.
	PlayerList []Player `json:"player_list"`
	MatchList  []Match  `json:"match_list"`

	Version   string     `json:"version"` // the start of the image's digest
	Started   string     `json:"started"`
	Operation *Operation `json:"operation"` // the one that runs
	Temporary bool       `json:"temporary,omitempty"`

	// For admins alone.
	Error     string         `json:"error,omitempty"`
	Machine   *Machine       `json:"machine,omitempty"`
	Backup    *Backup        `json:"backup,omitempty"`
	Update    *images.Update `json:"update,omitempty"`
	NoUpdates string         `json:"no_updates,omitempty"` // why the panel cannot look for a new version
	Last      *Operation     `json:"last_operation,omitempty"`
	Broken    *Broken        `json:"broken,omitempty"`
	Profiles  bool           `json:"profiles,omitempty"` // its agent can change what players have
	Game      bool           `json:"game,omitempty"`     // its agent can change the game's rules
}

// Broken is a server on which an update failed, and going back too. It needs a person.
type Broken struct {
	Failed  string `json:"failed"`  // the newest version, when it is one that failed here: nothing better is published
	Digest  string `json:"digest"`  // of the previous version, which the agent can go back to
	ID      string `json:"id"`      // the digest's start
	Version string `json:"version"` // OpenWatch's, when it is known
}

// Machine is how the host does.
type Machine struct {
	wire.Host
	SkippedPercent *float64 `json:"skipped_percent"` // of the ticks in the last hour; nil: no ticks were counted
	RefusedToday   int64    `json:"refused_today"`
}

// Backup is the newest stored backup.
type Backup struct {
	Stored *time.Time `json:"stored"`
	Size   int64      `json:"size"` // 0: not known
}

// Operation is a restart or an update.
type Operation struct {
	ID       string       `json:"id"`
	Kind     string       `json:"kind"`
	Phase    string       `json:"phase"`
	Actor    string       `json:"actor,omitempty"`
	Old      string       `json:"old"`
	New      string       `json:"new"`
	Began    time.Time    `json:"began"`
	Ended    time.Time    `json:"ended,omitzero"`
	Deadline *time.Time   `json:"deadline"` // when the wait for matches ends at the latest
	Size     int64        `json:"size"`     // of the new image, in bytes; 0: not known
	Steps    []store.Step `json:"steps"`
	Waiting  int          `json:"waiting"`
	Matches  int          `json:"matches"`
	OK       bool         `json:"ok"`
	FromCopy bool         `json:"from_copy"` // it goes on from a failed rollback: no backup is made, and nobody plays
	Lost     bool         `json:"lost"`      // going back failed too
	Detail   string       `json:"detail,omitempty"`
}

// Views gives every server whose agent connected at least once, as role may see it. A temporary one that is gone is not among them.
func (h *Hub) Views(role wire.Role) []View {
	now := time.Now()
	views := []View{}
	for _, s := range h.List() {
		if !s.StatusAt.IsZero() && !(s.Temporary && now.Sub(s.StatusAt) > gone) {
			views = append(views, h.view(&s, role, now))
		}
	}
	return views
}

func (h *Hub) view(s *server, role wire.Role, now time.Time) View {
	st := s.Status
	if st == nil {
		st = &wire.Status{}
	}
	v := View{ID: s.ID, Temporary: s.Temporary, Name: s.Name, Label: s.Label, State: s.state(now), SeenAt: s.StatusAt, Players: st.Server.Players, Matches: st.Server.Matches,
		InMatches: st.Server.InMatches, Searching: st.Server.Searching, SignedIn: st.Server.SignedIn, Waiting: st.Server.Waiting, Limit: st.Server.Limit, Accounts: s.Accounts,
		PlayerList: s.players, MatchList: s.matches, Started: st.Server.Started, Version: images.Short(st.Server.Image)}
	admin := role == wire.Admin
	if op := st.Operation; op != nil && op.LimitSaved {
		v.Limit = op.Limit // the server's own is 1 for as long as nobody may come in
	} else if last := st.LastOperation; op == nil && last != nil && last.LimitSaved {
		v.Limit = last.Limit // and after an operation that could not give it back yet
	}
	if s.op != nil {
		o := operationView(s.op, admin)
		o.Size = h.Images.Get(s.Name, digest(s.op.NewImage)).Size
		if st.Operation != nil && st.Operation.ID == s.op.ID && s.op.Phase != wire.Finished {
			o.FromCopy = st.LastOperation.Broken()
			v.Operation = o
		} else if s.op.Phase == wire.Finished && admin {
			v.Last = o
		}
	}
	if !admin {
		return v
	}
	v.Error = st.Server.Error
	v.Profiles = s.conn != nil && s.agent.Edits()
	v.Game = s.conn != nil && s.agent.Rules()
	v.Machine = &Machine{Host: st.Host, RefusedToday: s.refused(now.In(h.Location))}
	if ticks, skipped := s.ticks(now); ticks > 0 {
		p := 100 * float64(skipped) / float64(ticks)
		v.Machine.SkippedPercent = &p
	}
	v.Backup = &Backup{Stored: st.Backup.Stored, Size: s.size}
	if (v.State == Live || v.State == Down) && !s.Temporary { // a temporary one is there to try the version it has
		var bad []string
		if s.op != nil {
			bad = s.op.Bad
		}
		running := digest(st.Server.Image)
		if last := st.LastOperation; last.Broken() {
			running = digest(last.OldImage) // the accounts and the launchers are that version's
			old := h.Images.Get(s.Name, running)
			v.Broken = &Broken{Digest: running, ID: images.Short(running), Version: old.Version()}
		}
		if v.Update = h.Images.Update(s.Name, running); v.Update != nil {
			v.Update.Failed = slices.Contains(bad, v.Update.Digest)
			if v.Broken != nil && v.Update.Failed {
				v.Broken.Failed, v.Update = v.Update.ID, nil // the same version again is no way out
			}
		}
		v.NoUpdates = h.Images.Problem()
	}
	return v
}

func (s *server) state(now time.Time) string {
	switch {
	case s.conn != nil && s.conn.hello.Protocol != wire.Protocol:
		return TooNew
	case !s.answers(now):
		return Offline
	}
	if op := s.Status.Operation; op != nil {
		switch op.Kind {
		case wire.Update:
			return Updating
		case wire.Restart:
			return Restarting
		}
		return Starting
	}
	if !s.Status.Server.Up {
		return Down
	}
	return Live
}

// release gives the OpenWatch version that a server runs.
func (h *Hub) release(s *server) string {
	if s.Status == nil {
		return ""
	}
	if r := s.Status.Server.Release; r != "" {
		return r
	}
	return h.Images.Get(s.Name, digest(s.Status.Server.Image)).Version()
}

func operationView(op *store.Operation, admin bool) *Operation {
	v := &Operation{ID: op.ID, Kind: op.Kind, Phase: op.Phase, Old: images.Short(op.OldImage), New: images.Short(op.NewImage), Began: op.Began, Ended: op.Ended,
		Steps: op.Steps, Waiting: op.Waiting, Matches: op.Matches, OK: op.OK, Lost: op.RollbackFailed}
	for _, s := range op.Steps {
		if s.Key == "hold" && op.Phase == wire.Draining {
			end := s.At.Add(drain)
			v.Deadline = &end
		}
	}
	if admin {
		v.Actor, v.Detail = op.Actor, op.Detail
	}
	return v
}

func (s *server) ticks(now time.Time) (all, skipped int64) {
	for _, g := range s.gains {
		if now.Sub(g.Minute) <= time.Hour {
			all, skipped = all+g.Ticks, skipped+g.Skipped
		}
	}
	return all, skipped
}

// refused counts since midnight, in now's time zone.
func (s *server) refused(now time.Time) (n int64) {
	midnight := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	for _, g := range s.gains {
		if !g.Minute.Before(midnight) {
			n += g.Refused
		}
	}
	return n
}

// Public is all that anyone may know of a server.
type Public struct {
	Name    string     `json:"name"`
	Live    bool       `json:"live"`
	Players *int       `json:"players"` // nil: not known now
	Matches *int       `json:"matches"`
	Version string     `json:"version"`
	Updated *time.Time `json:"updated"` // when the running version was put in; nil: it was never updated from here
}

// Public gives every server that an admin put on the public page, or the one with that name.
func (h *Hub) Public(name string) []Public {
	now := time.Now()
	list := []Public{}
	for _, s := range h.List() {
		if !s.Public || s.StatusAt.IsZero() || name != "" && s.Name != name {
			continue
		}
		p := Public{Name: s.Label, Version: h.release(&s)}
		if s.answers(now) && s.Status.Server.Up {
			p.Live, p.Players, p.Matches = true, &s.Status.Server.Players, &s.Status.Server.Matches
		}
		if !s.updated.IsZero() {
			p.Updated = &s.updated
		}
		list = append(list, p)
	}
	return list
}

// Token is a server's agent token, as the settings list it.
type Token struct {
	ID        string     `json:"id"`
	Name      string     `json:"name"`
	Label     string     `json:"label"`
	Made      time.Time  `json:"made"`
	Connected bool       `json:"connected"`
	Seen      *time.Time `json:"seen"`
	Agent     string     `json:"agent"`
	Public    bool       `json:"public"`
	Temporary bool       `json:"temporary"`
}

// Tokens lists every server with its token's age, also those that never connected.
func (h *Hub) Tokens() []Token {
	list := []Token{}
	for _, s := range h.List() {
		t := Token{ID: s.ID, Temporary: s.Temporary, Name: s.Name, Label: s.Label, Made: s.TokenMade, Connected: s.conn != nil, Agent: s.agent.Agent, Public: s.Public}
		if !s.StatusAt.IsZero() {
			t.Seen = &s.StatusAt
		}
		list = append(list, t)
	}
	return list
}

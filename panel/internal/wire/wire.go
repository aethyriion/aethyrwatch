// Package wire has the messages between an agent and the panel. agent/PROTOCOL.md describes them.
package wire

import (
	"bytes"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Protocol is the version of the messages that this panel speaks.
const Protocol = 1

const (
	// MaxFromAgent is the largest message an agent may send: 8 MiB of data, and the frame around it.
	MaxFromAgent = 8<<20 + 64<<10
	// MaxUnasked is the largest one that is no answer to a request. A status has about 2 KiB.
	MaxUnasked = 64 << 10
	// MaxItems is how long a list in an answer may be.
	MaxItems = 100_000
	// MaxToAgent is the largest message an agent reads.
	MaxToAgent = 256 << 10
)

// ServerName is what a server may be called.
var ServerName = regexp.MustCompile(`^[a-z][a-z0-9-]{1,30}$`)

// Role is what a staff member may do.
type Role string

const (
	Admin     Role = "admin"
	Moderator Role = "moderator"
)

// May reports whether r has at least the role needed.
func (r Role) May(needed Role) bool {
	return r == Admin || r == Moderator && needed == Moderator
}

// Frame is every message, in both directions.
type Frame struct {
	Type string          `json:"type"`
	ID   string          `json:"id,omitempty"`
	Data json.RawMessage `json:"data"`
}

// Few is a list from an agent that cannot fill the memory: in 8 MiB there is room for millions of empty items, which take far more
// than that once they are read.
type Few[T any] []T

func (f *Few[T]) UnmarshalJSON(raw []byte) (err error) {
	*f, err = list[T](raw, MaxItems)
	return err
}

// Handful is a list that has a few dozen items at most, for lists inside the items of another one.
type Handful[T any] []T

func (f *Handful[T]) UnmarshalJSON(raw []byte) (err error) {
	*f, err = list[T](raw, 64)
	return err
}

// Table is a list that one page shows: some hundred items, never a hundred thousand.
type Table[T any] []T

func (f *Table[T]) UnmarshalJSON(raw []byte) (err error) {
	*f, err = list[T](raw, 5000)
	return err
}

// list reads a list and gives up at the first item too many.
func list[T any](raw []byte, most int) ([]T, error) {
	if string(raw) == "null" {
		return nil, nil
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	if t, err := d.Token(); err != nil || t != json.Delim('[') {
		return nil, errors.New("that is no list")
	}
	out := []T{}
	for d.More() {
		if len(out) == most {
			return nil, errors.New("the list is too long")
		}
		var v T
		if err := d.Decode(&v); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, nil
}

// Clip shortens a text to a number of characters, and takes out what Postgres does not store.
func Clip(s string, limit int) string {
	s = strings.ReplaceAll(strings.ToValidUTF8(s, "?"), "\x00", "?")
	if r := []rune(s); len(r) > limit {
		s = string(r[:limit]) + "…"
	}
	return s
}

func clip(limit int, texts ...*string) {
	for _, s := range texts {
		*s = Clip(*s, limit)
	}
}

// Trim shortens every text in a status, which goes into the database and to every open page.
func (s *Status) Trim() {
	clip(64, &s.Server.Release, &s.Server.Commit, &s.Server.Started)
	clip(300, &s.Server.Image)
	clip(1000, &s.Server.Error)
	for _, op := range []*Operation{s.Operation, s.LastOperation} {
		if op != nil {
			op.Trim()
		}
	}
}

// Trim shortens every text in an operation.
func (o *Operation) Trim() {
	clip(64, &o.ID, &o.Kind, &o.Phase, &o.Actor)
	clip(300, &o.OldImage, &o.NewImage)
	clip(2000, &o.Detail)
}

// Hello is an agent's first message.
type Hello struct {
	Protocol int    `json:"protocol"`
	Server   string `json:"server"`
	Agent    string `json:"agent"`
	// What it does for whom. An agent from before 0.2.0 has no account.rank.
	Actions []string          `json:"actions"`
	Acts    map[Role][]string `json:"acts"`
}

// Rules reports whether the agent can change the game's rules and use the tools in a match. One from before 0.4.0 cannot.
func (h *Hello) Rules() bool {
	for _, act := range []string{"match", "match.set", "card", "card.maps", "maps", "map.set", "arcade.set", "season.set"} {
		if !slices.Contains(h.Acts[Admin], act) {
			return false
		}
	}
	return true
}

// Edits reports whether the agent can read and change what a player has.
func (h *Hello) Edits() bool {
	for _, act := range []string{"account.balance", "account.sr", "account.border", "account.give", "account.take", "heroes"} {
		if !slices.Contains(h.Acts[Admin], act) {
			return false
		}
	}
	return slices.Contains(h.Actions, "account.rank")
}

// Tells reports whether the agent tells how far the players got. One from before 0.3.0 does not.
func (h *Hello) Tells() bool { return slices.Contains(h.Actions, "players.stats") }

// Actor is who asks for something.
type Actor struct {
	Name string `json:"name"`
	Role Role   `json:"role"`
}

// Request is what the panel asks an agent to do.
type Request struct {
	Action  string    `json:"action"`
	Actor   Actor     `json:"actor"`
	Expires time.Time `json:"expires"`
	Args    any       `json:"args,omitempty"`
}

// Act is the arguments of the action "act".
type Act struct {
	Act  string            `json:"act"`
	Args map[string]string `json:"args,omitempty"`
}

// Response answers a request.
type Response struct {
	OK        bool            `json:"ok"`
	Result    json.RawMessage `json:"result,omitempty"`
	Error     string          `json:"error,omitempty"`
	Sensitive bool            `json:"sensitive,omitempty"`
}

// Status is what an agent reports every 10 seconds.
type Status struct {
	Time   time.Time `json:"time"`
	Server Server    `json:"server"`
	Counters
	Host          Host       `json:"host"`
	Backup        Backup     `json:"backup"`
	Operation     *Operation `json:"operation"`
	LastOperation *Operation `json:"last_operation"`
}

// Counters only grow, until the agent starts again and they go back to 0.
type Counters struct {
	Ticks          int64 `json:"ticks_total"`
	TicksSkipped   int64 `json:"ticks_skipped_total"`
	MatchesRefused int64 `json:"matches_refused_total"`
}

// Server is the game server.
type Server struct {
	Up        bool   `json:"up"`
	Error     string `json:"error,omitempty"`
	Image     string `json:"image"`
	Release   string `json:"release"`
	Commit    string `json:"commit"`
	Protocol  int    `json:"protocol"`
	Started   string `json:"started"`
	Players   int    `json:"players"`
	Matches   int    `json:"matches"`
	InMatches *int   `json:"in_matches,omitempty"` // players in matches; nil: an older agent, or the server does not answer
	Searching int    `json:"searching"`
	SignedIn  int    `json:"signed_in"`
	Waiting   int    `json:"waiting"`
	Limit     int    `json:"login_limit"` // 0 means no limit
}

// Host is the machine.
type Host struct {
	CPUs            int     `json:"cpus"`
	CPUPercent      float64 `json:"cpu_percent"`
	StealPercent    float64 `json:"steal_percent"`
	Load1           float64 `json:"load1"`
	MemoryTotal     int64   `json:"memory_total_bytes"`
	MemoryAvailable int64   `json:"memory_available_bytes"`
	ServerMemory    int64   `json:"server_memory_bytes"`
	DiskTotal       int64   `json:"disk_total_bytes"`
	DiskFree        int64   `json:"disk_free_bytes"`
}

// Backup tells when the newest backups were made. Nil means that there is none.
type Backup struct {
	Made      *time.Time `json:"made"`
	Stored    *time.Time `json:"stored"`
	StoredAge *int64     `json:"stored_age_seconds"`
	Size      *int64     `json:"size_bytes,omitempty"` // of the one made; nil: an older agent
}

// The kinds and phases of an operation.
const (
	Update     = "update"
	Restart    = "restart"
	FirstStart = "first_start"

	Preparing   = "preparing"
	Draining    = "draining"
	Stopping    = "stopping"
	Swapping    = "swapping"
	RollingBack = "rolling_back"
	Restoring   = "restoring"
	Finished    = "finished"
)

// Operation is a restart or an update.
type Operation struct {
	ID         string    `json:"id"`
	Kind       string    `json:"kind"`
	Actor      string    `json:"actor"`
	Phase      string    `json:"phase"`
	OldImage   string    `json:"old_image"`
	NewImage   string    `json:"new_image"`
	Began      time.Time `json:"began"`
	Ended      time.Time `json:"ended,omitzero"`
	LimitSaved bool      `json:"limit_saved"`
	Limit      int       `json:"limit"`
	OK         bool      `json:"ok"`
	Detail     string    `json:"detail"`

	// RollbackFailed: no version runs that is known to work, and only an update gets the server out of it, or a person, after
	// which the agent sets Repaired.
	RollbackFailed bool `json:"rollback_failed,omitempty"`
	Repaired       bool `json:"repaired,omitempty"`
}

// Broken reports whether the server still is as a failed rollback left it. o may be nil.
func (o *Operation) Broken() bool { return o != nil && o.RollbackFailed && !o.Repaired }

// BackupFile is a backup, in the answer to "backup" and in "upload_request".
type BackupFile struct {
	Name    string    `json:"name"`
	Size    int64     `json:"size"`
	SHA256  string    `json:"sha256"`
	Created time.Time `json:"created"`
}

// Ticket is where an agent may put one backup.
type Ticket struct {
	URL     string            `json:"url,omitempty"`
	Headers map[string]string `json:"headers,omitempty"`
	Error   string            `json:"error,omitempty"`
	Stored  string            `json:"stored,omitempty"` // with an error: the SHA-256 of the file that has the name already
}

// Package wire has the messages between an agent and the panel. agent/PROTOCOL.md describes them.
package wire

import (
	"encoding/json"
	"regexp"
	"time"
)

// Protocol is the version of the messages that this panel speaks.
const Protocol = 1

const (
	// MaxFromAgent is the largest message an agent may send: 8 MiB of data, and the frame around it.
	MaxFromAgent = 8<<20 + 64<<10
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

// Hello is an agent's first message.
type Hello struct {
	Protocol int    `json:"protocol"`
	Server   string `json:"server"`
	Agent    string `json:"agent"`
}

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
}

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

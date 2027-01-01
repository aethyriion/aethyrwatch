package operation

import (
	"encoding/json"
	"errors"
	"os"
	"time"

	"github.com/aethyriion/aethyrwatch/agent/internal/host"
)

// Phase is how far an operation got. It is on disk before the step it names begins, so whatever kills the agent, the next
// start knows what may have been done.
type Phase string

const (
	Preparing   Phase = "preparing"    // pull and backup: nothing about the server has changed
	Draining    Phase = "draining"     // sign-ins may be blocked; the old version runs
	Stopping    Phase = "stopping"     // the server is stopping or stopped; its state is unchanged
	Swapping    Phase = "swapping"     // the rollback copy is complete; the new version may run
	RollingBack Phase = "rolling_back" // the state and the old version are being put back
	Restoring   Phase = "restoring"    // the server is as it will stay; only the sign-in limit is left
	Finished    Phase = "finished"
)

// Kind is what an operation does.
type Kind string

const (
	Update  Kind = "update"
	Restart Kind = "restart"
	// FirstStart is the agent's own, on a machine without a container. It has no journal: it is simply tried again.
	FirstStart Kind = "first_start"
)

// Record is one operation, and the journal's whole content.
type Record struct {
	ID       string    `json:"id"`
	Kind     Kind      `json:"kind"`
	Actor    string    `json:"actor"`
	Phase    Phase     `json:"phase"`
	OldImage string    `json:"old_image"`
	NewImage string    `json:"new_image"`
	Began    time.Time `json:"began"`
	Ended    time.Time `json:"ended,omitzero"`

	// RollbackFailed ends an operation whose rollback did not work. The files may be half of one version and half of the other,
	// so nothing is started from them, and the rollback copy stays until a later update got the server healthy.
	RollbackFailed bool `json:"rollback_failed,omitempty"`
	// Repaired is set later, when a person got the server healthy: nothing of that is left.
	Repaired bool `json:"repaired,omitempty"`
	// FromCopy is an update after that: it puts the copy back instead of making a new one.
	FromCopy bool `json:"from_copy,omitempty"`

	// LimitSaved is true from before the limit is changed until it is back. An operation can end before that, when the server
	// does not answer: see KeepLimit.
	LimitSaved bool `json:"limit_saved"`
	Limit      int  `json:"limit"` // the operator's limit; 0 means no limit
	// LimitForce is true when the server took the limit back but could not write it: it must be set again.
	LimitForce bool `json:"limit_force,omitempty"`

	OK     bool   `json:"ok"`
	Detail string `json:"detail"`
}

// files are the journal (an operation that is not over) and the last operation's record.
type files struct{ journal, last string }

func (f files) load(path string) (*Record, error) {
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var r Record
	if err := json.Unmarshal(raw, &r); err != nil {
		return nil, err
	}
	return &r, nil
}

func (f files) save(path string, r *Record) error {
	raw, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	return host.WriteFile(path, raw, 0o600)
}

func (f files) finish(r *Record) error {
	r.Phase, r.Ended = Finished, time.Now().UTC()
	if err := f.save(f.last, r); err != nil {
		return err
	}
	return os.Remove(f.journal)
}

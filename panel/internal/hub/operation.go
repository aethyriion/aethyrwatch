package hub

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/aethyriion/aethyrwatch/panel/internal/images"
	"github.com/aethyriion/aethyrwatch/panel/internal/store"
	"github.com/aethyriion/aethyrwatch/panel/internal/wire"
)

// step names the part of the work that an operation is in, as the update page lists them.
func step(op *wire.Operation) string {
	switch op.Phase {
	case wire.Preparing:
		if strings.HasPrefix(op.Detail, "backing up") {
			return "backup"
		}
		return "download"
	case wire.Draining:
		if _, ok := waiting(op.Detail); ok {
			return "wait"
		}
		return "hold"
	case wire.Stopping:
		return "swap"
	case wire.Swapping:
		return "check"
	case wire.RollingBack:
		return "rollback"
	case wire.Restoring:
		return "open"
	}
	return ""
}

// waiting reads the number in "waiting for 3 matches".
func waiting(detail string) (int, bool) {
	s, ok := strings.CutPrefix(detail, "waiting for ")
	if !ok {
		return 0, false
	}
	n, err := strconv.Atoi(strings.TrimSuffix(s, " matches"))
	return n, err == nil
}

// operation takes in an operation's state, from its own message or from a status, and keeps when it reached which step.
func (h *Hub) operation(ctx context.Context, server string, rec *wire.Operation) {
	if rec.ID == "" || rec.Kind == wire.FirstStart {
		return // the first start has no journal, and is no work of the staff
	}
	if time.Until(rec.Began) > time.Hour {
		return // it would hide every later one
	}
	h.mu.Lock()
	s := h.servers[server]
	op := &store.Operation{Operation: *rec, Steps: []store.Step{}}
	if s.op != nil && s.op.ID == rec.ID {
		if s.op.Phase == wire.Finished || s.op.Phase == rec.Phase && s.op.Detail == rec.Detail {
			h.mu.Unlock()
			return
		}
		op.Steps, op.Matches, op.Bad = slices.Clone(s.op.Steps), s.op.Matches, s.op.Bad
	} else if s.op != nil && rec.Began.Before(s.op.Began) || s.use.operations.Take(1, operationRate) > 0 {
		h.mu.Unlock()
		return
	} else if s.op != nil {
		op.Bad = s.op.Bad
	}
	if s.use.steps.Take(1, stepRate) > 0 {
		h.mu.Unlock()
		return // the next status tells it again
	}
	if op.Phase == wire.Finished && op.Kind == wire.Update && (op.OK || op.RollbackFailed) {
		op.Bad = failed(op.Bad, digest(op.NewImage), !op.OK)
	}
	if key := step(rec); key != "" && !slices.ContainsFunc(op.Steps, func(v store.Step) bool { return v.Key == key }) {
		op.Steps = append(op.Steps, store.Step{Key: key, At: time.Now().UTC()})
	}
	if n, ok := waiting(rec.Detail); ok {
		op.Waiting, op.Matches = n, max(op.Matches, n)
	}
	s.op = op
	use := s.use
	if op.Phase == wire.Finished && op.OK && op.Kind == wire.Update {
		s.updated = op.Ended
	}
	h.mu.Unlock()

	ended, err := h.Store.SaveOperation(ctx, server, op)
	if err != nil {
		h.Log.Error("an operation cannot be kept", "server", server, "error", err)
	}
	if ended && time.Since(op.Ended) < 24*time.Hour { // a new panel hears of old ones too
		text, result := outcome(op), store.OK
		if !op.OK {
			result = store.Failed
		}
		h.note(ctx, server, use, op.Kind, text, op.Detail, result)
	}
}

// failed adds a version to the list of those that left the server without one that runs, or takes it off.
func failed(list []string, digest string, is bool) []string {
	list = slices.DeleteFunc(slices.Clone(list), func(d string) bool { return d == digest })
	if is {
		list = append(list, digest)
	}
	return list[max(0, len(list)-10):]
}

// outcome says in one line how an operation ended.
func outcome(op *store.Operation) string {
	what := "The restart"
	if op.Kind == wire.Update {
		what = "Update to " + images.Short(op.NewImage)
	}
	switch {
	case op.OK:
		return what + " finished"
	case strings.HasSuffix(op.Detail, "cancelled"):
		return what + " was cancelled"
	case strings.HasPrefix(op.Detail, "rolled back"):
		return what + " did not hold: the old version runs again"
	case op.RollbackFailed:
		return fmt.Sprintf("%s failed, and so did going back", what)
	}
	return what + " failed"
}

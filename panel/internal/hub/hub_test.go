package hub

import (
	"slices"
	"testing"
	"time"

	"github.com/aethyriion/aethyrwatch/panel/internal/store"
	"github.com/aethyriion/aethyrwatch/panel/internal/wire"
)

func counted(ticks, skipped, refused int64) *wire.Status {
	return &wire.Status{Counters: wire.Counters{Ticks: ticks, TicksSkipped: skipped, MatchesRefused: refused}}
}

// Catches: a restart of the agent that makes the figures negative, forgets them, or counts them twice.
func TestCountersAcrossRestarts(t *testing.T) {
	at := time.Date(2026, 12, 31, 14, 0, 0, 0, time.UTC)
	var s server
	var last *wire.Status
	take := func(after time.Duration, st *wire.Status) {
		at = at.Add(after)
		s.gains = gain(s.gains, last, st, at)
		last = st
	}
	take(0, counted(5_000_000, 900, 40)) // the totals of an agent that ran for long say nothing about the last hour
	if all, _ := s.ticks(at); all != 0 {
		t.Fatal("the first totals were counted as a gain")
	}
	take(10*time.Second, counted(5_000_600, 903, 41))
	take(10*time.Second, counted(200, 1, 0)) // a new start: everything since 0 is a gain
	take(time.Minute, counted(800, 1, 2))
	if all, skipped := s.ticks(at); all != 600+200+600 || skipped != 3+1 {
		t.Errorf("ticks %d, skipped %d", all, skipped)
	}
	if n := s.refused(at); n != 1+2 {
		t.Errorf("refused %d", n)
	}
	// An hour later the ticks are out of the window, and the refused matches still belong to the day.
	if all, _ := s.ticks(at.Add(62 * time.Minute)); all != 0 {
		t.Error("old ticks are still counted")
	}
	if n := s.refused(at.Add(9 * time.Hour)); n != 3 {
		t.Error("the day's count is gone after hours:", n)
	}
	if n := s.refused(at.Add(11 * time.Hour)); n != 0 {
		t.Error("yesterday's refused matches count today:", n)
	}
	// Midnight is the staff's, not UTC's.
	zone := time.FixedZone("test", -5*3600)
	if n := s.refused(at.Add(11 * time.Hour).In(zone)); n != 3 {
		t.Error("the day ended at UTC's midnight:", n)
	}
	take(26*time.Hour, counted(900, 1, 2))
	if len(s.gains) != 1 {
		t.Error("old minutes are never dropped")
	}
}

func TestSteps(t *testing.T) {
	for _, tc := range []struct{ phase, detail, want string }{
		{wire.Preparing, "", "download"},
		{wire.Preparing, "downloading the new version and its data pack", "download"},
		{wire.Preparing, "backing up", "backup"},
		{wire.Draining, "waiting for the matches to end", "hold"},
		{wire.Draining, "waiting for 3 matches", "wait"},
		{wire.Stopping, "stopping the server", "swap"},
		{wire.Swapping, "starting the new version", "check"},
		{wire.RollingBack, "x", "rollback"},
		{wire.Restoring, "done", "open"},
		{wire.Finished, "done", ""},
		{"from a newer agent", "", ""},
	} {
		if got := step(&wire.Operation{Phase: tc.phase, Detail: tc.detail}); got != tc.want {
			t.Errorf("%s, %q: %q", tc.phase, tc.detail, got)
		}
	}
}

func TestOutcome(t *testing.T) {
	op := func(ok bool, kind, detail string) *store.Operation {
		return &store.Operation{Operation: wire.Operation{OK: ok, Kind: kind, Detail: detail, NewImage: "x@sha256:b7d03e1000"}}
	}
	lost := op(false, wire.Update, "why")
	lost.RollbackFailed = true
	for want, o := range map[string]*store.Operation{
		"Update to b7d03e1 finished":                                 op(true, wire.Update, "done"),
		"Update to b7d03e1 was cancelled":                            op(false, wire.Update, "the server was not touched: cancelled"),
		"Update to b7d03e1 did not hold: the old version runs again": op(false, wire.Update, "rolled back: why"),
		"Update to b7d03e1 failed, and so did going back":            lost,
		"The restart failed":                                         op(false, wire.Restart, "the server did not come back"),
	} {
		if got := outcome(o); got != want {
			t.Errorf("%q, want %q", got, want)
		}
	}
}

// Catches: a test server that was deleted days ago and still says "offline" to the staff.
func TestTemporaryServerGoes(t *testing.T) {
	now := time.Now()
	one := func(name string, temporary bool, silent time.Duration) *server {
		return &server{Server: store.Server{ID: name, Name: name, Label: name, Temporary: temporary, StatusAt: now.Add(-silent)}}
	}
	h := &Hub{Location: time.UTC, servers: map[string]*server{}}
	for _, s := range []*server{one("offline", false, 48*time.Hour), one("over", true, gone+time.Minute), one("restarts", true, time.Minute)} {
		h.servers[s.Name] = s
	}
	var names []string
	for _, v := range h.Views(wire.Admin) {
		names = append(names, v.Name)
	}
	if want := []string{"offline", "restarts"}; !slices.Equal(names, want) {
		t.Errorf("the staff see %v, want %v", names, want)
	}
	if len(h.Tokens()) != 3 {
		t.Error("its token cannot be replaced any more")
	}
	for _, s := range h.Samples() {
		if s.Server != "offline" {
			t.Errorf("there is a figure of %s", s.Server)
		}
	}
}

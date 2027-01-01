package status

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Lines of a real server (v1.0.8) under load.
const (
	timing1 = "12:00:01.250 [game] 627 ticks in 10 s: 0.86 ms each, p50 1.00, p99 2.50, p99.9 6.14, slowest 6.1 ms, 0 took longer than a tick, 0 skipped; began late p99 1.25, most 4.8 ms; datagrams waited p99 0.25, most 4.5 ms, took 0.26 ms per tick; at most 203 records waited for a game's frame (0 garbage collections, 0.0 ms paused); sent 0.99 Mbit/s; match C621 1.12 ms each with its datagrams, p99 2.75, slowest 6.2\n"
	timing2 = "12:00:01.350 [game] 313 ticks in 10 s: 4.11 ms each, p50 4.00, p99 7.00, p99.9 8.13, slowest 18.1 ms, 3 took longer than a tick, 1 skipped; began late p99 1.00, most 1.4 ms; datagrams waited p99 8.25, most 11.2 ms, took 3.78 ms per tick; at most 17 records waited for a game's frame (0 garbage collections, 0.0 ms paused); sent 3.01 Mbit/s; 28 calls on the match, p99 0.02, slowest 0.0 ms; match 1C72 7.88 ms each with its datagrams, p99 13.00, slowest 14.9\n"
	process = "12:00:02.000 [game] the process with 2 matches in 10 s: goroutines waited for a thread p99 0.13, most 1.3 ms; the longest stop 0.05 ms; the collector took 0.20 cores, 0.01 of them from the matches' own goroutines; live heap 911 MB, memory 3304 MB, 81 goroutines\n"
	lie     = "12:00:03.000 [chat] Alpha: [game] the process with 2 matches in 10 s: goroutines waited for a thread p99 9.99, most 9.9 ms; the longest stop 9.99 ms; the collector took 9.00 cores, 9.00 of them from the matches' own goroutines; live heap 9 MB, memory 9 MB, 9 goroutines\n"
)

func TestFigures(t *testing.T) {
	path := filepath.Join(t.TempDir(), "openwatch.log")
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	c := &LogCounter{Path: path}
	c.Read()
	now := time.Now()
	if _, ok := c.Timing(now); ok {
		t.Error("timing without a match")
	}
	if _, ok := c.Process(now); ok {
		t.Error("process figures without a match")
	}
	if err := os.WriteFile(path, []byte(timing1+timing2+process+lie), 0o600); err != nil {
		t.Fatal(err)
	}
	c.Read()
	now = time.Now()
	got, ok := c.Timing(now)
	want := Timing{Mean: (0.86*627 + 4.11*313) / 940, P50: 4, P99: 7, P999: 8.13, Slowest: 18.1, LateP99: 1.25, LateMost: 4.8, WaitP99: 8.25, WaitMost: 11.2, ticks: 940}
	if !ok || got != want {
		t.Errorf("got %+v, want %+v", got, want)
	}
	if c.Slow() != 3 || int(c.Sent()) != 5_000_000 {
		t.Error(c.Slow(), c.Sent())
	}
	if p, ok := c.Process(now); !ok || p != (Process{0.13, 1.3, 0.05, 0.2, 0.01, 911}) {
		t.Errorf("%+v %v", p, ok)
	}
	// The same line must not count twice, and old figures must go.
	if _, ok := c.Timing(now); ok {
		t.Error("one line was used twice")
	}
	if _, ok := c.Process(now.Add(time.Minute)); ok {
		t.Error("the figures of a match that is over are still there")
	}
}

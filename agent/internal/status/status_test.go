package status

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// The lines have the form of server/internal/game/server/ticktiming.go and host.go.
const (
	ticks  = "12:00:01.250 [game] 990 ticks in 16 s: 3.79 ms each, p50 3.50, p99 9.00, p99.9 12.00, slowest 17.1 ms, 4 took longer than a tick, 10 skipped; began late p99 0.25, most 1.0 ms; datagrams waited p99 0.50, most 1.2 ms, took 0.10 ms per tick\n"
	refuse = "12:00:02.000 ! [game] A match of Assault for 12 players is refused: the host is busy\n"
	fake   = "12:00:03.000 [chat] Alpha: [game] 990 ticks in 16 s: x, 4 took longer than a tick, 999 skipped;\n"
)

func TestLogCounter(t *testing.T) {
	path := filepath.Join(t.TempDir(), "openwatch.log")
	add := func(s string) {
		f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		_, _ = f.WriteString(s)
	}
	c := &LogCounter{Path: path}
	c.Read() // no log yet
	add(ticks)
	if got := c.Read(); got != (Counters{}) {
		t.Errorf("counted what was there before: %+v", got)
	}
	add(ticks + refuse + fake + ticks[:40])
	c.Read()
	add(ticks[40:])
	if got, want := c.Read(), (Counters{2000, 20, 1}); got != want {
		t.Errorf("got %+v, want %+v", got, want)
	}
	add(refuse)
	if err := os.Rename(path, path+".1"); err != nil {
		t.Fatal(err)
	}
	add(refuse)
	if got, want := c.Read(), (Counters{2000, 20, 3}); got != want {
		t.Errorf("after a rotation: got %+v, want %+v", got, want)
	}
}

func TestParseStat(t *testing.T) {
	idle, steal, total, cpus := parseStat("cpu  10 1 5 100 4 0 1 2 9 0\ncpu0 5 0 2 50 2 0 0 1 4 0\ncpu1 5 1 3 50 2 0 1 1 5 0\nintr 1 2 3 4 5 6 7 8 9 10\n")
	if idle != 104 || steal != 2 || total != 123 || cpus != 2 {
		t.Error(idle, steal, total, cpus)
	}
}

// The log is the game server's, and its container may be in other hands.
func TestHostileLog(t *testing.T) {
	path := filepath.Join(t.TempDir(), "openwatch.log")
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	c := &LogCounter{Path: path}
	c.Read()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	if err := f.Truncate(1 << 30); err != nil { // sparse, and without one line end
		t.Fatal(err)
	}
	c.Read()
	runtime.ReadMemStats(&after)
	if used := after.TotalAlloc - before.TotalAlloc; used > 4<<20 {
		t.Errorf("%d MB were put in memory", used>>20)
	}
	_, _ = f.WriteString("the rest of it " + ticks[:20])
	c.Read()
	_, _ = f.WriteString("\n" + ticks + strings.Repeat("x", 3*maxLine))
	c.Read()
	_, _ = f.WriteString(ticks + refuse)
	if got, want := c.Read(), (Counters{1000, 10, 1}); got != want {
		t.Errorf("after a long line: got %+v, want %+v", got, want)
	}
}

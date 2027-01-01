package gostats

import (
	"context"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/aethyriion/aethyrwatch/agent/internal/status"
)

// testdata/heap.txt is what a real Go 1.27 process answered.
func TestParseHeap(t *testing.T) {
	f, err := os.Open("testdata/heap.txt")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	m, pauses, err := parseHeap(f)
	if err != nil || m.Sys != 18700552 || m.NumGC != 4 || m.HeapObjects != 623 || m.StackInuse != 524288 || m.NextGC != 4194304 || math.Abs(m.LastGC-1798780079.94) > 0.01 || len(pauses) != 256 {
		t.Errorf("%+v %d %v", m, len(pauses), err)
	}
	for _, bad := range []string{"", "# Sys = 5\n", "# runtime.MemStats\n# Sys = 5\n", "# runtime.MemStats\n# Sys = x\n", "# runtime.MemStats\n# PauseNs = [1 x]\n", strings.Repeat("x", maxLine+1),
		strings.Replace(heap(1, 1), "NumGC = 1", "NumGC = 0.5", 1), strings.Replace(heap(1, 1), "NumGC = 1", "NumGC = 1e18", 1),
		strings.Replace(heap(1, 1), "NumGC = 1", "NumGC = -1", 1), strings.Replace(heap(1, 1), "NumGC = 1", "NumGC = NaN", 1), strings.Replace(heap(1, 1), "# NumGC = 1\n", "", 1)} {
		if _, _, err := parseHeap(strings.NewReader(bad)); err == nil {
			t.Errorf("%.40q was read", bad)
		}
	}
}

func heap(cycles int, pause int) string {
	p := make([]string, 256)
	for i := range p {
		p[i] = "0"
		if i < cycles {
			p[i] = fmt.Sprint(pause)
		}
	}
	return fmt.Sprintf("heap profile: 0: 0\n# runtime.MemStats\n# TotalAlloc = 1\n# Sys = 2\n# Mallocs = 3\n# Frees = 4\n# HeapAlloc = 5\n# HeapSys = 6\n# HeapIdle = 7\n# HeapInuse = 8\n# HeapReleased = 9\n# HeapObjects = 10\n# Stack = 11 / 12\n# NextGC = 13\n# LastGC = 14\n# PauseNs = [%s]\n# NumGC = %d\n# GCCPUFraction = 0.5\n", strings.Join(p, " "), cycles)
}

func TestExporter(t *testing.T) {
	answer, status200 := heap(2, 1_000_000), http.StatusOK
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(status200)
		if strings.HasSuffix(r.URL.Path, "/goroutine") {
			fmt.Fprint(w, "goroutine profile: total 81\n1 @ 0x1\n")
			return
		}
		fmt.Fprint(w, answer)
	}))
	defer srv.Close()
	dir := t.TempDir()
	e := &Exporter{URL: srv.URL + "/debug/pprof", File: filepath.Join(dir, "a.prom"), Log: &status.LogCounter{Path: filepath.Join(dir, "no.log")}, HTTP: srv.Client()}
	has := func(text string, want ...string) {
		t.Helper()
		for _, w := range want {
			if !strings.Contains(text, w+"\n") {
				t.Errorf("%q is missing in:\n%s", w, text)
			}
		}
	}
	text := e.Collect(context.Background(), time.Now())
	has(text, `go_goroutines{process="openwatch"} 81`, `go_memstats_heap_inuse_bytes{process="openwatch"} 8`, `go_gc_cycles_total{process="openwatch"} 2`,
		`go_gc_pause_seconds_total{process="openwatch"} 0.002`, "aethyrwatch_profiler_up 1", "# TYPE go_gc_cycles_total counter")
	if strings.Count(text, "# TYPE go_goroutines ") != 1 || !strings.Contains(text, `go_goroutines{process="agent"}`) || strings.Contains(text, "aethyrwatch_tick_seconds") {
		t.Error(text)
	}
	answer = heap(5, 1_000_000)
	has(e.Collect(context.Background(), time.Now()), `go_gc_pause_seconds_total{process="openwatch"} 0.005`)
	answer = heap(1, 4_000_000) // started again
	has(e.Collect(context.Background(), time.Now()), `go_gc_pause_seconds_total{process="openwatch"} 0.004`)
	for _, broken := range []func(){func() { answer = "nonsense" }, func() { answer, status200 = heap(1, 1), 500 }, srv.Close} {
		broken()
		text := e.Collect(context.Background(), time.Now())
		has(text, "aethyrwatch_profiler_up 0")
		if strings.Contains(text, `process="openwatch"`) {
			t.Error("figures without a profiler:", text)
		}
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { e.Run(ctx, slog.New(slog.DiscardHandler)); close(done) }()
	for range 100 {
		if _, err := os.Stat(e.File); err == nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if info, err := os.Stat(e.File); err != nil || info.Mode().Perm() != 0o644 {
		t.Error(info, err)
	}
	cancel()
	<-done
	if left, _ := os.ReadDir(dir); len(left) != 0 {
		t.Error("files stay:", left)
	}
}

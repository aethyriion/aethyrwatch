// Package gostats writes what the game server's Go runtime and its matches do as a file of metrics, which the collector on the
// same machine (Alloy) reads: see agent/PROTOCOL.md, "Figures for the metrics store".
package gostats

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/aethyriion/aethyrwatch/agent/internal/status"
)

const (
	// Every is the time between two files.
	Every = 15 * time.Second
	// maxAnswer bounds one answer of the profiler. A server with 16 matches gives well under 10 MB.
	maxAnswer = 64 << 20
	maxLine   = 1 << 20
)

// Mem is Go's memory statistics, as both the profiler and runtime.MemStats give them.
type Mem struct {
	TotalAlloc, Sys, Mallocs, Frees                                         float64
	HeapAlloc, HeapSys, HeapIdle, HeapInuse, HeapReleased, HeapObjects      float64
	StackInuse, NextGC, LastGC, NumGC, GCCPUFraction, LastPause, PauseTotal float64
}

// Exporter makes the file.
type Exporter struct {
	URL  string // the profiler's address, such as http://127.0.0.1:6060/debug/pprof
	File string
	Log  *status.LogCounter // one of its own: reading moves it on
	HTTP *http.Client

	cycles, pauses float64 // the collections seen, and the sum of their pauses in seconds
}

// Run writes the file until ctx ends, and then takes it away: old figures must not look like new ones.
func (e *Exporter) Run(ctx context.Context, log *slog.Logger) {
	failed := false
	tick := time.NewTicker(Every)
	defer tick.Stop()
	defer os.Remove(e.File)
	for {
		err := e.write(ctx)
		if err != nil && !failed && ctx.Err() == nil {
			log.Warn("the figures for the metrics store are not written", "error", err)
		}
		failed = err != nil
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func (e *Exporter) write(ctx context.Context) error {
	text := e.Collect(ctx, time.Now())
	tmp, err := os.CreateTemp(filepath.Dir(e.File), ".new-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.WriteString(text)
	err = errors.Join(err, tmp.Chmod(0o644), tmp.Close()) // the collector is another user
	if err != nil {
		return err
	}
	return os.Rename(tmp.Name(), e.File)
}

// Collect gives the metrics' text. What cannot be read is left out.
func (e *Exporter) Collect(ctx context.Context, now time.Time) string {
	w := &writer{}
	ctx, cancel := context.WithTimeout(ctx, Every*2/3)
	defer cancel()
	up := 0.0
	if mem, err := e.memory(ctx); err == nil {
		up = 1
		w.mem("openwatch", mem)
		if n, err := e.goroutines(ctx); err == nil {
			w.add("go_goroutines", "gauge", `process="openwatch"`, n)
		}
	}
	w.add("aethyrwatch_profiler_up", "gauge", "", up)
	w.mem("agent", own())
	w.add("go_goroutines", "gauge", `process="agent"`, float64(runtime.NumGoroutine()))

	e.Log.Read()
	if t, ok := e.Log.Timing(now); ok {
		for _, q := range []struct {
			name string
			v    float64
		}{{"0.5", t.P50}, {"0.99", t.P99}, {"0.999", t.P999}, {"1", t.Slowest}} {
			w.add("aethyrwatch_tick_seconds", "gauge", `quantile="`+q.name+`"`, q.v/1000)
		}
		w.add("aethyrwatch_tick_mean_seconds", "gauge", "", t.Mean/1000)
		w.add("aethyrwatch_tick_late_seconds", "gauge", `quantile="0.99"`, t.LateP99/1000)
		w.add("aethyrwatch_tick_late_seconds", "gauge", `quantile="1"`, t.LateMost/1000)
		w.add("aethyrwatch_datagram_wait_seconds", "gauge", `quantile="0.99"`, t.WaitP99/1000)
		w.add("aethyrwatch_datagram_wait_seconds", "gauge", `quantile="1"`, t.WaitMost/1000)
	}
	if p, ok := e.Log.Process(now); ok {
		w.add("aethyrwatch_thread_wait_seconds", "gauge", `quantile="0.99"`, p.WaitP99/1000)
		w.add("aethyrwatch_thread_wait_seconds", "gauge", `quantile="1"`, p.WaitMost/1000)
		w.add("aethyrwatch_gc_longest_pause_seconds", "gauge", "", p.Pause/1000)
		w.add("aethyrwatch_gc_cores", "gauge", `part="all"`, p.GCCores)
		w.add("aethyrwatch_gc_cores", "gauge", `part="assist"`, p.AssistCores)
		w.add("aethyrwatch_live_heap_bytes", "gauge", "", p.LiveHeapMB*(1<<20))
	}
	w.add("aethyrwatch_sent_bytes_total", "counter", "", e.Log.Sent())
	w.add("aethyrwatch_slow_ticks_total", "counter", "", float64(e.Log.Slow()))
	return w.String()
}

func (e *Exporter) get(ctx context.Context, what string) (io.ReadCloser, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, e.URL+"/"+what+"?debug=1", nil)
	if err != nil {
		return nil, err
	}
	res, err := e.HTTP.Do(req)
	if err != nil {
		return nil, err
	}
	if res.StatusCode != http.StatusOK {
		res.Body.Close()
		return nil, errors.New("the profiler answered " + res.Status)
	}
	return struct {
		io.Reader
		io.Closer
	}{io.LimitReader(res.Body, maxAnswer), res.Body}, nil
}

func (e *Exporter) memory(ctx context.Context) (Mem, error) {
	body, err := e.get(ctx, "heap")
	if err != nil {
		return Mem{}, err
	}
	defer body.Close()
	m, pauses, err := parseHeap(body)
	if err != nil {
		return m, err
	}
	// The runtime tells the last 256 pauses and no sum, so the sum is made here. A lower count is a server that started again.
	if m.NumGC < e.cycles {
		e.cycles, e.pauses = 0, 0
	}
	for n := max(e.cycles, m.NumGC-float64(len(pauses))); n < m.NumGC; n++ {
		e.pauses += pauses[int(n)%len(pauses)] / 1e9
	}
	e.cycles, m.PauseTotal = m.NumGC, e.pauses
	if len(pauses) > 0 && m.NumGC > 0 {
		m.LastPause = pauses[(int(m.NumGC)-1)%len(pauses)] / 1e9
	}
	return m, nil
}

// parseHeap reads the statistics at the end of /debug/pprof/heap?debug=1 (runtime/pprof, writeHeapInternal).
func parseHeap(r io.Reader) (m Mem, pauses []float64, err error) {
	fields := map[string]*float64{"TotalAlloc": &m.TotalAlloc, "Sys": &m.Sys, "Mallocs": &m.Mallocs, "Frees": &m.Frees, "HeapAlloc": &m.HeapAlloc,
		"HeapSys": &m.HeapSys, "HeapIdle": &m.HeapIdle, "HeapInuse": &m.HeapInuse, "HeapReleased": &m.HeapReleased, "HeapObjects": &m.HeapObjects,
		"Stack": &m.StackInuse, "NextGC": &m.NextGC, "LastGC": &m.LastGC, "GCCPUFraction": &m.GCCPUFraction}
	lines := bufio.NewScanner(r)
	lines.Buffer(nil, maxLine)
	stats, cycles, found := false, false, 0
	for lines.Scan() {
		line := lines.Text()
		if stats = stats || line == "# runtime.MemStats"; !stats {
			continue
		}
		name, value, ok := strings.Cut(strings.TrimPrefix(line, "# "), " = ")
		if !ok {
			continue
		}
		if name == "PauseNs" {
			for f := range strings.FieldsSeq(strings.Trim(value, "[]")) {
				n, err := strconv.ParseFloat(f, 64)
				if err != nil {
					return m, nil, errors.New("the profiler's pauses cannot be read")
				}
				pauses = append(pauses, n)
			}
			continue
		}
		if name == "NumGC" {
			// It counts the pauses above, so a fraction or a number that is too large must not get through.
			n, err := strconv.ParseUint(value, 10, 32)
			if err != nil {
				return m, nil, errors.New("the profiler's NumGC cannot be read")
			}
			m.NumGC = float64(n)
			cycles = true
			continue
		}
		if to := fields[name]; to != nil {
			value, _, _ = strings.Cut(value, " / ") // in use / from the system
			if *to, err = strconv.ParseFloat(value, 64); err != nil {
				return m, nil, fmt.Errorf("the profiler's %s cannot be read", name)
			}
			found++
		}
	}
	if err := lines.Err(); err != nil {
		return m, nil, err
	}
	if found != len(fields) || !cycles {
		return m, nil, errors.New("the profiler's answer has no memory statistics, or not all")
	}
	m.LastGC /= 1e9
	return m, pauses, nil
}

func (e *Exporter) goroutines(ctx context.Context) (float64, error) {
	body, err := e.get(ctx, "goroutine")
	if err != nil {
		return 0, err
	}
	defer body.Close()
	line, err := bufio.NewReader(io.LimitReader(body, 200)).ReadString('\n')
	text, ok := strings.CutPrefix(strings.TrimSpace(line), "goroutine profile: total ")
	if err != nil || !ok {
		return 0, errors.New("the profiler's goroutines cannot be read")
	}
	return strconv.ParseFloat(text, 64)
}

func own() Mem {
	var s runtime.MemStats
	runtime.ReadMemStats(&s)
	m := Mem{TotalAlloc: float64(s.TotalAlloc), Sys: float64(s.Sys), Mallocs: float64(s.Mallocs), Frees: float64(s.Frees), HeapAlloc: float64(s.HeapAlloc),
		HeapSys: float64(s.HeapSys), HeapIdle: float64(s.HeapIdle), HeapInuse: float64(s.HeapInuse), HeapReleased: float64(s.HeapReleased),
		HeapObjects: float64(s.HeapObjects), StackInuse: float64(s.StackInuse), NextGC: float64(s.NextGC), LastGC: float64(s.LastGC) / 1e9,
		NumGC: float64(s.NumGC), GCCPUFraction: s.GCCPUFraction, PauseTotal: float64(s.PauseTotalNs) / 1e9}
	if s.NumGC > 0 {
		m.LastPause = float64(s.PauseNs[(s.NumGC+255)%256]) / 1e9
	}
	return m
}

// writer groups the samples by name, as the text format wants it.
type writer struct {
	names []string
	text  map[string]*strings.Builder
}

func (w *writer) add(name, kind, labels string, v float64) {
	if w.text == nil {
		w.text = map[string]*strings.Builder{}
	}
	b := w.text[name]
	if b == nil {
		b = &strings.Builder{}
		fmt.Fprintf(b, "# TYPE %s %s\n", name, kind)
		w.text[name], w.names = b, append(w.names, name)
	}
	if labels != "" {
		labels = "{" + labels + "}"
	}
	fmt.Fprintf(b, "%s%s %s\n", name, labels, strconv.FormatFloat(v, 'g', -1, 64))
}

// mem uses the names that Go's own Prometheus client has, so that dashboards made for it work.
func (w *writer) mem(process string, m Mem) {
	label := `process="` + process + `"`
	for _, v := range []struct {
		name, kind string
		v          float64
	}{
		{"go_memstats_alloc_bytes_total", "counter", m.TotalAlloc},
		{"go_memstats_sys_bytes", "gauge", m.Sys},
		{"go_memstats_mallocs_total", "counter", m.Mallocs},
		{"go_memstats_frees_total", "counter", m.Frees},
		{"go_memstats_heap_alloc_bytes", "gauge", m.HeapAlloc},
		{"go_memstats_heap_sys_bytes", "gauge", m.HeapSys},
		{"go_memstats_heap_idle_bytes", "gauge", m.HeapIdle},
		{"go_memstats_heap_inuse_bytes", "gauge", m.HeapInuse},
		{"go_memstats_heap_released_bytes", "gauge", m.HeapReleased},
		{"go_memstats_heap_objects", "gauge", m.HeapObjects},
		{"go_memstats_stack_inuse_bytes", "gauge", m.StackInuse},
		{"go_memstats_next_gc_bytes", "gauge", m.NextGC},
		{"go_memstats_last_gc_time_seconds", "gauge", m.LastGC},
		{"go_gc_cycles_total", "counter", m.NumGC},
		{"go_gc_pause_seconds_total", "counter", m.PauseTotal},
		{"go_gc_last_pause_seconds", "gauge", m.LastPause},
		{"go_gc_cpu_fraction", "gauge", m.GCCPUFraction},
	} {
		w.add(v.name, v.kind, label, v.v)
	}
}

func (w *writer) String() string {
	slices.Sort(w.names)
	var b strings.Builder
	for _, name := range w.names {
		b.WriteString(w.text[name].String())
	}
	return b.String()
}

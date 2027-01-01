package web

import (
	"context"
	"fmt"
	"net/http"
	"runtime"
	"strings"
	"time"

	"github.com/aethyriion/aethyrwatch/panel/internal/hub"
	"github.com/aethyriion/aethyrwatch/panel/internal/store"
)

// Internal serves the metrics and the health checks, on a port that the proxy does not route.
func Internal(h *hub.Hub, s *store.Store) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("ok\n")) })
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
		defer cancel()
		if s.Ping(ctx) != nil {
			http.Error(w, "the database does not answer", http.StatusServiceUnavailable)
			return
		}
		_, _ = w.Write([]byte("ok\n"))
	})
	mux.HandleFunc("GET /metrics", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
		_, _ = w.Write([]byte(metrics(h.Samples())))
	})
	return mux
}

var escape = strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`)

// metrics writes the text format. agent/PROTOCOL.md has the names.
func metrics(samples []hub.Sample) string {
	var b strings.Builder
	last := ""
	for _, s := range samples {
		if s.Name != last {
			kind := "gauge"
			if strings.HasSuffix(s.Name, "_total") {
				kind = "counter"
			}
			fmt.Fprintf(&b, "# TYPE aethyrwatch_%s %s\n", s.Name, kind)
			last = s.Name
		}
		fmt.Fprintf(&b, "aethyrwatch_%s{server=\"%s\"", s.Name, escape.Replace(s.Server))
		for _, l := range s.Labels {
			fmt.Fprintf(&b, ",%s=\"%s\"", l[0], escape.Replace(l[1]))
		}
		fmt.Fprintf(&b, "} %g\n", s.Value)
	}
	b.WriteString(runtimeStats())
	return b.String()
}

// runtimeStats tells how the panel itself does, with the names that Go's own Prometheus client has.
func runtimeStats() string {
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	var b strings.Builder
	for _, v := range []struct {
		name, kind string
		v          float64
	}{
		{"go_goroutines", "gauge", float64(runtime.NumGoroutine())},
		{"go_memstats_alloc_bytes_total", "counter", float64(m.TotalAlloc)},
		{"go_memstats_heap_inuse_bytes", "gauge", float64(m.HeapInuse)},
		{"go_memstats_heap_objects", "gauge", float64(m.HeapObjects)},
		{"go_memstats_sys_bytes", "gauge", float64(m.Sys)},
		{"go_gc_cycles_total", "counter", float64(m.NumGC)},
		{"go_gc_pause_seconds_total", "counter", float64(m.PauseTotalNs) / 1e9},
		{"go_gc_cpu_fraction", "gauge", m.GCCPUFraction},
	} {
		fmt.Fprintf(&b, "# TYPE %s %s\n%s{process=\"panel\"} %g\n", v.name, v.kind, v.name, v.v)
	}
	return b.String()
}

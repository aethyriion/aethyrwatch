package web

import (
	"context"
	"fmt"
	"net/http"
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
	return b.String()
}

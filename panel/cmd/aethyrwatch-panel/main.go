// Command aethyrwatch-panel is the web app with which staff run the game servers.
package main

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"
	_ "time/tzdata" // the container has no time zones

	"github.com/aethyriion/aethyrwatch/panel/internal/auth"
	"github.com/aethyriion/aethyrwatch/panel/internal/config"
	"github.com/aethyriion/aethyrwatch/panel/internal/hub"
	"github.com/aethyriion/aethyrwatch/panel/internal/images"
	"github.com/aethyriion/aethyrwatch/panel/internal/limit"
	"github.com/aethyriion/aethyrwatch/panel/internal/store"
	"github.com/aethyriion/aethyrwatch/panel/internal/web"
	app "github.com/aethyriion/aethyrwatch/panel/web"
)

// outside is what the panel talks to. setup makes it: main_prod.go the real one, main_dev.go (build tag dev) the pretended one.
type outside struct {
	config  *config.Config
	source  images.Source
	imports *images.Upstream // may be nil
	tickets hub.Tickets
	begin   func(ctx context.Context, h *hub.Hub) error // runs when the panel listens; may be nil
}

func main() {
	log := slog.New(slog.NewJSONHandler(os.Stderr, nil))
	if err := run(log); err != nil {
		log.Error("the panel ends", "error", err)
		os.Exit(1)
	}
}

func run(log *slog.Logger) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	out, err := setup(ctx, log)
	if err != nil {
		return err
	}
	c := out.config
	first, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	db, err := store.Open(first, string(c.DatabaseURL), []byte(c.AuditKey))
	if err != nil {
		return err
	}
	defer db.Close()
	seq, head := db.Audit.Head()
	log.Info("the audit log", "entries", seq, "head", head)

	h, err := hub.New(first, db, out.tickets, log, c.Location)
	if err != nil {
		return err
	}
	h.Images = images.NewWatcher(out.source, db, log, h.Tell)
	h.Upstream = out.imports
	s := &web.Server{Config: c, Store: db, Hub: h, Images: h.Images, Files: app.Files(), Log: log,
		Auth: &auth.Auth{Config: c, Store: db, Log: log, Tries: &limit.Limiter{PerMinute: 30}}}
	handler, err := s.Handler()
	if err != nil {
		return err
	}
	site := &http.Server{Handler: handler, ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 30 * time.Second, WriteTimeout: 2 * time.Minute, IdleTimeout: 2 * time.Minute, MaxHeaderBytes: 32 << 10}
	internal := &http.Server{Handler: web.Internal(h, db), ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: 30 * time.Second}

	failed := make(chan error, 2)
	for addr, srv := range map[string]*http.Server{c.Listen: site, c.MetricsListen: internal} {
		l, err := net.Listen("tcp", addr)
		if err != nil {
			return err
		}
		go func() { failed <- srv.Serve(l) }()
	}
	go h.Images.Run(ctx)
	go h.Upstream.Run(ctx, log)
	kept := make(chan struct{})
	go func() { defer close(kept); h.Run(ctx) }()
	log.Info("the panel runs", "url", c.PanelURL)
	if out.begin != nil {
		if err := out.begin(ctx, h); err != nil {
			return err
		}
	}
	select {
	case <-ctx.Done():
	case err = <-failed:
		stop()
	}
	last, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = site.Shutdown(last)
	_ = internal.Shutdown(last)
	<-kept // the last statuses are written
	if errors.Is(err, http.ErrServerClosed) {
		err = nil
	}
	return err
}

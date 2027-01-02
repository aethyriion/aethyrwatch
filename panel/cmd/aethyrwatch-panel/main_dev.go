//go:build dev

// The development mode: a sign-in without a password, and game servers that only pretend. It is a build of its own, so no
// setting can turn it on in production, and it listens on this machine alone.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/aethyriion/aethyrwatch/panel/internal/auth"
	"github.com/aethyriion/aethyrwatch/panel/internal/config"
	"github.com/aethyriion/aethyrwatch/panel/internal/fake"
	"github.com/aethyriion/aethyrwatch/panel/internal/hub"
	"github.com/aethyriion/aethyrwatch/panel/internal/images"
	"github.com/aethyriion/aethyrwatch/panel/internal/store"
	"github.com/aethyriion/aethyrwatch/panel/internal/wire"
)

// The ports are 8080, 8081 and 9090. DEV_SHIFT adds to them, so that several can run at once.
var (
	shift, _    = strconv.Atoi(os.Getenv("DEV_SHIFT"))
	panelAddr   = fmt.Sprintf("127.0.0.1:%d", 8080+shift)
	idpAddr     = fmt.Sprintf("127.0.0.1:%d", 8081+shift)
	metricsAddr = fmt.Sprintf("127.0.0.1:%d", 9090+shift)
)

type tickets struct{}

func (tickets) Ticket(_ context.Context, _ string, f wire.BackupFile) (wire.Ticket, error) {
	return wire.Ticket{URL: "https://backups.example/" + f.Name}, nil
}

func setup(_ context.Context, log *slog.Logger) (*outside, error) {
	log.Warn("DEVELOPMENT MODE: anyone on this machine can sign in, and the game servers are not real")
	db := os.Getenv("DATABASE_URL")
	if !strings.Contains(db, "@127.0.0.1:") {
		return nil, errors.New("the development mode needs a DATABASE_URL on 127.0.0.1; panel/dev.sh makes one")
	}
	idp := fake.NewIDP("http://" + idpAddr)
	registry := &fake.Registry{}
	registry.Publish("b7d03e1")
	stage := &stage{registry: registry}
	mux := http.NewServeMux()
	mux.Handle("/", idp)
	mux.HandleFunc("POST /scene/{name}", stage.play)
	go func() { log.Error("the pretended sign-in service ends", "error", http.ListenAndServe(idpAddr, mux)) }()
	return &outside{source: registry, tickets: tickets{}, begin: stage.begin, config: &config.Config{Listen: panelAddr, MetricsListen: metricsAddr,
		PanelURL: "http://" + panelAddr, SiteOrigin: "http://127.0.0.1:4321", MetricsURL: "http://127.0.0.1:3000", DatabaseURL: config.Secret(db), AuditKey: "only for the development mode, never else",
		Issuer: idp.Issuer, ClientID: idp.ClientID, ClientSecret: config.Secret(idp.ClientSecret), Location: time.Local}}, nil
}

// stage has the pretended servers. POST /scene/{name} on the sign-in service's port changes what they show, for the screenshots.
type stage struct {
	registry *fake.Registry

	mu     sync.Mutex
	ctx    context.Context
	hub    *hub.Hub
	agents map[string]*fake.Agent
	stop   map[string]context.CancelFunc
}

func (s *stage) begin(ctx context.Context, h *hub.Hub) error {
	if s.hub == nil {
		s.ctx, s.hub, s.agents, s.stop = ctx, h, map[string]*fake.Agent{}, map[string]context.CancelFunc{}
	}
	return s.connect("chicago", "Chicago", func(url, token string) *fake.Agent {
		return fake.NewAgent(url, token, "chicago", 37, 2, 60, 10, 10, 6, 5)
	})
}

func (s *stage) connect(name, label string, build func(url, token string) *fake.Agent) error {
	public := true
	defer func() { _ = s.hub.Describe(s.ctx, name, store.Describe{Public: &public}) }()
	token := auth.Random()
	if err := s.hub.Add(s.ctx, name, label, token, false); errors.Is(err, store.ErrExists) {
		if err := s.hub.Rotate(s.ctx, name, token); err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	if stop := s.stop[name]; stop != nil {
		stop()
	}
	ctx, stop := context.WithCancel(s.ctx)
	a := build("ws://"+panelAddr+"/api/agent/v1/connect", token)
	s.agents[name], s.stop[name] = a, stop
	go a.Run(ctx)
	return nil
}

func (s *stage) play(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	chicago := s.agents["chicago"]
	var err error
	switch scene := r.PathValue("name"); scene {
	case "fresh":
		s.registry.Publish("b7d03e1")
		err = s.begin(s.ctx, s.hub)
	case "launcher":
		s.registry.Publish("c52e8f0")
	case "private":
		s.registry.Refuse(images.Problem("The registry refuses to show the image aethyriion/aethyrwatch-server to everybody, and the panel has no credential for it. Set REGISTRY_USERNAME and REGISTRY_TOKEN, or make the image public."))
		_ = s.hub.Images.Look(s.ctx)
	case "blocked":
		s.registry.Publish("e90d17b")
	case "busy":
		err = s.connect("chicago", "Chicago", func(url, token string) *fake.Agent {
			return fake.NewAgent(url, token, "chicago", 112, 6, 200, 12, 12, 12, 12, 12, 12, 6, 6, 6, 4, 2)
		})
		time.Sleep(time.Second)
		s.agents["chicago"].Change(func(st *wire.Status) {
			st.Host.CPUPercent, st.MatchesRefused, st.TicksSkipped = 78, st.MatchesRefused+2, st.TicksSkipped+1
		})
	case "stuck":
		chicago.Stuck()
	case "lost":
		chicago.Lost()
	case "unwell":
		chicago.Unwell()
	case "no-invite":
		chicago.NoInvite()
	case "old-backup":
		chicago.Change(func(st *wire.Status) { at := time.Now().Add(-38 * time.Hour); st.Backup.Stored = &at })
	case "offline":
		s.stop["chicago"]()
	case "newer":
		err = s.connect("chicago", "Chicago", func(url, token string) *fake.Agent {
			a := fake.NewAgent(url, token, "chicago", 37, 2, 60, 10, 10, 6, 5)
			a.Protocol = wire.Protocol + 1
			return a
		})
	case "three":
		err = errors.Join(
			s.connect("frankfurt", "Frankfurt", func(url, token string) *fake.Agent {
				a := fake.NewAgent(url, token, "frankfurt", 33, 2, 60, 10, 10, 8)
				a.Stuck()
				return a
			}),
			s.connect("singapore", "Singapore", func(url, token string) *fake.Agent { return fake.NewAgent(url, token, "singapore", 0, 0, 60) }))
		time.Sleep(2 * time.Second)
		s.stop["singapore"]()
		_, uerr := s.hub.Do(s.ctx, "frankfurt", "server.update", wire.Actor{Name: "mira", Role: wire.Admin}, map[string]string{"digest": fake.Digest("b7d03e1")}, 5*time.Second)
		err = errors.Join(err, uerr)
	default:
		err = fmt.Errorf("there is no scene %q", scene)
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
	}
}

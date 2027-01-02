//go:build !dev

package main

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"github.com/aethyriion/aethyrwatch/panel/internal/backups"
	"github.com/aethyriion/aethyrwatch/panel/internal/config"
	"github.com/aethyriion/aethyrwatch/panel/internal/images"
)

func setup(_ context.Context, log *slog.Logger) (*outside, error) {
	c, err := config.Load()
	if err != nil {
		return nil, err
	}
	registry, err := images.NewRegistry(c.Repository, c.RegistryUser, string(c.RegistryToken))
	if err != nil {
		return nil, err
	}
	imports, err := images.NewUpstream(c.Source)
	if err != nil {
		return nil, err
	}
	if c.Store.Endpoint == "" {
		log.Warn("there is no backup store: the servers' backups stay on their own disks")
	}
	bucket := &backups.Bucket{Store: c.Store, HTTP: &http.Client{Timeout: 15 * time.Second}, Now: time.Now}
	return &outside{config: c, source: registry, imports: imports, tickets: bucket}, nil
}

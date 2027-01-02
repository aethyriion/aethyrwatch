// Command aethyrwatch-agent runs on a game server under systemd. It connects out to the panel and does a fixed list of things
// there: see agent/PROTOCOL.md.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"syscall"
	"time"

	"github.com/aethyriion/aethyrwatch/agent/internal/backup"
	"github.com/aethyriion/aethyrwatch/agent/internal/gostats"
	"github.com/aethyriion/aethyrwatch/agent/internal/host"
	"github.com/aethyriion/aethyrwatch/agent/internal/openwatch"
	"github.com/aethyriion/aethyrwatch/agent/internal/operation"
	"github.com/aethyriion/aethyrwatch/agent/internal/panel"
	"github.com/aethyriion/aethyrwatch/agent/internal/profile"
	"github.com/aethyriion/aethyrwatch/agent/internal/redact"
	"github.com/aethyriion/aethyrwatch/agent/internal/status"
	"github.com/aethyriion/aethyrwatch/agent/internal/upkeep"
)

var version = "dev" // set by the release build

type config struct {
	Server          string   `json:"server"`           // its name in the panel, such as chicago
	PanelURL        string   `json:"panel_url"`        // wss://.../api/agent/v1/connect
	TokenFile       string   `json:"token_file"`       // the panel's token for this server
	Volume          string   `json:"volume"`           // the mounted volume: config/ and agent/ are in it
	ComposeFile     string   `json:"compose_file"`     //
	ImageRepository string   `json:"image_repository"` // the only one an update may use
	ImageKeys       []string `json:"image_keys"`       // Ed25519 public keys: an image must be signed by one of them
	RegistryLogin   string   `json:"registry_login"`   // a folder with docker's config.json for private packages; it may be missing
	BackupRecipient string   `json:"backup_recipient"` // an age public key
	BackupHost      string   `json:"backup_host"`      // uploads go only to names under it
	ServerUID       int      `json:"server_uid"`       // the user inside the container
	Packs           string   `json:"packs"`            // the folder of the data packs
	FetchPack       string   `json:"fetch_pack"`       // the program that downloads one
	Profiler        string   `json:"profiler"`         // the game server's profiler on this machine, http://127.0.0.1:6060/debug/pprof
	Metrics         string   `json:"metrics"`          // the file of figures for the metrics store; empty: none
	MatchesPerCore  string   `json:"matches_per_core"` // the server's OW174_MATCHES_PER_CORE on a new machine; empty: as it is
}

func load(path string) (config, error) {
	var c config
	f, err := os.Open(path)
	if err != nil {
		return c, err
	}
	defer f.Close()
	d := json.NewDecoder(f)
	d.DisallowUnknownFields()
	if err := d.Decode(&c); err != nil {
		return c, fmt.Errorf("%s: %w", path, err)
	}
	for name, v := range map[string]string{"panel_url": c.PanelURL, "token_file": c.TokenFile, "volume": c.Volume, "compose_file": c.ComposeFile,
		"image_repository": c.ImageRepository, "backup_host": c.BackupHost,
		"packs": c.Packs, "fetch_pack": c.FetchPack} {
		if v == "" {
			return c, fmt.Errorf("%s: %s is missing", path, name)
		}
	}
	if !regexp.MustCompile(`^[a-z][a-z0-9-]{1,30}$`).MatchString(c.Server) {
		return c, fmt.Errorf("%s: server must be a short lower-case name", path)
	}
	if _, err := backup.ParseRecipient(c.BackupRecipient); err != nil {
		return c, fmt.Errorf("%s: %w", path, err)
	}
	if _, err := host.ParseKeys(c.ImageKeys); err != nil {
		return c, fmt.Errorf("%s: image_keys: %w", path, err)
	}
	if c.Metrics != "" && !regexp.MustCompile(`^http://127\.0\.0\.1:\d+/debug/pprof$`).MatchString(c.Profiler) {
		return c, fmt.Errorf("%s: profiler must be on this machine: http://127.0.0.1:<port>/debug/pprof", path)
	}
	if c.ServerUID <= 0 {
		return c, fmt.Errorf("%s: server_uid must be the container's user, and never root", path)
	}
	return c, nil
}

func main() {
	path := flag.String("config", "/etc/aethyrwatch/agent.json", "the configuration file")
	check := flag.Bool("check", false, "check the configuration and stop")
	show := flag.Bool("version", false, "print the version and stop")
	flag.Parse()
	if *show {
		fmt.Println(version)
		return
	}
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	c, err := load(*path)
	if err == nil && *check {
		_, err = panel.ReadToken(c.TokenFile)
	}
	if err == nil && !*check {
		err = run(c, log)
	}
	if err != nil {
		log.Error("the agent ends", "error", err)
		os.Exit(1)
	}
}

func run(c config, log *slog.Logger) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	token, err := panel.ReadToken(c.TokenFile)
	if err != nil {
		return err
	}
	dir, conf := filepath.Join(c.Volume, "agent"), filepath.Join(c.Volume, "config")
	if err := host.Lock(dir); err != nil {
		return err
	}
	keys, err := host.ParseKeys(c.ImageKeys)
	if err != nil {
		return err
	}
	docker := &host.Docker{Container: "openwatch", ComposeFile: c.ComposeFile, ImageFile: filepath.Join(dir, "image.env"), Repository: c.ImageRepository,
		Packs: c.Packs, FetchPack: c.FetchPack, Keys: keys, Verified: filepath.Join(dir, "verified-images"), Login: c.RegistryLogin}
	server := &openwatch.Client{Dir: filepath.Join(conf, "local"), UID: c.ServerUID}
	store := &backup.Store{Server: c.Server, Config: conf, Dir: filepath.Join(dir, "backups"), Rollback: filepath.Join(dir, "rollback.tar"),
		Recipient: c.BackupRecipient, UploadHost: c.BackupHost, Log: log,
		HTTP: &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return errors.New("the backup store must not redirect") }}}

	agent := &panel.Agent{URL: c.PanelURL, Token: token, Server: c.Server, Version: version, Acts: server, Kept: server.Kept, Accounts: docker, Redact: &redact.Redactor{}, Log: log}
	backups := &backups{store: store, up: agent}
	ops := operation.New(dir, server, docker, backups, operation.Default, log, agent.Tell)
	collector := &status.Collector{Server: server, Docker: docker, Store: store, Operations: ops, Volume: c.Volume,
		Log: &status.LogCounter{Path: filepath.Join(conf, "logs", "openwatch.log")}}
	agent.Operations, agent.Report = ops, collector.Collect
	agent.Backup = func(ctx context.Context) (backup.File, error) {
		if ops.Broken() {
			return backup.File{}, errors.New("no backup: the last rollback failed, and the server's files may be damaged")
		}
		return backups.make(ctx)
	}
	agent.Rank = func(name string) (profile.Rank, error) { return profile.ReadRank(conf, name) }
	agent.Players = (&profile.Reader{Config: conf}).Stats
	agent.Erase = func() { erase(store, log) }
	agent.Made = func() time.Time {
		made, _ := store.Newest()
		return made.Created
	}

	// First of all: an earlier run may have left sign-ins blocked.
	recovered := ops.Recover(ctx)
	if err := recovered; err != nil {
		log.Error("operations are refused until this is repaired", "error", err)
	}
	go ops.EnsureStarted(ctx)
	go ops.KeepLimit(ctx)
	go backups.daily(ctx, ops, log)
	go eraseDeleted(ctx, store, ops, recovered == nil, log)
	if c.Metrics != "" {
		figures := &gostats.Exporter{URL: c.Profiler, File: c.Metrics, Log: &status.LogCounter{Path: filepath.Join(conf, "logs", "openwatch.log")},
			HTTP: &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
		go figures.Run(ctx, log)
	}
	go upkeep.Logs(ctx, conf, log)
	go upkeep.Settings(ctx, server, filepath.Join(dir, "applied-settings.json"), map[string]string{"OW174_MATCHES_PER_CORE": c.MatchesPerCore}, log)
	log.Info("the agent runs", "version", version, "server", c.Server)
	return agent.Run(ctx)
}

type backups struct {
	store *backup.Store
	up    backup.Uploader
}

func (b *backups) make(ctx context.Context) (backup.File, error) {
	f, err := b.store.Create()
	if err != nil {
		return f, err
	}
	return f, b.store.Upload(ctx, f, b.up)
}

// Backup, Snapshot, Restore and DropSnapshot are operation.State.
func (b *backups) Backup(ctx context.Context) error { _, err := b.make(ctx); return err }
func (b *backups) Snapshot() error                  { return b.store.Snapshot() }
func (b *backups) Restore() error                   { return b.store.Restore() }
func (b *backups) DropSnapshot() error              { return b.store.DropSnapshot() }

// daily makes a backup each day, and goes on trying to store one that the panel could not take.
func (b *backups) daily(ctx context.Context, ops *operation.Manager, log *slog.Logger) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(5 * time.Minute):
		}
		if ops.Busy() || ops.Broken() { // after a failed rollback the files are not worth a backup
			continue
		}
		var err error
		if made, _ := b.store.Newest(); time.Since(made.Created) >= 24*time.Hour {
			_, err = b.make(ctx)
		} else if f, ok := b.store.Pending(); ok {
			err = b.store.Upload(ctx, f, b.up)
		}
		if err != nil && ctx.Err() == nil {
			log.Warn("the backup is not stored yet", "error", err)
		}
	}
}

// eraseDeleted erases what deleted accounts left, now and every few minutes: an admin can delete one in the game too, and an
// earlier run may have died before it erased a file. A copy for a rollback that could not be deleted goes as well, unless it
// is still needed or an unreadable journal says that it may be.
func eraseDeleted(ctx context.Context, store *backup.Store, ops *operation.Manager, journal bool, log *slog.Logger) {
	for {
		if !ops.Busy() {
			erase(store, log)
			if journal && !ops.Broken() {
				if err := store.DropSnapshot(); err != nil {
					log.Warn("the rollback copy stays", "error", err)
				}
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(5 * time.Minute):
		}
	}
}

func erase(store *backup.Store, log *slog.Logger) {
	n, err := store.EraseDeleted()
	if n > 0 {
		log.Info("erased what deleted accounts left", "files", n)
	}
	if err != nil {
		log.Error("what deleted accounts left is not all erased; the next try is in a few minutes", "error", err)
	}
}

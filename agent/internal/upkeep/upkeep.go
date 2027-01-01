// Package upkeep does the small jobs around the game server that the server leaves to its host.
package upkeep

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"regexp"
	"slices"
	"time"

	"github.com/aethyriion/aethyrwatch/agent/internal/host"
)

// The server bounds its log, telemetry, integrity reports, player reports and replays itself. It never deletes what its matches
// write into the logs folder: input recordings (off here, see the compose file), aim statistics, kill cams, script failures.
const (
	matchFileAge  = 14 * 24 * time.Hour
	matchFileSize = 1 << 30 // all of them together
	crashLogSize  = 16 << 20
)

// matchFile is a name that begins with a match's id (server/internal/game/match, recordingName).
var matchFile = regexp.MustCompile(`^[0-9a-f]{32}-.*\.(jsonl|json|prp|gz|part|csv)$`)

// Logs bounds those files in the folder logs of config, once an hour until ctx ends.
func Logs(ctx context.Context, config string, log *slog.Logger) {
	for {
		if n, err := sweep(config, time.Now()); err != nil && !errors.Is(err, fs.ErrNotExist) {
			log.Warn("old match files could not be deleted", "error", err)
		} else if n > 0 {
			log.Info("deleted old match files", "files", n)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Hour):
		}
	}
}

func sweep(config string, now time.Time) (deleted int, err error) {
	// What is in config is the game server's, and the folder logs too, so it may be a link: os.Root never follows one out of config.
	base, err := os.OpenRoot(config)
	if err != nil {
		return 0, err
	}
	defer base.Close()
	root, err := base.OpenRoot("logs")
	if err != nil {
		return 0, err
	}
	defer root.Close()
	entries, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return 0, err
	}
	var files []fs.FileInfo
	total := int64(0)
	for _, e := range entries {
		info, ierr := e.Info()
		if ierr != nil || !info.Mode().IsRegular() {
			continue
		}
		if e.Name() == "crashes.jsonl" && info.Size() > crashLogSize {
			err = errors.Join(err, root.Remove(e.Name()))
			deleted++
		}
		if matchFile.MatchString(e.Name()) {
			files, total = append(files, info), total+info.Size()
		}
	}
	slices.SortFunc(files, func(a, b fs.FileInfo) int { return a.ModTime().Compare(b.ModTime()) })
	for _, f := range files {
		if now.Sub(f.ModTime()) < matchFileAge && total <= matchFileSize {
			break
		}
		err = errors.Join(err, root.Remove(f.Name()))
		total -= f.Size()
		deleted++
	}
	return deleted, err
}

// Caller is the OpenWatch admin surface.
type Caller interface {
	Call(ctx context.Context, act string, args map[string]string) (json.RawMessage, error)
}

// Settings gives the server the settings this machine was made with. The server takes these from its admin surface alone, and
// keeps them. Each value is given once: what an admin sets in the panel later stays, until a new machine comes with another value.
func Settings(ctx context.Context, server Caller, file string, want map[string]string, log *slog.Logger) {
	for {
		err := apply(ctx, server, file, want)
		if err == nil || ctx.Err() != nil {
			return
		}
		log.Info("the settings wait for the server", "error", err)
		select {
		case <-ctx.Done():
			return
		case <-time.After(15 * time.Second):
		}
	}
}

func apply(ctx context.Context, server Caller, file string, want map[string]string) error {
	applied := map[string]string{}
	if raw, err := os.ReadFile(file); err == nil {
		if err := json.Unmarshal(raw, &applied); err != nil {
			applied = map[string]string{} // then they are simply given again
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	for name, value := range want {
		if value == "" || applied[name] == value {
			continue
		}
		if _, err := server.Call(ctx, "setting.set", map[string]string{"name": name, "value": value}); err != nil {
			return err
		}
		applied[name] = value
		raw, _ := json.Marshal(applied)
		if err := host.WriteFile(file, raw, 0o600); err != nil {
			return err
		}
	}
	return nil
}

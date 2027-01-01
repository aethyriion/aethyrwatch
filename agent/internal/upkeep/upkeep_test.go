package upkeep

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSweep(t *testing.T) {
	config, outside := t.TempDir(), filepath.Join(t.TempDir(), "keep")
	dir := filepath.Join(config, "logs")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	id := strings.Repeat("0123456789abcdef", 2)
	now := time.Now()
	write := func(path string, age time.Duration, size int64) {
		t.Helper()
		if err := os.WriteFile(path, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := errors.Join(os.Truncate(path, size), os.Chtimes(path, now, now.Add(-age))); err != nil {
			t.Fatal(err)
		}
	}
	old := 400 * 24 * time.Hour
	write(outside, old, 1)
	write(filepath.Join(dir, "openwatch.log"), old, 1)
	write(filepath.Join(dir, "telemetry.jsonl"), old, 1)
	write(filepath.Join(dir, id+"-inputs.jsonl.gz"), old, 1)
	write(filepath.Join(dir, id+"-a-inputs.jsonl"), 3*time.Hour, 700<<20) // sparse
	write(filepath.Join(dir, id+"-b-inputs.jsonl"), 2*time.Hour, 700<<20)
	write(filepath.Join(dir, id+"-killcam-leave-00000001-2.prp"), time.Hour, 1)
	write(filepath.Join(dir, "crashes.jsonl"), 0, crashLogSize+1)
	if err := os.Symlink(outside, filepath.Join(dir, id+"-link.json")); err != nil {
		t.Fatal(err)
	}
	if n, err := sweep(config, now); n != 3 || err != nil {
		t.Errorf("deleted %d, %v", n, err)
	}
	for _, name := range []string{"openwatch.log", "telemetry.jsonl", id + "-b-inputs.jsonl", id + "-killcam-leave-00000001-2.prp"} {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Error(err)
		}
	}
	if _, err := os.Stat(outside); err != nil {
		t.Error("a link was followed")
	}

	// The folder itself is a link.
	elsewhere := t.TempDir()
	write(filepath.Join(elsewhere, id+"-inputs.jsonl.gz"), old, 1)
	linked := t.TempDir()
	if err := os.Symlink(elsewhere, filepath.Join(linked, "logs")); err != nil {
		t.Fatal(err)
	}
	if n, err := sweep(linked, now); n != 0 || err == nil {
		t.Errorf("deleted %d outside, %v", n, err)
	}
}

type fake struct {
	sets []string
	fail bool
}

func (f *fake) Call(_ context.Context, act string, args map[string]string) (json.RawMessage, error) {
	if f.fail {
		return nil, errors.New("the server is not running")
	}
	f.sets = append(f.sets, act+" "+args["name"]+"="+args["value"])
	return nil, nil
}

func TestSettingsAreGivenOnce(t *testing.T) {
	file, f, ctx := filepath.Join(t.TempDir(), "applied.json"), &fake{fail: true}, context.Background()
	give := func(v string) error { return apply(ctx, f, file, map[string]string{"X": v}) }
	if give("1.5") == nil {
		t.Error("a server that is down took a setting")
	}
	f.fail = false
	for _, v := range []string{"1.5", "1.5", "", "1.25", "1.25"} {
		if err := give(v); err != nil {
			t.Fatal(err)
		}
	}
	if got := strings.Join(f.sets, ","); got != "setting.set X=1.5,setting.set X=1.25" {
		t.Errorf("got %s", got)
	}
}

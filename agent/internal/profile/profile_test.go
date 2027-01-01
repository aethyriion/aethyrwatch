package profile

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestReadRank(t *testing.T) {
	config := t.TempDir()
	if r, err := ReadRank(config, "Alpha"); err != nil || len(r.Ratings) != 0 || r.Ratings == nil {
		t.Errorf("no folder yet: %+v %v", r, err)
	}
	dir := filepath.Join(config, "profiles")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	put := func(path, text string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	const good = `{"player_name":"secret","credits":5,"ratings":{"tank":2100,"open":3000},"rated_season":32}`
	put(filepath.Join(dir, "Alpha.json"), good)
	put(filepath.Join(dir, "New.json"), `{"level":1}`)
	put(filepath.Join(dir, "Broken.json"), `{`)
	put(filepath.Join(dir, "Gone.json.removed-20260102T030405Z"), good)
	outside := filepath.Join(t.TempDir(), "outside.json")
	put(outside, good)
	if err := os.Symlink(outside, filepath.Join(dir, "Link.json")); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(filepath.Join(dir, "Pipe.json"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"Alpha", "alpha", " ALPHA "} {
		if r, err := ReadRank(config, name); err != nil || r.Season != 32 || len(r.Ratings) != 2 || r.Ratings["tank"] != 2100 || r.Ratings["open"] != 3000 {
			t.Errorf("%q: %+v %v", name, r, err)
		}
	}
	for _, name := range []string{"New", "Nobody", "Gone"} {
		if r, err := ReadRank(config, name); err != nil || r.Ratings == nil || len(r.Ratings) != 0 {
			t.Errorf("%q: %+v %v", name, r, err)
		}
	}
	for _, name := range []string{"Link", "Pipe", "Broken", "", " ", ".", "..", "../profiles/Alpha", "Alpha.json", "a/b", "a\x00", "\xff", strings.Repeat("a", 65)} {
		r, err := ReadRank(config, name)
		if err == nil || len(r.Ratings) != 0 {
			t.Errorf("%q was read: %+v", name, r)
		} else if strings.Contains(err.Error(), config) {
			t.Errorf("%q: the error has the path: %v", name, err)
		}
	}
	// The folder is the game server's: a link in its place must not lead the agent, which is root, elsewhere.
	if err := os.Rename(dir, filepath.Join(filepath.Dir(outside), "profiles")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(filepath.Dir(outside), "profiles"), dir); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadRank(config, "Alpha"); err == nil {
		t.Error("a folder that is a link was followed")
	}
}

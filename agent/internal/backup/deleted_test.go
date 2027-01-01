package backup

import (
	"archive/tar"
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func profiles(t *testing.T, s *Store) []string {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(s.Config, "profiles"))
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

func TestEraseDeleted(t *testing.T) {
	s, _ := store(t)
	_ = os.RemoveAll(filepath.Join(s.Config, "profiles"))
	const gone = ".json.removed-20260102T030405Z"
	stay := []string{
		"Mira.json",                            // made again after a deletion
		"Mira 2.json",                          // another account
		"removed-20260102T030405Z.json",        // a name may look like this
		"Mira.json.removed-20269902T030405Z",   // no time
		"Mira.json.removed-20260102T030405Z.x", // not the server's
		"Mira.json.removed-",
		"Mira.json.123.tmp", // still being written
		"notes.txt",
	}
	erase := []string{"Mira" + gone, "Mira.json.removed-20260203T040506Z", "Ünal-_ 9" + gone, "Mira.json.456.tmp"}
	for _, name := range slices.Concat(stay, erase) {
		put(t, s.Config, "profiles/"+name, "x")
	}
	outside := filepath.Join(t.TempDir(), "x")
	put(t, filepath.Dir(outside), "x", "keep")
	if err := os.Symlink(outside, filepath.Join(s.Config, "profiles", "Link"+gone)); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(s.Config, "profiles", "Folder"+gone), 0o700); err != nil {
		t.Fatal(err)
	}
	put(t, s.Config, "local/passwords.json.789.tmp", "x")
	put(t, s.Config, "local/Mira"+gone, "not a profile")
	old := time.Now().Add(-2 * time.Hour)
	for _, name := range []string{"profiles/Mira.json.456.tmp", "local/passwords.json.789.tmp"} {
		if err := os.Chtimes(filepath.Join(s.Config, name), old, old); err != nil {
			t.Fatal(err)
		}
	}

	if n, err := s.EraseDeleted(); n != 5 || err != nil {
		t.Errorf("erased %d, %v", n, err)
	}
	want := slices.Sorted(slices.Values(append(stay, "Link"+gone, "Folder"+gone)))
	if got := slices.Sorted(slices.Values(profiles(t, s))); !slices.Equal(got, want) {
		t.Errorf("left\n%q, want\n%q", got, want)
	}
	if raw, err := os.ReadFile(outside); err != nil || string(raw) != "keep" {
		t.Error("a link was followed")
	}
	if _, err := os.Stat(filepath.Join(s.Config, "local/Mira"+gone)); err != nil {
		t.Error("a file outside profiles/ was erased")
	}
	if n, err := s.EraseDeleted(); n != 0 || err != nil {
		t.Errorf("again: %d, %v", n, err)
	}
}

// The folder of the profiles is the game server's: a link in its place must not lead the agent, which is root, elsewhere.
func TestEraseDeletedStaysInside(t *testing.T) {
	s, _ := store(t)
	outside := t.TempDir()
	put(t, outside, "Mira.json.removed-20260102T030405Z", "x")
	_ = os.RemoveAll(filepath.Join(s.Config, "profiles"))
	if err := os.Symlink(outside, filepath.Join(s.Config, "profiles")); err != nil {
		t.Fatal(err)
	}
	if n, _ := s.EraseDeleted(); n != 0 {
		t.Errorf("erased %d files outside", n)
	}
}

// The agent can die before it erases the file, and a backup can run meanwhile. Afterwards it only has to look again.
func TestNoCopyHoldsADeletedAccount(t *testing.T) {
	s, _ := store(t)
	put(t, s.Config, "profiles/Mira.json.removed-20260102T030405Z", "secret")
	put(t, s.Config, "profiles/Mira.json.12.tmp", "secret")
	put(t, s.Config, "profiles/Other.json", "live")
	for _, also := range [][]string{{notOffSite}, nil} { // the backup, and the copy for a rollback
		var out bytes.Buffer
		if err := writeTar(s.Config, &out, nil, also...); err != nil {
			t.Fatal(err)
		}
		live := false
		for r := tar.NewReader(&out); ; {
			h, err := r.Next()
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				t.Fatal(err)
			}
			live = live || h.Name == "profiles/Other.json"
			if strings.Contains(h.Name, "Mira") {
				t.Errorf("a copy holds %s", h.Name)
			}
		}
		if !live {
			t.Error("a copy lacks the other account")
		}
	}
	if n, err := s.EraseDeleted(); n != 1 || err != nil {
		t.Errorf("erased %d, %v", n, err)
	}
}

// An update of the server may name the file otherwise. Then deleted accounts would stay, and nobody would notice.
func TestTheServerStillNamesItSo(t *testing.T) {
	raw, err := os.ReadFile("../../../server/internal/accounts/registry.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `aside := path + ".removed-" + now.UTC().Format("20060102T150405Z")`) {
		t.Error("the server sets a deleted account's profile aside in another way: read Remove there and change deleted.go")
	}
}

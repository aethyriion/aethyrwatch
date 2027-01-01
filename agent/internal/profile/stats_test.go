package profile

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestStats(t *testing.T) {
	config := t.TempDir()
	r := &Reader{Config: config}
	if _, err := r.Stats(); err == nil {
		t.Error("no folder is not an empty list: everybody would count as deleted")
	}
	dir := filepath.Join(config, "profiles")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	put := func(file, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, file), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	put("Alpha.json", `{"player_name":"Shown","level":12,"experience":300,"credits":50,"ratings":{"tank":2100,"open":0},"rated_season":32,"wins":{"tank":3},
		"skill":{"tank":{"mu":1.5,"sigma":1,"games":4},"new":{"mu":1,"games":0}},"achievements":{"0x1":5,"0x2":6},"last_online":1700000000,"endorsement_score":2.5,
		"friends":["hidden-friend"],"silence_reason":"hidden-reason","settings":{"x":"hidden-setting"}}`)
	put("beta.json", `{"level":1}`)
	put("Gone.json.removed-20260102T030405Z", `{"level":9}`)
	put("beta.json.123.tmp", `{"level":9}`)
	all, err := r.Stats()
	if err != nil || all.Unread != 0 || len(all.Players) != 2 {
		t.Fatalf("%+v %v", all, err)
	}
	a := all.Players[0]
	if a.Account != "Alpha" || a.Shown != "Shown" || a.Level != 12 || a.Season != 32 || len(a.Ratings) != 1 || a.Ratings["tank"] != 2100 || a.Wins["tank"] != 3 ||
		len(a.Skill) != 1 || a.Skill["tank"] != 1.5 || a.Achievements != 2 || a.LastOnline != 1700000000 || a.EndorsementScore != 2.5 {
		t.Errorf("%+v", a)
	}
	if raw, _ := json.Marshal(all); strings.Contains(string(raw), "hidden") || strings.Contains(string(raw), "null") {
		t.Error(string(raw))
	}

	put("Alpha.json", `{"level":13}`)
	if err := os.Chtimes(filepath.Join(dir, "Alpha.json"), time.Time{}, time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	put("Broken.json", `{`)
	if err := os.Symlink("/etc/hostname", filepath.Join(dir, "Link.json")); err != nil {
		t.Fatal(err)
	}
	if all, err = r.Stats(); err != nil || all.Unread != 2 || len(all.Players) != 2 || all.Players[0].Level != 13 {
		t.Errorf("%+v %v", all, err)
	}
	if err := os.Remove(filepath.Join(dir, "beta.json")); err != nil {
		t.Fatal(err)
	}
	if all, err = r.Stats(); err != nil || len(all.Players) != 1 {
		t.Errorf("%+v %v", all, err)
	}
}

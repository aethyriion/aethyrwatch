package host

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const packSum = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

// label sets what the fake docker says of every image.
func label(t *testing.T, dir, pack string, decoders ...int) {
	t.Helper()
	list, _ := json.Marshal(decoders)
	text := fmt.Sprintf(`{"schema":1,"version":"v1.0.8","new_field":1,"pack":{"sha256":%q,"ready":true,"needs":{"format":1,"decoders":%s,"inputs":"8681b904",
		"rig":8,"collision":13,"navigation":2,"profile":1,"build":104319}}}`, pack, list)
	if err := os.WriteFile(filepath.Join(dir, "label"), []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func writePack(t *testing.T, dir string, change map[string]any) {
	t.Helper()
	manifest := map[string]any{"format": 1, "build": 104319, "decoderVersion": 130, "rigVersion": 8, "collisionVersion": 13, "navigationVersion": 2,
		"graphs": "graphs-104319-d130-8681b904.json.gz", "models": "models-104319-r8.json.gz"}
	profile := 1
	for k, v := range change {
		if k == "profile" {
			profile = v.(int)
			continue
		}
		manifest[k] = v
	}
	raw, _ := json.Marshal(manifest)
	if err := os.MkdirAll(filepath.Join(dir, "pack"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string]string{"pack/pack.json": string(raw), "client_profile.json": fmt.Sprintf(`{"version":%d}`, profile),
		"pack/graphs-104319-d130-8681b904.json.gz": "x", "pack/graphs-104319-d118-8681b904.json.gz": "x", "pack/graphs-104319-d130-00000000.json.gz": "x",
		"pack/models-104319-r8.json.gz": "x"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func TestPackMustFit(t *testing.T) {
	needs := Needs{Format: 1, Decoders: []int{131, 130}, Inputs: "8681b904", Rig: 8, Collision: 13, Navigation: 2, Profile: 1, Build: 104319}
	for name, change := range map[string]map[string]any{
		"format": {"format": 2}, "rig": {"rigVersion": 7}, "collision": {"collisionVersion": 12}, "navigation": {"navigationVersion": 1},
		"build": {"build": 1}, "profile": {"profile": 2}, "decoder": {"graphs": "graphs-104319-d118-8681b904.json.gz"},
		"inputs": {"graphs": "graphs-104319-d130-00000000.json.gz"}, "missing file": {"models": "models-1-r8.json.gz"}, "outside": {"models": "../x"}, "no graphs": {"graphs": ""},
	} {
		dir := t.TempDir()
		writePack(t, dir, change)
		if err := checkPack(dir, needs); err == nil {
			t.Errorf("a pack with another %s was taken", name)
		}
	}
	dir := t.TempDir()
	writePack(t, dir, nil)
	if err := checkPack(dir, needs); err != nil {
		t.Error(err)
	}
	if checkPack(t.TempDir(), needs) == nil {
		t.Error("an empty folder was taken")
	}
}

func TestPullRefusesAnImageWithoutItsPack(t *testing.T) {
	d, read := fakeDocker(t)
	dir := filepath.Dir(d.ImageFile)
	ref, _ := d.Ref(sum)
	ctx := context.Background()
	for name, text := range map[string]string{"no label": "<no value>", "not ready": `{"schema":1,"pack":{"sha256":null,"ready":false,"needs":{"format":1}}}`,
		"a later schema": `{"schema":2}`, "a path": strings.Replace(packSum, "a", "../", 1)} {
		if err := os.WriteFile(filepath.Join(dir, "label"), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		if d.Pull(ctx, ref, "") == nil || d.Up(ctx, ref) == nil {
			t.Errorf("%s was taken", name)
		}
	}
	label(t, dir, packSum, 129) // the pack has 130
	if err := d.Up(ctx, ref); err == nil || !strings.Contains(err.Error(), "does not fit") {
		t.Errorf("got %v", err)
	}
	if strings.Contains(read("args"), "compose") || read("image.env") != "" {
		t.Error("something was started")
	}
}

// Each image starts with its own pack, so a rollback has the old one still.
func TestPackFollowsTheImage(t *testing.T) {
	d, read := fakeDocker(t)
	dir := filepath.Dir(d.ImageFile)
	oldRef, _ := d.Ref(sum)
	newRef, _ := d.Ref("sha256:" + strings.Repeat("b", 64))
	ctx := context.Background()
	if err := d.Up(ctx, oldRef); err != nil {
		t.Fatal(err)
	}
	next := strings.Repeat("c", 64)
	third := strings.Repeat("d", 64)
	label(t, dir, next, 130)
	if err := d.Pull(ctx, newRef, ""); err != nil {
		t.Fatal(err)
	}
	if got := read("image.env"); got != "OPENWATCH_IMAGE="+oldRef+"\nOPENWATCH_PACK="+packSum+"\n" {
		t.Errorf("a pull changed what runs: %q", got)
	}
	if err := d.Up(ctx, newRef); err != nil {
		t.Fatal(err)
	}
	if got := read("image.env"); !strings.Contains(got, "OPENWATCH_PACK="+next) {
		t.Errorf("image.env is %q", got)
	}
	if _, err := os.Stat(filepath.Join(d.Packs, packSum)); err != nil {
		t.Error("the old pack is gone while a rollback may need it")
	}
	label(t, dir, third, 130)
	if err := d.Pull(ctx, oldRef, ""); err != nil {
		t.Fatal(err)
	}
	if entries, _ := os.ReadDir(d.Packs); len(entries) != 2 {
		t.Errorf("%d packs stay on the disk", len(entries))
	}
}

func TestOlderVersionsAreRefused(t *testing.T) {
	d, read := fakeDocker(t)
	dir, ctx := filepath.Dir(d.ImageFile), context.Background()
	hex := strings.Repeat("b", 64)
	ref, _ := d.Ref("sha256:" + hex)
	inUse, _ := d.Ref(sum)
	says := func(name, version string) {
		t.Helper()
		text := strings.Replace(read("label"), `"v1.0.8"`, version, 1)
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct {
		next, now string
		ok        bool
	}{
		{`"v1.0.8"`, `"v1.0.8"`, true}, {`"v1.0.10"`, `"v1.0.9"`, true}, {`"v2.0.0"`, `"v1.9.9"`, true},
		{`"v1.0.9"`, `"v1.0.10"`, false}, {`"v1.9.9"`, `"v2.0.0"`, false},
		{`""`, `"v1.0.8"`, false}, {`"v1.0.9"`, `""`, false}, {`"latest"`, `"v1.0.8"`, false}, {`null`, `null`, false}, {`9`, `"v1.0.8"`, false},
		{`"v1.0.9-rc1"`, `"v1.0.8"`, false}, {`"v99999999999999999999.0.0"`, `"v1.0.8"`, false},
	} {
		says("label-"+hex, c.next)
		says("label-"+strings.TrimPrefix(sum, "sha256:"), c.now)
		if err := d.Pull(ctx, ref, inUse); (err == nil) != c.ok {
			t.Errorf("%s over %s: %v", c.next, c.now, err)
		}
	}
	if err := d.Pull(ctx, ref, ""); err != nil { // the way back after a failed rollback
		t.Errorf("without a limit: %v", err)
	}
}

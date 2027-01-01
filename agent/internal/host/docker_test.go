package host

import (
	"context"
	"crypto/ed25519"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const sum = "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

// fakeDocker puts a docker in PATH that records its arguments and its input.
func fakeDocker(t *testing.T) (d *Docker, read func(string) string) {
	t.Helper()
	dir := t.TempDir()
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" >> '" + dir + "/args'\nif [ \"$1\" = exec ]; then cat > '" + dir + "/stdin'; fi\n" +
		"if [ \"$1\" = --config ]; then [ ! -e '" + dir + "/refuse-sign-in' ]; exit; fi\n" +
		"if [ \"$1\" = pull ]; then case $3 in *:sig-*) exec test -e '" + dir + "/signature';; *) touch '" + dir + "/here';; esac; fi\n" +
		"if [ \"$1 $2\" = 'image inspect' ]; then case $5 in *:sig-*) cat '" + dir + "/signature';; *) if [ -e '" + dir + "/label-'${5##*:} ]; then cat '" + dir + "/label-'${5##*:}; else cat '" + dir + "/here' '" + dir + "/label'; fi;; esac; fi\n"
	// The download makes a pack like the real one makes: whole, or not at all.
	fetch := "#!/bin/sh\nmkdir -p '" + dir + "/packs' && cp -r '" + dir + "/upstream' '" + dir + "/packs/'$1\n"
	if err := os.WriteFile(filepath.Join(dir, "fetch-pack"), []byte(fetch), 0o755); err != nil {
		t.Fatal(err)
	}
	writePack(t, filepath.Join(dir, "upstream"), nil)
	label(t, dir, packSum, 130)
	if err := os.WriteFile(filepath.Join(dir, "docker"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "here"), nil, 0o600); err != nil { // the image is on the machine
		t.Fatal(err)
	}
	// Their signatures were good before.
	if err := os.WriteFile(filepath.Join(dir, "verified"), []byte("ghcr.io/x/y@"+sum+"\nghcr.io/x/y@sha256:"+strings.Repeat("b", 64)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	return &Docker{Container: "openwatch", ComposeFile: "/c.yaml", ImageFile: filepath.Join(dir, "image.env"), Repository: "ghcr.io/x/y",
			Packs: filepath.Join(dir, "packs"), FetchPack: filepath.Join(dir, "fetch-pack"), Verified: filepath.Join(dir, "verified"),
			Keys: []ed25519.PublicKey{make(ed25519.PublicKey, ed25519.PublicKeySize)}},
		func(name string) string { raw, _ := os.ReadFile(filepath.Join(dir, name)); return string(raw) }
}

func TestPasswordGoesThroughStdinOnly(t *testing.T) {
	d, read := fakeDocker(t)
	if err := d.SetPassword(context.Background(), "Alpha", []byte("hunter2 $(id)"), true); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(read("args"), "hunter2") {
		t.Error("the password is on the command line")
	}
	if got := read("stdin"); got != "hunter2 $(id)\n" {
		t.Errorf("stdin was %q", got)
	}
}

func TestRefusesNamesAndPasswords(t *testing.T) {
	d, read := fakeDocker(t)
	for _, c := range []struct{ name, password string }{
		{"--password-stdin", "x"}, {"Al", "x"}, {"Al pha", "x"}, {"1abc", "x"}, {"", "x"}, {"Alpha", ""}, {"Alpha", "a\nb"}, {"Alpha", strings.Repeat("a", 1025)},
	} {
		if d.SetPassword(context.Background(), c.name, []byte(c.password), true) == nil {
			t.Errorf("%q with %d bytes was taken", c.name, len(c.password))
		}
	}
	if d.SetPassword(context.Background(), "-h", []byte("x"), false) == nil {
		t.Error("a name that is a flag was taken")
	}
	if read("args") != "" {
		t.Error("docker ran")
	}
}

func TestImages(t *testing.T) {
	d, read := fakeDocker(t)
	for _, bad := range []string{"latest", "sha256:abc", sum + "\nX=1", ""} {
		if _, err := d.Ref(bad); err == nil {
			t.Errorf("the digest %q was taken", bad)
		}
	}
	if d.Up(context.Background(), "ghcr.io/other/y@"+sum) == nil || d.Pull(context.Background(), "ghcr.io/x/y:latest", "") == nil {
		t.Error("a foreign image was taken")
	}
	ref, err := d.Ref(sum)
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Up(context.Background(), ref); err != nil {
		t.Fatal(err)
	}
	if got, err := d.Configured(); err != nil || got != ref {
		t.Errorf("configured %q, %v", got, err)
	}
	if !strings.Contains(read("args"), "compose") {
		t.Error("compose did not run")
	}
}

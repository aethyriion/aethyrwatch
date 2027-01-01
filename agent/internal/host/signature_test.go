package host

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// sign puts the signature of ref by a new key where the false docker has it, and gives the key.
func sign(t *testing.T, dir, ref string) ed25519.PublicKey {
	t.Helper()
	public, private, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "signature"), []byte(base64.StdEncoding.EncodeToString(ed25519.Sign(private, signed(ref)))+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return public
}

func TestOnlySignedImagesAreFetched(t *testing.T) {
	d, read := fakeDocker(t)
	dir, ctx := filepath.Dir(d.ImageFile), context.Background()
	ref, _ := d.Ref(sum)
	other := "ghcr.io/x/y@sha256:" + strings.Repeat("a", 64)
	os.Remove(filepath.Join(dir, "here")) // the image is not on the machine

	good := d.Keys
	for name, spoil := range map[string]func(){
		"another key":             func() { sign(t, dir, ref) },
		"another image":           func() { d.Keys = []ed25519.PublicKey{sign(t, dir, other)} },
		"another repository":      func() { d.Keys = []ed25519.PublicKey{sign(t, dir, "ghcr.io/x/z@"+sum)} },
		"no signature":            func() { os.Remove(filepath.Join(dir, "signature")) },
		"a signature that is odd": func() { os.WriteFile(filepath.Join(dir, "signature"), []byte("<no value>\n"), 0o600) },
	} {
		d.Keys = good
		spoil()
		if err := d.Pull(ctx, ref, ""); err == nil || !strings.Contains(err.Error(), "signature") {
			t.Errorf("%s: %v", name, err)
		}
		if strings.Contains(read("args"), "--quiet\n"+ref) {
			t.Errorf("%s: the image itself was fetched", name)
		}
	}

	spare := good[0]
	d.Keys = []ed25519.PublicKey{spare, sign(t, dir, ref)} // any of the keys will do
	if err := d.Pull(ctx, ref, ""); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(read("args"), "--quiet\n"+ref) {
		t.Error("the image was not fetched")
	}
	// What is on the machine was checked when it came. A restart must work without the registry.
	os.Remove(filepath.Join(dir, "signature"))
	if err := d.Up(ctx, ref); err != nil {
		t.Error(err)
	}
}

func TestSignInToTheRegistryMayEnd(t *testing.T) {
	d, read := fakeDocker(t)
	d.Login = t.TempDir()
	ref, _ := d.Ref(sum)
	if err := d.fetch(context.Background(), 1e9, ref); err != nil || strings.Contains(read("args"), "--config") {
		t.Errorf("without a sign-in: %v", err)
	}
	os.WriteFile(filepath.Join(d.Login, "config.json"), []byte("{}"), 0o600)
	if err := d.fetch(context.Background(), 1e9, ref); err != nil || !strings.Contains(read("args"), "--config\n"+d.Login) {
		t.Errorf("with a sign-in: %v", err)
	}
	os.WriteFile(filepath.Join(filepath.Dir(d.ImageFile), "refuse-sign-in"), nil, 0o600)
	if err := d.fetch(context.Background(), 1e9, ref); err != nil {
		t.Errorf("a sign-in that ended: %v", err)
	}
}

func TestParseKeys(t *testing.T) {
	good := base64.StdEncoding.EncodeToString(make([]byte, 32))
	if keys, err := ParseKeys([]string{good, good}); err != nil || len(keys) != 2 {
		t.Error(err)
	}
	for _, bad := range [][]string{nil, {""}, {good, "x"}, {base64.StdEncoding.EncodeToString(make([]byte, 31))}} {
		if _, err := ParseKeys(bad); err == nil {
			t.Errorf("%q was taken", bad)
		}
	}
}

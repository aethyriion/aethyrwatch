package host

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"fmt"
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
	os.Remove(d.Verified)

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

// Looking for a signature puts an image on the machine that nobody checked. It may be any image, if its clean-up fails.
func TestAnImageOnTheMachineIsNotTrustedForThat(t *testing.T) {
	d, read := fakeDocker(t)
	dir, ctx := filepath.Dir(d.ImageFile), context.Background()
	ref, _ := d.Ref(sum)
	os.Remove(d.Verified)
	for what, try := range map[string]func() error{"pull": func() error { return d.Pull(ctx, ref, "") }, "up": func() error { return d.Up(ctx, ref) }} {
		if err := try(); err == nil || !strings.Contains(err.Error(), "signature") {
			t.Errorf("%s: %v", what, err)
		}
	}
	if strings.Contains(read("args"), "compose") || read("image.env") != "" || read("verified") != "" {
		t.Error("the image was used")
	}
	d.Keys = []ed25519.PublicKey{sign(t, dir, ref)}
	if err := d.Pull(ctx, ref, ""); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(read("args"), "--quiet\n"+ref) || read("verified") != ref+"\n" {
		t.Errorf("with a signature it is used as it is, and remembered: %q", read("verified"))
	}
}

// A machine from before there was a list keeps its image without the registry, and can go back to it.
func TestTheConfiguredImageIsTrusted(t *testing.T) {
	d, read := fakeDocker(t)
	ctx := context.Background()
	ref, _ := d.Ref(sum)
	os.Remove(d.Verified)
	os.WriteFile(d.ImageFile, []byte("OPENWATCH_IMAGE="+ref+"\nOPENWATCH_PACK="+packSum+"\n"), 0o600)
	if err := d.Up(ctx, ref); err != nil || read("verified") != ref+"\n" {
		t.Errorf("%v %q", err, read("verified"))
	}
	for i := range 2 * maxVerified {
		if err := d.trust(fmt.Sprint("ghcr.io/x/y@", i)); err != nil {
			t.Fatal(err)
		}
	}
	if list := d.verified(); len(list) != maxVerified || list[len(list)-1] != fmt.Sprint("ghcr.io/x/y@", 2*maxVerified-1) {
		t.Errorf("%q", list)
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

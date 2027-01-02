package host

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// SignatureLabel is the label with an image's signature. It is on a tiny image of its own, whose tag is sig-<the image's digest>,
// so that the same docker command and the same right to read fetch both. The workflow images.yml makes it, from main alone.
const SignatureLabel = "gg.aethyrwatch.signature"

// signed is the text that is signed. It names the repository and the digest, so a signature is good for that image and no other.
func signed(ref string) []byte { return []byte("aethyrwatch image v1\n" + ref + "\n") }

// ParseKeys reads the public keys that may sign images: 32 bytes each, as base64.
func ParseKeys(keys []string) ([]ed25519.PublicKey, error) {
	if len(keys) == 0 {
		return nil, errors.New("there is no key to check images with")
	}
	var out []ed25519.PublicKey
	for _, k := range keys {
		raw, err := base64.StdEncoding.Strict().DecodeString(k)
		if err != nil || len(raw) != ed25519.PublicKeySize {
			return nil, fmt.Errorf("%q is not an Ed25519 public key in base64", k)
		}
		out = append(out, raw)
	}
	return out, nil
}

// verify makes sure that our workflow signed ref. It fetches the signature and nothing of the image itself.
func (d *Docker) verify(ctx context.Context, ref string) error {
	repo, sum, _ := strings.Cut(ref, "@")
	tag := repo + ":sig-" + strings.TrimPrefix(sum, "sha256:")
	if err := d.fetch(ctx, 2*time.Minute, tag); err != nil {
		return fmt.Errorf("the image has no signature that can be read, and is not used: %w", err)
	}
	out, err := run(ctx, 30*time.Second, nil, "image", "inspect", "--format", `{{index .Config.Labels "`+SignatureLabel+`"}}`, tag)
	if err != nil {
		return err
	}
	_, _ = run(ctx, 30*time.Second, nil, "image", "rm", tag) // it is needed once
	signature, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(out)))
	if err == nil {
		for _, key := range d.Keys {
			if ed25519.Verify(key, signed(ref), signature) {
				return nil
			}
		}
	}
	return errors.New("the image's signature is not from our workflow: it is not used")
}

// maxVerified is how many images are remembered: the one that runs, the one before it, and some more.
const maxVerified = 20

// trusted reports whether ref's signature was good before, so that a restart or a rollback works without the registry. The
// configured image counts too: only Up names one there, after the check, or setup.sh on a new machine. A real one has no image yet,
// so it is checked all the same. The test server's has fetched one that nobody signed (infra/servers/modules/test).
func (d *Docker) trusted(ref string) bool {
	if now, err := d.Configured(); err == nil && now == ref {
		return true
	}
	return slices.Contains(d.verified(), ref)
}

func (d *Docker) verified() []string {
	raw, _ := os.ReadFile(d.Verified) // without the file, signatures are checked again
	return strings.Fields(string(raw))
}

// trust remembers ref, the newest last.
func (d *Docker) trust(ref string) error {
	list := d.verified()
	if len(list) > 0 && list[len(list)-1] == ref {
		return nil
	}
	list = append(slices.DeleteFunc(list, func(r string) bool { return r == ref }), ref)
	return WriteFile(d.Verified, []byte(strings.Join(list[max(0, len(list)-maxVerified):], "\n")+"\n"), 0o600)
}

// fetch pulls a reference. For private packages, the folder Login has a sign-in. The registry refuses a
// sign-in that has ended even for a public package, so then it tries without one.
func (d *Docker) fetch(ctx context.Context, limit time.Duration, ref string) error {
	if _, err := os.Stat(filepath.Join(d.Login, "config.json")); d.Login != "" && err == nil {
		if _, err := command(ctx, limit, nil, "docker", "--config", d.Login, "pull", "--quiet", ref); err == nil || ctx.Err() != nil {
			return err
		}
	}
	_, err := run(ctx, limit, nil, "pull", "--quiet", ref)
	return err
}

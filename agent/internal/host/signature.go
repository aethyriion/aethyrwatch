package host

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"path/filepath"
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

// fetch pulls a reference. While our packages are private, the folder Login has the sign-in for them. The registry refuses a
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

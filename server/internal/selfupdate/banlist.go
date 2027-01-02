// SPDX-FileCopyrightText: Copyright (C) 2026 OpenWatch Team
// SPDX-License-Identifier: LicenseRef-OpenWatch-Snapshot-1.0

package selfupdate

import (
	"context"
	"crypto/ed25519"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"
)

const (
	// BanListName is the default relative path of the signed hardware-bucket ban list on the feed.
	BanListName = "banlist.json"
	// SyncedBanListFileName is the local cache file name for a signature-verified ban list.
	SyncedBanListFileName = "synced-banlist.json"
	// BanListBucketTPMEK is bucket 0 (TPM endorsement key), which uniquely identifies a device on its own.
	BanListBucketTPMEK = 0
	// DefaultBanListCacheTTL is how long a signature-verified synced-banlist.json cache is treated as fresh
	// during pre-launch checks without blocking on a synchronous network round-trip.
	DefaultBanListCacheTTL = 30 * time.Minute

	maxBanListBytes     = 2 << 20
	maxBanListEntries   = 50_000
	maxBanBuckets       = 32
	maxBanBucketHashLen = 128
	maxBanIDLen         = 128
	maxBanReasonLen     = 256
	maxBanSaltLen       = 128
	maxBanPublisherLen  = 128
	maxFeedAssetRefLen  = 512
)

// BanListEntry is one signed hardware-bucket ban record checked strictly locally in RAM (zero upload).
type BanListEntry struct {
	ID        string         `json:"id"`
	Buckets   map[int]string `json:"buckets"`
	Reason    string         `json:"reason,omitempty"`
	ExpiresAt time.Time      `json:"expires_at,omitempty"`
}

// BanList is a signed feed ban list verified under the same Ed25519 feed key as latest.json.
type BanList struct {
	Publisher string         `json:"publisher,omitempty"`
	Salt      string         `json:"salt"`
	Seq       uint64         `json:"seq"`
	UpdatedAt time.Time      `json:"updated_at"`
	Entries   []BanListEntry `json:"entries"`
}

type banListEnvelope struct {
	BanList   []byte `json:"ban_list"`
	Signature []byte `json:"signature"`
}

// ParsePublicKey decodes a base64-encoded Ed25519 public key (such as selfupdate.Key).
func ParsePublicKey(encoded string) (ed25519.PublicKey, error) {
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(encoded))
	if err != nil || len(raw) != ed25519.PublicKeySize {
		return nil, errors.New("the launcher's update key is broken")
	}
	return ed25519.PublicKey(raw), nil
}

func validateFeedAssetRef(field, ref string) error {
	if ref == "" {
		return nil
	}
	if len(ref) > maxFeedAssetRefLen || strings.TrimSpace(ref) != ref {
		return fmt.Errorf("%s is padded or too long", field)
	}
	for _, r := range ref {
		if unicode.IsControl(r) || unicode.IsSpace(r) {
			return fmt.Errorf("%s contains control or space characters", field)
		}
	}
	if isAbsoluteHTTP(ref) {
		if _, err := validTargetURL(ref, ""); err != nil {
			return fmt.Errorf("%s %q: %w", field, ref, err)
		}
		return nil
	}
	if strings.Contains(ref, "://") || strings.Contains(ref, "\\") || strings.Contains(ref, "..") {
		return fmt.Errorf("%s must be a clean relative path or http/https URL", field)
	}
	return nil
}

func hasControlRune(s string) bool {
	for _, r := range s {
		if unicode.IsControl(r) {
			return true
		}
	}
	return false
}

func validateBanList(list BanList) error {
	if len(list.Publisher) > maxBanPublisherLen || hasControlRune(list.Publisher) {
		return errors.New("ban list publisher is invalid")
	}
	if len(list.Salt) > maxBanSaltLen || hasControlRune(list.Salt) {
		return errors.New("ban list salt is invalid")
	}
	if len(list.Entries) > 0 && strings.TrimSpace(list.Salt) == "" {
		return errors.New("ban list salt must not be empty when entries are present")
	}
	if len(list.Entries) > maxBanListEntries {
		return fmt.Errorf("ban list has too many entries (%d, max %d)", len(list.Entries), maxBanListEntries)
	}
	for i, e := range list.Entries {
		if len(e.ID) > maxBanIDLen || hasControlRune(e.ID) {
			return fmt.Errorf("ban list entry[%d] id is invalid", i)
		}
		if len(e.Reason) > maxBanReasonLen || hasControlRune(e.Reason) {
			return fmt.Errorf("ban list entry[%d] reason is invalid", i)
		}
		if len(e.Buckets) > maxBanBuckets {
			return fmt.Errorf("ban list entry[%d] has too many buckets", i)
		}
		for bucketID, hashVal := range e.Buckets {
			if bucketID < 0 {
				return fmt.Errorf("ban list entry[%d] has negative bucket id %d", i, bucketID)
			}
			if len(hashVal) > maxBanBucketHashLen || hasControlRune(hashVal) {
				return fmt.Errorf("ban list entry[%d] bucket %d hash is invalid", i, bucketID)
			}
		}
	}
	return nil
}

// SignBanList marshals and signs a BanList with the Ed25519 feed signing key into a {ban_list, signature} envelope.
func SignBanList(key ed25519.PrivateKey, list BanList) ([]byte, error) {
	if len(key) != ed25519.PrivateKeySize {
		return nil, errors.New("invalid Ed25519 private key")
	}
	if err := validateBanList(list); err != nil {
		return nil, err
	}
	raw, err := json.Marshal(list)
	if err != nil {
		return nil, err
	}
	return json.Marshal(banListEnvelope{
		BanList:   raw,
		Signature: ed25519.Sign(key, raw),
	})
}

// VerifyBanList verifies the Ed25519 signature of a {ban_list, signature} envelope and validates its payload.
func VerifyBanList(pubKey ed25519.PublicKey, content []byte) (*BanList, error) {
	if len(pubKey) != ed25519.PublicKeySize {
		return nil, errors.New("the launcher's update key is broken")
	}
	var env banListEnvelope
	if err := json.Unmarshal(content, &env); err != nil {
		return nil, fmt.Errorf("the ban list cannot be read: %w", err)
	}
	if len(env.BanList) == 0 || !ed25519.Verify(pubKey, env.BanList, env.Signature) {
		return nil, errors.New("the ban list is not signed by OpenWatch")
	}
	var list BanList
	if err := json.Unmarshal(env.BanList, &list); err != nil {
		return nil, fmt.Errorf("the ban list cannot be read: %w", err)
	}
	if err := validateBanList(list); err != nil {
		return nil, fmt.Errorf("the ban list is invalid: %w", err)
	}
	return &list, nil
}

func resolveBanListURL(feedURL, relPath string) (string, error) {
	base, err := validTargetURL(feedURL, "")
	if err != nil {
		return "", err
	}
	name := strings.TrimSpace(relPath)
	if name == "" {
		name = BanListName
	}
	if err := validateFeedAssetRef("ban_list_url", name); err != nil {
		return "", errors.New("the ban list address is broken")
	}
	if isAbsoluteHTTP(name) {
		return validTargetURL(name, base)
	}
	return strings.TrimSuffix(base, "/") + "/" + strings.TrimPrefix(name, "/"), nil
}

func fetchBanListBytes(ctx context.Context, client *http.Client, feedURL, relPath string) ([]byte, error) {
	target, err := resolveBanListURL(feedURL, relPath)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, errors.New("the ban list address is broken")
	}
	hc := client
	if hc == nil {
		hc = updateHTTPClient
	}
	resp, err := hc.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, errors.New("the update server did not answer in time")
		}
		return nil, errors.New("the update server cannot be reached")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("the update server answered %s", resp.Status)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxBanListBytes+1))
	if err != nil {
		return nil, errors.New("the ban list download broke off")
	}
	if len(raw) > maxBanListBytes {
		return nil, errors.New("the ban list is too large")
	}
	return raw, nil
}

// FetchBanList downloads and Ed25519-verifies a signed feed ban list without uploading any client data.
func FetchBanList(ctx context.Context, client *http.Client, feedURL string, pubKey ed25519.PublicKey, relPath string) (*BanList, error) {
	if len(pubKey) != ed25519.PublicKeySize {
		return nil, errors.New("the launcher's update key is broken")
	}
	raw, err := fetchBanListBytes(ctx, client, feedURL, relPath)
	if err != nil {
		return nil, err
	}
	return VerifyBanList(pubKey, raw)
}

// FetchBanListCached downloads and verifies a signed feed ban list, persisting it to synced-banlist.json under
// stateDir. Monotonic Seq rollback protection keeps the newer cached list if a stale signed copy is served, and
// network failures fall back to the signature-verified local cache when present.
func FetchBanListCached(ctx context.Context, client *http.Client, feedURL string, pubKey ed25519.PublicKey, relPath, stateDir string) (*BanList, error) {
	if len(pubKey) != ed25519.PublicKeySize {
		return nil, errors.New("the launcher's update key is broken")
	}
	cached, hasCached := LoadCachedBanList(stateDir, feedURL, pubKey)
	raw, err := fetchBanListBytes(ctx, client, feedURL, relPath)
	if err != nil {
		if hasCached {
			return cached, nil
		}
		return nil, err
	}
	fetched, err := VerifyBanList(pubKey, raw)
	if err != nil {
		if hasCached {
			return cached, nil
		}
		return nil, err
	}
	if hasCached && fetched.Seq < cached.Seq {
		return cached, nil
	}
	if stateDir != "" && feedURL != "" {
		saveEnvelope(stateDir, SyncedBanListFileName, feedURL, raw)
	}
	return fetched, nil
}

// FetchBanListFreshOrCached returns a signature-verified cached synced-banlist.json immediately with zero network
// traffic when a valid cache for feedURL exists and is younger than ttl. Otherwise it delegates to FetchBanListCached.
func FetchBanListFreshOrCached(ctx context.Context, client *http.Client, feedURL string, pubKey ed25519.PublicKey, relPath, stateDir string, ttl time.Duration) (*BanList, error) {
	if len(pubKey) != ed25519.PublicKeySize {
		return nil, errors.New("the launcher's update key is broken")
	}
	if ttl > 0 && stateDir != "" && feedURL != "" {
		if cached, modTime, ok := LoadCachedBanListWithTime(stateDir, feedURL, pubKey); ok {
			if age := time.Since(modTime); age >= -time.Minute && age < ttl {
				return cached, nil
			}
		}
	}
	return FetchBanListCached(ctx, client, feedURL, pubKey, relPath, stateDir)
}

// LoadCachedBanListWithTime loads and Ed25519-verifies synced-banlist.json from stateDir for the given origin feed URL,
// also returning the cache file's modification time. Returns (nil, zero, false) when missing, oversized, tampered,
// signed by another key, or belonging to another origin.
func LoadCachedBanListWithTime(stateDir, origin string, pubKey ed25519.PublicKey) (*BanList, time.Time, bool) {
	if stateDir == "" || origin == "" || len(pubKey) != ed25519.PublicKeySize {
		return nil, time.Time{}, false
	}
	path := filepath.Join(stateDir, SyncedBanListFileName)
	info, err := os.Stat(path)
	if err != nil || info.IsDir() || info.Size() > maxBanListBytes*2 {
		return nil, time.Time{}, false
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, time.Time{}, false
	}
	var sf savedFeed
	if err := json.Unmarshal(raw, &sf); err != nil || sf.Origin != origin {
		return nil, time.Time{}, false
	}
	list, err := VerifyBanList(pubKey, sf.Envelope)
	if err != nil {
		return nil, time.Time{}, false
	}
	return list, info.ModTime(), true
}

// LoadCachedBanList loads and Ed25519-verifies synced-banlist.json from stateDir for the given origin feed URL.
// Returns (nil, false) when missing, oversized, tampered, signed by another key, or belonging to another origin.
func LoadCachedBanList(stateDir, origin string, pubKey ed25519.PublicKey) (*BanList, bool) {
	list, _, ok := LoadCachedBanListWithTime(stateDir, origin, pubKey)
	return list, ok
}

func normalizeBucketHash(v string) string {
	return strings.ToLower(strings.TrimSpace(v))
}

// CheckLocalBuckets compares locally computed hardware bucket hashes against non-expired entries of list
// strictly in RAM (zero bytes uploaded). An entry matches when bucket 0 (tpm_ek) matches OR >= 2 distinct
// buckets of that entry match.
func CheckLocalBuckets(list *BanList, localHashes map[int]string, now time.Time) (blocked bool, reason string) {
	if list == nil || len(list.Entries) == 0 || len(localHashes) == 0 {
		return false, ""
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	for _, entry := range list.Entries {
		if !entry.ExpiresAt.IsZero() && !now.Before(entry.ExpiresAt) {
			continue
		}
		matches := 0
		tpmMatch := false
		for bucketID, wantRaw := range entry.Buckets {
			want := normalizeBucketHash(wantRaw)
			if want == "" {
				continue
			}
			got := normalizeBucketHash(localHashes[bucketID])
			if got == "" {
				continue
			}
			if subtle.ConstantTimeCompare([]byte(got), []byte(want)) == 1 {
				matches++
				if bucketID == BanListBucketTPMEK {
					tpmMatch = true
				}
			}
		}
		if tpmMatch || matches >= 2 {
			r := strings.TrimSpace(entry.Reason)
			if r == "" {
				r = "device banned by feed ban list"
			}
			return true, r
		}
	}
	return false, ""
}

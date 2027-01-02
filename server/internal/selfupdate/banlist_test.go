// SPDX-FileCopyrightText: Copyright (C) 2026 OpenWatch Team
// SPDX-License-Identifier: LicenseRef-OpenWatch-Snapshot-1.0

package selfupdate

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestReleaseBanListAndDLLManifestURLBackwardsCompat(t *testing.T) {
	public, private := newKey(t)

	// 1. Legacy v1.0.15 latest.json without ban_list_url / dll_manifest_url must still verify and sync cleanly.
	legacy := Release{
		Version: "v1.0.15",
		Zip:     "v1.0.15/launcher.zip",
		Size:    1234,
		SHA256:  strings.Repeat("a", 64),
	}
	rawLegacy, err := json.Marshal(legacy)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(rawLegacy), "ban_list_url") || strings.Contains(string(rawLegacy), "dll_manifest_url") {
		t.Fatalf("omitempty broken on Release: %s", rawLegacy)
	}
	signedLegacy, err := Sign(private, legacy)
	if err != nil {
		t.Fatal(err)
	}
	verifiedLegacy, err := verify(public, signedLegacy)
	if err != nil || verifiedLegacy.BanListURL != "" || verifiedLegacy.DLLManifestURL != "" {
		t.Fatalf("legacy verify = %+v, err=%v", verifiedLegacy, err)
	}

	// 2. Manifest with ban_list_url and dll_manifest_url signs, verifies, and propagates through SyncFrom.
	signedNew, err := Sign(private, Release{
		BanListURL:     "banlist.json",
		DLLManifestURL: "dll-manifest.json",
		Servers:        []ServerEntry{{Address: "play.example:13726", Label: "Play"}},
	})
	if err != nil {
		t.Fatalf("Sign with ban_list_url/dll_manifest_url: %v", err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/"+ManifestName {
			w.Write(signedNew)
			return
		}
		http.NotFound(w, r)
	}))
	oldURL, oldKey := URL, Key
	URL, Key = srv.URL, base64.StdEncoding.EncodeToString(public)
	t.Cleanup(func() { srv.Close(); URL, Key = oldURL, oldKey })

	res, err := SyncFrom(context.Background(), "v1.0.15", t.TempDir())
	if err != nil || res == nil {
		t.Fatalf("SyncFrom: %+v, %v", res, err)
	}
	if res.BanListURL != "banlist.json" || res.DLLManifestURL != "dll-manifest.json" {
		t.Fatalf("SyncResult URLs = (%q, %q), want (banlist.json, dll-manifest.json)", res.BanListURL, res.DLLManifestURL)
	}

	// 3. Invalid asset refs (path traversal, control chars) are rejected.
	if _, err := Sign(private, Release{BanListURL: "../evil.json"}); err == nil {
		t.Fatal("path traversal ban_list_url accepted")
	}
	if _, err := Sign(private, Release{DLLManifestURL: "bad\nurl"}); err == nil {
		t.Fatal("newline dll_manifest_url accepted")
	}
}

func TestSignAndVerifyBanListRejectsForgeryAndTampering(t *testing.T) {
	pub, priv := newKey(t)
	_, otherPriv := newKey(t)

	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	list := BanList{
		Publisher: "openwatch-feed",
		Salt:      "feed-salt-v1",
		Seq:       7,
		UpdatedAt: now,
		Entries: []BanListEntry{
			{
				ID:        "ban-001",
				Buckets:   map[int]string{0: "aabbcc", 1: "112233", 2: "445566"},
				Reason:    "confirmed cheat",
				ExpiresAt: now.Add(30 * 24 * time.Hour),
			},
		},
	}

	env, err := SignBanList(priv, list)
	if err != nil {
		t.Fatalf("SignBanList: %v", err)
	}
	got, err := VerifyBanList(pub, env)
	if err != nil {
		t.Fatalf("VerifyBanList: %v", err)
	}
	if got.Publisher != "openwatch-feed" || got.Salt != "feed-salt-v1" || got.Seq != 7 || len(got.Entries) != 1 || got.Entries[0].ID != "ban-001" {
		t.Fatalf("verified banlist mismatch: %+v", got)
	}

	// Wrong signing key must be rejected.
	forged, err := SignBanList(otherPriv, list)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := VerifyBanList(pub, forged); err == nil {
		t.Fatal("forged ban list accepted")
	}

	// Any single-bit tamper in the envelope must be rejected.
	tampered := append([]byte(nil), env...)
	tampered[len(tampered)/2] ^= 0x01
	if _, err := VerifyBanList(pub, tampered); err == nil {
		t.Fatal("tampered ban list accepted")
	}
}

func TestFetchBanListZeroUploadCacheRollbackAndTamperProtection(t *testing.T) {
	pub, priv := newKey(t)
	now := time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)

	makeSigned := func(seq uint64, reason string) []byte {
		t.Helper()
		b, err := SignBanList(priv, BanList{
			Publisher: "official",
			Salt:      "salt-v1",
			Seq:       seq,
			UpdatedAt: now,
			Entries: []BanListEntry{
				{ID: "e1", Buckets: map[int]string{0: "deadbeef"}, Reason: reason},
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		return b
	}

	current := makeSigned(10, "seq-10")
	var reqMethod string
	var reqContentLen int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reqMethod = r.Method
		reqContentLen = r.ContentLength
		if r.URL.Path == "/banlist.json" {
			w.Write(current)
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	// Direct FetchBanList verifies signature and sends zero upload bytes.
	direct, err := FetchBanList(context.Background(), srv.Client(), srv.URL, pub, "banlist.json")
	if err != nil || direct == nil || direct.Seq != 10 {
		t.Fatalf("FetchBanList: %+v, %v", direct, err)
	}
	if reqMethod != http.MethodGet || reqContentLen > 0 {
		t.Fatalf("expected GET with zero upload body, got %s contentLen=%d", reqMethod, reqContentLen)
	}

	// FetchBanListCached caches verified envelope to synced-banlist.json.
	stateDir := t.TempDir()
	cached10, err := FetchBanListCached(context.Background(), srv.Client(), srv.URL, pub, "", stateDir)
	if err != nil || cached10.Seq != 10 {
		t.Fatalf("FetchBanListCached seq 10: %+v, %v", cached10, err)
	}

	// Rollback attempt (validly signed older Seq=5) must NOT downgrade past cached Seq=10!
	current = makeSigned(5, "stale-seq-5")
	kept, err := FetchBanListCached(context.Background(), srv.Client(), srv.URL, pub, "", stateDir)
	if err != nil || kept.Seq != 10 || kept.Entries[0].Reason != "seq-10" {
		t.Fatalf("rollback protection failed: got %+v, err=%v", kept, err)
	}

	// Newer Seq=12 updates cache.
	current = makeSigned(12, "seq-12")
	updated, err := FetchBanListCached(context.Background(), srv.Client(), srv.URL, pub, "", stateDir)
	if err != nil || updated.Seq != 12 || updated.Entries[0].Reason != "seq-12" {
		t.Fatalf("newer Seq=12 not accepted: %+v, err=%v", updated, err)
	}

	// Shut down server: offline fallback serves verified synced-banlist.json (Seq=12).
	srv.Close()
	offline, err := FetchBanListCached(context.Background(), nil, srv.URL, pub, "", stateDir)
	if err != nil || offline == nil || offline.Seq != 12 {
		t.Fatalf("offline fallback failed: %+v, %v", offline, err)
	}

	// Tampering with synced-banlist.json causes LoadCachedBanList to reject it.
	cachePath := filepath.Join(stateDir, SyncedBanListFileName)
	raw, err := os.ReadFile(cachePath)
	if err != nil {
		t.Fatal(err)
	}
	raw[len(raw)-5] ^= 0x01
	if err := os.WriteFile(cachePath, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if bad, ok := LoadCachedBanList(stateDir, srv.URL, pub); ok || bad != nil {
		t.Fatalf("tampered synced-banlist.json accepted: %+v, ok=%v", bad, ok)
	}

	// HTTPS downgrade refusal and secret-free error message.
	if _, err := FetchBanList(context.Background(), nil, "https://feed.example/secret-token", pub, "http://downgrade.example/banlist.json"); err == nil || strings.Contains(err.Error(), "secret-token") {
		t.Fatalf("HTTPS downgrade check failed: %v", err)
	}
}

func TestCheckLocalBucketsMatchingRules(t *testing.T) {
	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	list := &BanList{
		Publisher: "official",
		Salt:      "salt-1",
		Seq:       1,
		UpdatedAt: now,
		Entries: []BanListEntry{
			{
				ID:      "tpm-only",
				Buckets: map[int]string{0: "AA11BB22", 1: "1111", 2: "2222"},
				Reason:  "tpm banned",
			},
			{
				ID:        "multi-bucket",
				Buckets:   map[int]string{1: "aaaa", 2: "bbbb", 3: "cccc"},
				Reason:    "hardware banned",
				ExpiresAt: now.Add(24 * time.Hour),
			},
			{
				ID:        "expired-entry",
				Buckets:   map[int]string{0: "expired-tpm", 1: "exp1", 2: "exp2"},
				Reason:    "old ban",
				ExpiresAt: now.Add(-time.Second),
			},
			{
				ID:      "other-entry",
				Buckets: map[int]string{4: "dddd", 5: "eeee"},
				Reason:  "other ban",
			},
		},
	}

	// 1. Bucket 0 (tpm_ek) alone blocks (case-insensitive).
	if blocked, reason := CheckLocalBuckets(list, map[int]string{0: "aa11bb22"}, now); !blocked || reason != "tpm banned" {
		t.Fatalf("bucket 0 match = (%v, %q), want (true, tpm banned)", blocked, reason)
	}

	// 2. Two non-zero buckets matching the same non-expired entry blocks.
	if blocked, reason := CheckLocalBuckets(list, map[int]string{1: "AAAA", 3: "cccc"}, now); !blocked || reason != "hardware banned" {
		t.Fatalf("2-bucket match = (%v, %q), want (true, hardware banned)", blocked, reason)
	}

	// 3. Only 1 non-zero bucket matching does NOT block.
	if blocked, reason := CheckLocalBuckets(list, map[int]string{1: "aaaa", 2: "different"}, now); blocked {
		t.Fatalf("single non-zero bucket falsely blocked: %q", reason)
	}

	// 4. One non-zero bucket matching entry A + one non-zero bucket matching entry B does NOT block.
	if blocked, reason := CheckLocalBuckets(list, map[int]string{1: "aaaa", 4: "dddd"}, now); blocked {
		t.Fatalf("cross-entry single buckets falsely blocked: %q", reason)
	}

	// 5. Expired entry does NOT block even if bucket 0 and multiple buckets match.
	if blocked, reason := CheckLocalBuckets(list, map[int]string{0: "expired-tpm", 1: "exp1", 2: "exp2"}, now); blocked {
		t.Fatalf("expired entry falsely blocked: %q", reason)
	}

	// 6. Empty hashes never match.
	listWithEmpty := &BanList{
		Entries: []BanListEntry{{ID: "empty", Buckets: map[int]string{0: "", 1: "   ", 2: ""}}},
	}
	if blocked, _ := CheckLocalBuckets(listWithEmpty, map[int]string{0: "", 1: "", 2: ""}, now); blocked {
		t.Fatal("empty hashes matched")
	}

	// 7. Nil list or empty local hashes never block.
	if blocked, _ := CheckLocalBuckets(nil, map[int]string{0: "aa11bb22"}, now); blocked {
		t.Fatal("nil list blocked")
	}
	if blocked, _ := CheckLocalBuckets(list, nil, now); blocked {
		t.Fatal("nil local hashes blocked")
	}
}

func TestBanListRejectsEmptySaltWithEntries(t *testing.T) {
	pub, priv := newKey(t)
	now := time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)

	// Empty or whitespace-only salt with entries MUST be rejected by SignBanList.
	for _, badSalt := range []string{"", "   "} {
		if _, err := SignBanList(priv, BanList{
			Publisher: "official",
			Salt:      badSalt,
			Seq:       1,
			UpdatedAt: now,
			Entries:   []BanListEntry{{ID: "b1", Buckets: map[int]string{0: "aabb"}}},
		}); err == nil {
			t.Fatalf("SignBanList accepted empty/blank salt %q with non-empty entries", badSalt)
		}
	}

	// VerifyBanList must also reject a manually signed envelope whose salt is empty when entries are present.
	rawPayload, err := json.Marshal(BanList{
		Publisher: "official",
		Salt:      "",
		Seq:       1,
		UpdatedAt: now,
		Entries:   []BanListEntry{{ID: "b1", Buckets: map[int]string{0: "aabb"}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	rawEnv, err := json.Marshal(banListEnvelope{
		BanList:   rawPayload,
		Signature: ed25519.Sign(priv, rawPayload),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := VerifyBanList(pub, rawEnv); err == nil {
		t.Fatal("VerifyBanList accepted empty salt with non-empty entries")
	}

	// Empty salt IS allowed when Entries is empty.
	emptyEnv, err := SignBanList(priv, BanList{
		Publisher: "official",
		Salt:      "",
		Seq:       2,
		UpdatedAt: now,
	})
	if err != nil {
		t.Fatalf("SignBanList rejected empty salt with zero entries: %v", err)
	}
	if got, err := VerifyBanList(pub, emptyEnv); err != nil || got.Seq != 2 {
		t.Fatalf("VerifyBanList empty entries = (%+v, %v)", got, err)
	}
}

func TestFetchBanListFreshOrCachedZeroNetworkFastPath(t *testing.T) {
	pub, priv := newKey(t)
	now := time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)

	makeSigned := func(seq uint64, reason string) []byte {
		t.Helper()
		b, err := SignBanList(priv, BanList{
			Publisher: "official",
			Salt:      "salt-fast",
			Seq:       seq,
			UpdatedAt: now,
			Entries:   []BanListEntry{{ID: "e1", Buckets: map[int]string{0: "deadbeef"}, Reason: reason}},
		})
		if err != nil {
			t.Fatal(err)
		}
		return b
	}

	var current atomic.Value
	current.Store(makeSigned(1, "seq-1"))
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.URL.Path == "/banlist.json" {
			_, _ = w.Write(current.Load().([]byte))
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	stateDir := t.TempDir()

	// 1. Cold cache performs 1 live fetch and writes synced-banlist.json.
	got1, err := FetchBanListFreshOrCached(context.Background(), srv.Client(), srv.URL, pub, "", stateDir, DefaultBanListCacheTTL)
	if err != nil || got1 == nil || got1.Seq != 1 {
		t.Fatalf("cold FetchBanListFreshOrCached = (%+v, %v)", got1, err)
	}
	if hits.Load() != 1 {
		t.Fatalf("cold hits = %d, want 1", hits.Load())
	}

	// Verify LoadCachedBanListWithTime returns a non-zero modTime matching the cache file.
	cached, modTime, ok := LoadCachedBanListWithTime(stateDir, srv.URL, pub)
	if !ok || cached == nil || cached.Seq != 1 || modTime.IsZero() {
		t.Fatalf("LoadCachedBanListWithTime = (%+v, %v, %v)", cached, modTime, ok)
	}

	// 2. Fresh cache (< TTL) returns immediately with ZERO HTTP requests, even if server has newer Seq=2.
	current.Store(makeSigned(2, "seq-2"))
	got2, err := FetchBanListFreshOrCached(context.Background(), srv.Client(), srv.URL, pub, "", stateDir, DefaultBanListCacheTTL)
	if err != nil || got2 == nil || got2.Seq != 1 {
		t.Fatalf("fresh FetchBanListFreshOrCached = (%+v, %v), want cached seq 1", got2, err)
	}
	if hits.Load() != 1 {
		t.Fatalf("fresh cache made network request: hits = %d, want 1", hits.Load())
	}

	// 3. Stale cache (mtime older than TTL) triggers a live fetch and updates to Seq=2.
	cachePath := filepath.Join(stateDir, SyncedBanListFileName)
	stale := time.Now().Add(-(DefaultBanListCacheTTL + time.Minute))
	if err := os.Chtimes(cachePath, stale, stale); err != nil {
		t.Fatal(err)
	}
	got3, err := FetchBanListFreshOrCached(context.Background(), srv.Client(), srv.URL, pub, "", stateDir, DefaultBanListCacheTTL)
	if err != nil || got3 == nil || got3.Seq != 2 {
		t.Fatalf("stale FetchBanListFreshOrCached = (%+v, %v), want live seq 2", got3, err)
	}
	if hits.Load() != 2 {
		t.Fatalf("stale cache hits = %d, want 2", hits.Load())
	}
}

func TestEffectiveFeedResolvesRedirectAndBanListURL(t *testing.T) {
	pub, priv := newKey(t)

	// Target feed serves only BanListURL (no Servers / MinServerVersion) to verify synced-servers.json persistence.
	newManifest, err := Sign(priv, Release{
		BanListURL: "v2/custom-banlist.json",
	})
	if err != nil {
		t.Fatal(err)
	}
	newSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/"+ManifestName {
			_, _ = w.Write(newManifest)
			return
		}
		http.NotFound(w, r)
	}))
	defer newSrv.Close()

	redirectManifest, err := Sign(priv, Release{FeedURL: newSrv.URL})
	if err != nil {
		t.Fatal(err)
	}
	oldSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/"+ManifestName {
			_, _ = w.Write(redirectManifest)
			return
		}
		http.NotFound(w, r)
	}))
	oldURL, oldKey := URL, Key
	URL, Key = oldSrv.URL, base64.StdEncoding.EncodeToString(pub)
	t.Cleanup(func() { oldSrv.Close(); URL, Key = oldURL, oldKey })

	stateDir := t.TempDir()
	res, err := SyncFrom(context.Background(), "v1.0.15", stateDir)
	if err != nil || res == nil {
		t.Fatalf("SyncFrom: (%+v, %v)", res, err)
	}
	if res.FeedURL != newSrv.URL || res.BanListURL != "v2/custom-banlist.json" {
		t.Fatalf("SyncFrom = (%q, %q), want (%q, v2/custom-banlist.json)", res.FeedURL, res.BanListURL, newSrv.URL)
	}

	// EffectiveFeed resolves the exact redirected feed URL and ban_list_url from disk even after oldSrv shuts down.
	oldSrv.Close()
	gotFeed, gotBanURL := EffectiveFeed(stateDir, URL)
	if gotFeed != newSrv.URL || gotBanURL != "v2/custom-banlist.json" {
		t.Fatalf("EffectiveFeed = (%q, %q), want (%q, v2/custom-banlist.json)", gotFeed, gotBanURL, newSrv.URL)
	}
}

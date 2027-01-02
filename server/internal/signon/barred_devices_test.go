// SPDX-FileCopyrightText: Copyright (C) 2026 OpenWatch Team
// SPDX-License-Identifier: LicenseRef-OpenWatch-Snapshot-1.0

package signon

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"openwatch/internal/deviceid"
	"openwatch/internal/srp"
)

func testSignals(tag string) map[int]string {
	return map[int]string{
		deviceid.BucketTPM:     "pcp:" + tag + "-tpm-0123456789abcdef",
		deviceid.BucketOS:      "mg:" + tag + "-os-1111222233334444",
		deviceid.BucketHW:      "uuid:" + tag + "-hw-aaaabbbbccccdddd",
		deviceid.BucketInstall: "inst:" + tag + "-seed-9988776655443322",
	}
}

func TestInnocentPlayersNeverWrittenToBarredDevicesJSON(t *testing.T) {
	dir := t.TempDir()
	ds, err := OpenDeviceStore(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	realmHex := ds.RealmIDHex()
	if len(realmHex) != 64 {
		t.Fatalf("RealmIDHex length = %d, want 64", len(realmHex))
	}

	aliceTokens := deviceid.ComputeLocalTokens(ds.RealmID(), testSignals("alice"))
	bobTokens := deviceid.ComputeLocalTokens(ds.RealmID(), testSignals("bob"))
	eveTokens := deviceid.ComputeLocalTokens(ds.RealmID(), testSignals("eve"))

	ds.RecordSeen("Alice", aliceTokens)
	ds.RecordSeen("Bob", bobTokens)
	ds.RecordSeen("Eve", eveTokens)

	// No one has been barred yet: barred_devices.json must not even exist on disk.
	barredPath := filepath.Join(dir, barredDevicesFileName)
	if _, err := os.Stat(barredPath); !os.IsNotExist(err) {
		t.Fatalf("barred_devices.json exists before any ban: %v", err)
	}

	// Bar only Eve.
	n, banFPs, err := ds.BarDevice("Eve", "memory tamper", "confirmed")
	if err != nil || n != 4 || len(banFPs) != 4 {
		t.Fatalf("BarDevice(Eve) = (%d, len=%d, %v), want (4, 4, nil)", n, len(banFPs), err)
	}

	raw, err := os.ReadFile(barredPath)
	if err != nil {
		t.Fatalf("reading barred_devices.json: %v", err)
	}
	text := string(raw)
	if strings.Contains(text, "Alice") || strings.Contains(text, "Bob") {
		t.Fatal("innocent player account name leaked into barred_devices.json")
	}
	for _, tok := range aliceTokens {
		if strings.Contains(text, tok) {
			t.Fatal("Alice token leaked into barred_devices.json")
		}
	}
	for _, tok := range bobTokens {
		if strings.Contains(text, tok) {
			t.Fatal("Bob token leaked into barred_devices.json")
		}
	}
	// Eve's unpeppered local tokens and raw ban fingerprints must also not appear on disk (only peppered tokens).
	for b, tok := range eveTokens {
		if strings.Contains(text, tok) {
			t.Fatalf("unpeppered Eve token for bucket %d written to barred_devices.json", b)
		}
		if strings.Contains(text, banFPs[b]) {
			t.Fatalf("unpeppered ban fingerprint for bucket %d written to barred_devices.json", b)
		}
	}

	// Reopening DeviceStore preserves realm_id, device_pepper, and barred entries.
	ds2, err := OpenDeviceStore(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	if ds2.RealmIDHex() != realmHex {
		t.Fatalf("reopened RealmIDHex = %q, want %q", ds2.RealmIDHex(), realmHex)
	}
	if matched, hard, _ := ds2.CheckDevice(eveTokens); !hard || matched != "Eve" {
		t.Fatalf("reopened CheckDevice(Eve) = (%q, %v), want (Eve, true)", matched, hard)
	}
	if matched, hard, soft := ds2.CheckDevice(aliceTokens); hard || soft || matched != "" {
		t.Fatalf("reopened CheckDevice(Alice) = (%q, %v, %v), want clean", matched, hard, soft)
	}
}

func TestDeviceMatchRulesTwoOfFourSoftFlagAndTPM(t *testing.T) {
	ds, err := OpenDeviceStore("", nil)
	if err != nil {
		t.Fatal(err)
	}
	cheater := deviceid.ComputeLocalTokens(ds.RealmID(), testSignals("cheater"))
	clean := deviceid.ComputeLocalTokens(ds.RealmID(), testSignals("innocent"))

	ds.RecordSeen("Cheater", cheater)
	if n, _, err := ds.BarDevice("Cheater", "aimbot", "confirmed"); err != nil || n != 4 {
		t.Fatalf("BarDevice = (%d, %v), want (4, nil)", n, err)
	}

	cases := []struct {
		name      string
		tokens    map[int]string
		wantHard  bool
		wantSoft  bool
		wantMatch string
	}{
		{
			name:      "all 4 buckets match",
			tokens:    cheater,
			wantHard:  true,
			wantMatch: "Cheater",
		},
		{
			name: "2 of 4 non-TPM (OS + HW) hard blocks",
			tokens: map[int]string{
				deviceid.BucketOS:      cheater[deviceid.BucketOS],
				deviceid.BucketHW:      cheater[deviceid.BucketHW],
				deviceid.BucketInstall: clean[deviceid.BucketInstall],
			},
			wantHard:  true,
			wantMatch: "Cheater",
		},
		{
			name: "2 of 4 non-TPM (HW + Install) hard blocks",
			tokens: map[int]string{
				deviceid.BucketOS:      clean[deviceid.BucketOS],
				deviceid.BucketHW:      cheater[deviceid.BucketHW],
				deviceid.BucketInstall: cheater[deviceid.BucketInstall],
			},
			wantHard:  true,
			wantMatch: "Cheater",
		},
		{
			name: "1 of 4 non-TPM (OS only) soft-flags only",
			tokens: map[int]string{
				deviceid.BucketOS:      cheater[deviceid.BucketOS],
				deviceid.BucketHW:      clean[deviceid.BucketHW],
				deviceid.BucketInstall: clean[deviceid.BucketInstall],
			},
			wantSoft:  true,
			wantMatch: "Cheater",
		},
		{
			name: "1 of 4 non-TPM (HW only) soft-flags only",
			tokens: map[int]string{
				deviceid.BucketOS:      clean[deviceid.BucketOS],
				deviceid.BucketHW:      cheater[deviceid.BucketHW],
				deviceid.BucketInstall: clean[deviceid.BucketInstall],
			},
			wantSoft:  true,
			wantMatch: "Cheater",
		},
		{
			name: "TPM alone hard blocks even if OS+HW+Install changed",
			tokens: map[int]string{
				deviceid.BucketTPM:     cheater[deviceid.BucketTPM],
				deviceid.BucketOS:      clean[deviceid.BucketOS],
				deviceid.BucketHW:      clean[deviceid.BucketHW],
				deviceid.BucketInstall: clean[deviceid.BucketInstall],
			},
			wantHard:  true,
			wantMatch: "Cheater",
		},
		{
			name:      "unrelated innocent device does not match",
			tokens:    clean,
			wantHard:  false,
			wantSoft:  false,
			wantMatch: "",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			matched, hard, soft := ds.CheckDevice(tc.tokens)
			if matched != tc.wantMatch || hard != tc.wantHard || soft != tc.wantSoft {
				t.Fatalf("CheckDevice = (%q, hard=%v, soft=%v), want (%q, hard=%v, soft=%v)",
					matched, hard, soft, tc.wantMatch, tc.wantHard, tc.wantSoft)
			}
		})
	}
}

func TestDeviceBarUnbarExpiryAndRAMLRURetention(t *testing.T) {
	clock := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	now := func() time.Time { return clock }

	dir := t.TempDir()
	ds, err := OpenDeviceStore(dir, now)
	if err != nil {
		t.Fatal(err)
	}
	cheater := deviceid.ComputeLocalTokens(ds.RealmID(), testSignals("cheater"))
	stale := deviceid.ComputeLocalTokens(ds.RealmID(), testSignals("stale"))

	ds.RecordSeen("StaleUser", stale)
	clock = clock.Add(DeviceSeenRetention + time.Minute)
	// StaleUser was seen > 7 days ago: BarDevice must bar 0 buckets.
	if n, fps, err := ds.BarDevice("StaleUser", "old", "confirmed"); err != nil || n != 0 || len(fps) != 0 {
		t.Fatalf("BarDevice(StaleUser) = (%d, %v, %v), want (0, nil, nil)", n, fps, err)
	}

	ds.RecordSeen("Cheater", cheater)
	n, _, err := ds.BarDevice("Cheater", "cheat", "confirmed")
	if err != nil || n != 4 {
		t.Fatalf("BarDevice(Cheater) = (%d, %v), want (4, nil)", n, err)
	}
	entries := ds.Entries()
	if len(entries) != 1 {
		t.Fatalf("Entries len = %d, want 1", len(entries))
	}
	entryID := entries[0].ID

	// Just before 180d expiry: still hard-blocked.
	clock = clock.Add(DeviceBarTTL - time.Hour)
	if _, hard, _ := ds.CheckDevice(cheater); !hard {
		t.Fatal("device stopped matching before 180d expiry")
	}

	// Past 180d expiry: stops matching.
	clock = clock.Add(2 * time.Hour)
	if matched, hard, soft := ds.CheckDevice(cheater); hard || soft || matched != "" {
		t.Fatalf("expired entry still matched: (%q, %v, %v)", matched, hard, soft)
	}
	if pruned, err := ds.PruneExpired(); err != nil || pruned != 1 {
		t.Fatalf("PruneExpired = (%d, %v), want (1, nil)", pruned, err)
	}

	// Re-bar and then UnbarDevice: bar is lifted cleanly and ID is recorded in RemovedIDs.
	ds.RecordSeen("Cheater", cheater)
	if n, _, err := ds.BarDevice("Cheater", "repeat", "confirmed"); err != nil || n != 4 {
		t.Fatalf("re-BarDevice = (%d, %v), want (4, nil)", n, err)
	}
	reEntryID := ds.Entries()[0].ID
	if reEntryID == entryID {
		t.Fatal("expected distinct ID for new barred entry")
	}
	removed, err := ds.UnbarDevice("Cheater")
	if err != nil || removed != 1 {
		t.Fatalf("UnbarDevice = (%d, %v), want (1, nil)", removed, err)
	}
	if matched, hard, soft := ds.CheckDevice(cheater); hard || soft || matched != "" {
		t.Fatalf("CheckDevice after UnbarDevice = (%q, %v, %v), want clean", matched, hard, soft)
	}
	if ds.Follows("Cheater") {
		t.Fatal("Cheater still followed after UnbarDevice")
	}
	remIDs := ds.RemovedIDs()
	if len(remIDs) != 1 || remIDs[0] != reEntryID {
		t.Fatalf("RemovedIDs = %v, want [%s]", remIDs, reEntryID)
	}
}

func TestIntegrityDisclosureOptionalAutoBanAndDeviceTokensDigest(t *testing.T) {
	base := &IntegrityDisclosure{
		Version:       IntegrityDisclosureVersion,
		Mode:          "enforce",
		Scope:         IntegrityScope{Modules: true, FileCompare: true, MemoryChecks: true, Attestation: true},
		RetentionDays: 30,
	}
	baseDigest := base.ComputeDigest()

	withAutoBan := *base
	withAutoBan.Scope.AutoBan = true
	if withAutoBan.ComputeDigest() == baseDigest {
		t.Fatal("enabling AutoBan did not change disclosure digest")
	}
	withAutoBan.Digest = withAutoBan.ComputeDigest()
	if err := withAutoBan.Validate(); err != nil {
		t.Fatalf("Validate(withAutoBan): %v", err)
	}

	withDevTokens := *base
	withDevTokens.Scope.DeviceTokens = true
	if withDevTokens.ComputeDigest() == baseDigest {
		t.Fatal("enabling DeviceTokens did not change disclosure digest")
	}
	withDevTokens.Digest = withDevTokens.ComputeDigest()
	if err := withDevTokens.Validate(); err != nil {
		t.Fatalf("Validate(withDevTokens): %v", err)
	}
}

func TestServerDeviceBarringEndToEndAndLegacyCompat(t *testing.T) {
	u := &testSignUps{made: map[string]srp.Verifier{}}
	for _, name := range []string{"Cheater", "Alt", "Alt2", "SoftAlt", "LegacyPlayer"} {
		v, err := srp.NewVerifier(rand.Reader, name, []byte("hunter2"), srp.AbsoluteMinIterations)
		if err != nil {
			t.Fatal(err)
		}
		u.made[name] = v
	}

	var banned atomic.Value
	banned.Store("")

	var hookMu sync.Mutex
	var blocks, flags []string

	stateDir := t.TempDir()
	disc := &IntegrityDisclosure{
		Version: IntegrityDisclosureVersion,
		Mode:    "enforce",
		Scope: IntegrityScope{
			Modules:      true,
			MemoryChecks: true,
			Attestation:  true,
			AutoBan:      true,
			DeviceTokens: true,
		},
		RetentionDays: 30,
	}
	disc.Digest = disc.ComputeDigest()

	srv, err := NewServer(Config{
		Records: u,
		Welcome: func(string, string) Welcome {
			return Welcome{Lobby: "192.0.2.1:13724", Game: "192.0.2.1:13730", Name: "devbar-test"}
		},
		Channel:        func(_ string, ch *Channel) { _, _ = io.Copy(ch, ch) },
		Integrity:      disc,
		Banned:         func(name string) bool { return name == banned.Load() },
		DeviceStateDir: stateDir,
		OnDeviceBlock: func(account, matched, _, _ string) {
			hookMu.Lock()
			blocks = append(blocks, account+"->"+matched)
			hookMu.Unlock()
		},
		OnDeviceFlag: func(account, matched, _, _ string) {
			hookMu.Lock()
			flags = append(flags, account+"->"+matched)
			hookMu.Unlock()
		},
		FailuresToLock:   100,
		StartsPerSource:  100,
		StartsPerAccount: 100,
	})
	if err != nil {
		t.Fatal(err)
	}

	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	served := make(chan error, 1)
	go func() { served <- srv.Serve(ctx, l) }()
	defer func() { cancel(); <-served }()

	addr := l.Addr().String()
	signIn := func(name string) *Session {
		t.Helper()
		sess, err := SignIn(ctx, addr, name, []byte("hunter2"), WithSRP(srp.WithMinIterations(srp.AbsoluteMinIterations)))
		if err != nil {
			t.Fatalf("SignIn(%s): %v", name, err)
		}
		return sess
	}

	cheaterSignals := testSignals("cheater-pc")
	cleanSignals := testSignals("clean-pc")

	// Cheater signs in and submits consent with device tokens.
	chSess := signIn("Cheater")
	if chSess.Welcome.RealmID != srv.RealmID() || len(chSess.Welcome.LoginNonce) != 64 {
		t.Fatalf("Welcome missing realm/nonce: realm=%q nonce=%q", chSess.Welcome.RealmID, chSess.Welcome.LoginNonce)
	}
	c1 := IntegrityConsent{Digest: disc.Digest}
	chSess.AttachDeviceIdentity(&c1, cheaterSignals)
	if len(c1.DeviceTokens) != 4 {
		t.Fatalf("AttachDeviceIdentity populated %d tokens, want 4", len(c1.DeviceTokens))
	}
	if err := chSess.SendIntegrityConsent(ctx, c1); err != nil {
		t.Fatalf("Cheater consent: %v", err)
	}
	if err := echo(t, chSess); err != nil {
		t.Fatalf("Cheater channel before ban: %v", err)
	}

	// Alt on the same PC signs in before ban and opens a channel cleanly.
	altSess := signIn("Alt")
	cAlt := IntegrityConsent{Digest: disc.Digest}
	altSess.AttachDeviceIdentity(&cAlt, cheaterSignals)
	if err := altSess.SendIntegrityConsent(ctx, cAlt); err != nil {
		t.Fatalf("Alt consent: %v", err)
	}
	if err := echo(t, altSess); err != nil {
		t.Fatalf("Alt channel before ban: %v", err)
	}

	// Ban Cheater and bar their device.
	banned.Store("Cheater")
	n, banFPs, err := srv.BarDevice("Cheater", "memory hack", "confirmed")
	if err != nil || n != 4 || len(banFPs) != 4 {
		t.Fatalf("srv.BarDevice = (%d, len=%d, %v), want (4, 4, nil)", n, len(banFPs), err)
	}
	// Verify returned ban_fp matches ComputeBanFingerprint(localToken).
	realmBytes, _ := hex.DecodeString(srv.RealmID())
	wantTokens := deviceid.ComputeLocalTokens(realmBytes, cheaterSignals)
	for b, tok := range wantTokens {
		if banFPs[b] != deviceid.ComputeBanFingerprint(tok) {
			t.Fatalf("banFP[%d] mismatch", b)
		}
	}

	// Existing Alt session must now be refused on channel open (closed after session proof).
	if err := echo(t, altSess); err == nil || (!errors.Is(err, ErrChannelRefused) && !closedByPeer(err)) {
		t.Fatalf("Alt channel after device bar: %v, want channel refusal/close", err)
	}

	// Fresh Alt2 on same PC (matching 2 non-TPM buckets: OS + HW) must be hard-blocked.
	alt2Sess := signIn("Alt2")
	cAlt2 := IntegrityConsent{Digest: disc.Digest}
	alt2Sess.AttachDeviceIdentity(&cAlt2, map[int]string{
		deviceid.BucketOS:      cheaterSignals[deviceid.BucketOS],
		deviceid.BucketHW:      cheaterSignals[deviceid.BucketHW],
		deviceid.BucketInstall: cleanSignals[deviceid.BucketInstall],
	})
	if err := alt2Sess.SendIntegrityConsent(ctx, cAlt2); err != nil {
		t.Fatalf("Alt2 consent: %v", err)
	}
	if err := echo(t, alt2Sess); err == nil || (!errors.Is(err, ErrChannelRefused) && !closedByPeer(err)) {
		t.Fatalf("Alt2 channel on barred device: %v, want channel refusal/close", err)
	}
	// Replaying consumed index 0 must be refused immediately before handshake (H4).
	alt2Sess.next.Store(0)
	if err := echo(t, alt2Sess); !errors.Is(err, ErrChannelRefused) {
		t.Fatalf("Alt2 replayed index=0 after device bar: %v, want ErrChannelRefused", err)
	}
	alt2Sess.next.Store(1)

	// SoftAlt matching only 1 non-TPM bucket is soft-flagged but still allowed to play.
	softSess := signIn("SoftAlt")
	cSoft := IntegrityConsent{Digest: disc.Digest}
	softSess.AttachDeviceIdentity(&cSoft, map[int]string{
		deviceid.BucketOS:      cheaterSignals[deviceid.BucketOS],
		deviceid.BucketHW:      cleanSignals[deviceid.BucketHW],
		deviceid.BucketInstall: cleanSignals[deviceid.BucketInstall],
	})
	if err := softSess.SendIntegrityConsent(ctx, cSoft); err != nil {
		t.Fatalf("SoftAlt consent: %v", err)
	}
	if err := echo(t, softSess); err != nil {
		t.Fatalf("SoftAlt channel should not be hard-blocked: %v", err)
	}

	// Banned account itself still opens channels to reach the game's banned screen.
	chSess2 := signIn("Cheater")
	cCh2 := IntegrityConsent{Digest: disc.Digest}
	chSess2.AttachDeviceIdentity(&cCh2, cheaterSignals)
	if err := chSess2.SendIntegrityConsent(ctx, cCh2); err != nil {
		t.Fatalf("Cheater re-consent: %v", err)
	}
	if err := echo(t, chSess2); err != nil {
		t.Fatalf("banned Cheater own channel should reach ban screen: %v", err)
	}

	// Legacy v1.0.15 launcher (consent without DeviceTokens/PeerProofs) still works cleanly.
	legacySess := signIn("LegacyPlayer")
	if err := legacySess.SendIntegrityConsent(ctx, IntegrityConsent{Digest: disc.Digest}); err != nil {
		t.Fatalf("LegacyPlayer consent: %v", err)
	}
	if err := echo(t, legacySess); err != nil {
		t.Fatalf("LegacyPlayer channel: %v", err)
	}

	hookMu.Lock()
	if len(blocks) == 0 || blocks[0] != "Alt2->Cheater" {
		t.Fatalf("OnDeviceBlock calls = %v, want Alt2->Cheater", blocks)
	}
	if len(flags) == 0 || flags[0] != "SoftAlt->Cheater" {
		t.Fatalf("OnDeviceFlag calls = %v, want SoftAlt->Cheater", flags)
	}
	hookMu.Unlock()

	// Unbarring Cheater immediately restores Alt2's ability to open channels.
	if rem, err := srv.UnbarDevice("Cheater"); err != nil || rem != 1 {
		t.Fatalf("UnbarDevice = (%d, %v), want (1, nil)", rem, err)
	}
	if err := echo(t, alt2Sess); err != nil {
		t.Fatalf("Alt2 channel after UnbarDevice: %v", err)
	}

	// Confirm innocent players were never written to barred_devices.json.
	raw, err := os.ReadFile(filepath.Join(stateDir, barredDevicesFileName))
	if err != nil {
		t.Fatal(err)
	}
	for _, innocent := range []string{"Alt", "Alt2", "SoftAlt", "LegacyPlayer"} {
		if strings.Contains(string(raw), innocent) {
			t.Fatalf("innocent account %q appeared in barred_devices.json", innocent)
		}
	}
}

func TestDeviceStoreCaseInsensitiveAccountConsistency(t *testing.T) {
	dir := t.TempDir()
	ds, err := OpenDeviceStore(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	toks := deviceid.ComputeLocalTokens(ds.RealmID(), testSignals("alice-case"))

	ds.RecordSeen("AlIcE", toks)
	n, fps, err := ds.BarDevice("alice", "tamper", "A")
	if err != nil || n != 4 || len(fps) != 4 {
		t.Fatalf("BarDevice(alice) after RecordSeen(AlIcE) = (%d, len=%d, %v), want (4, 4, nil)", n, len(fps), err)
	}
	if !ds.Follows("ALICE") || !ds.Follows("AlIcE") {
		t.Fatal("Follows did not match case variants of barred account")
	}
	if _, hard, _ := ds.CheckDevice(toks); !hard {
		t.Fatal("CheckDevice did not hard-block barred device")
	}
	// Refreshing with a different case variant must update in place rather than duplicate.
	if n2, _, err := ds.BarDeviceTokens("ALICE", "tamper", "A", toks); err != nil || n2 != 0 {
		t.Fatalf("BarDeviceTokens(ALICE) duplicate = (%d, %v), want (0, nil)", n2, err)
	}
	if len(ds.Entries()) != 1 {
		t.Fatalf("expected 1 deduplicated barred entry, got %d", len(ds.Entries()))
	}
	rem, err := ds.UnbarDevice("ALICE")
	if err != nil || rem != 1 {
		t.Fatalf("UnbarDevice(ALICE) = (%d, %v), want (1, nil)", rem, err)
	}
	if ds.Follows("alice") || ds.Follows("ALICE") {
		t.Fatal("account still followed after UnbarDevice(ALICE)")
	}
	if matched, hard, soft := ds.CheckDevice(toks); hard || soft || matched != "" {
		t.Fatalf("CheckDevice after UnbarDevice(ALICE) = (%q, %v, %v), want clean", matched, hard, soft)
	}
}

func TestOpenDeviceStorePrunesExpiredOnLoad(t *testing.T) {
	clock := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	now := func() time.Time { return clock }
	dir := t.TempDir()

	ds, err := OpenDeviceStore(dir, now)
	if err != nil {
		t.Fatal(err)
	}
	toks := deviceid.ComputeLocalTokens(ds.RealmID(), testSignals("expired-cheater"))
	ds.RecordSeen("ExpiredCheater", toks)
	if n, _, err := ds.BarDevice("ExpiredCheater", "cheat", "A"); err != nil || n != 4 {
		t.Fatalf("BarDevice = (%d, %v)", n, err)
	}

	// Advance past 180-day TTL and reopen: OpenDeviceStore must prune expired entries from disk.
	clock = clock.Add(DeviceBarTTL + time.Hour)
	ds2, err := OpenDeviceStore(dir, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(ds2.Entries()) != 0 {
		t.Fatalf("reopened store still has %d entries after expiry", len(ds2.Entries()))
	}
	raw, err := os.ReadFile(filepath.Join(dir, barredDevicesFileName))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "ExpiredCheater") {
		t.Fatalf("OpenDeviceStore did not prune expired entry from disk: %s", raw)
	}
}

func TestKeepRestorePreservesDeviceIdentityAndBarringAcrossRestart(t *testing.T) {
	u := &testSignUps{made: map[string]srp.Verifier{}}
	for _, name := range []string{"Cheater", "Alt"} {
		v, err := srp.NewVerifier(rand.Reader, name, []byte("hunter2"), srp.AbsoluteMinIterations)
		if err != nil {
			t.Fatal(err)
		}
		u.made[name] = v
	}
	disc := &IntegrityDisclosure{
		Version:       IntegrityDisclosureVersion,
		Mode:          "enforce",
		Scope:         IntegrityScope{Modules: true, DeviceTokens: true},
		RetentionDays: 30,
	}
	disc.Digest = disc.ComputeDigest()
	stateDir := t.TempDir()
	keptPath := filepath.Join(t.TempDir(), "signon_sessions.json")

	startSrv := func(addr string) (*Server, string, func()) {
		srv, err := NewServer(Config{
			Records: u,
			Welcome: func(string, string) Welcome {
				return Welcome{Lobby: "192.0.2.1:13724", Game: "192.0.2.1:13730", Name: "keep-dev-test"}
			},
			Channel:          func(_ string, ch *Channel) { _, _ = io.Copy(ch, ch) },
			Integrity:        disc,
			DeviceStateDir:   stateDir,
			FailuresToLock:   100,
			StartsPerSource:  100,
			StartsPerAccount: 100,
		})
		if err != nil {
			t.Fatal(err)
		}
		if addr == "" {
			addr = "127.0.0.1:0"
		}
		var l net.Listener
		for range 50 {
			if l, err = net.Listen("tcp4", addr); err == nil {
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		go func() { done <- srv.Serve(ctx, l) }()
		return srv, l.Addr().String(), func() { cancel(); <-done }
	}

	srv1, addr, stop1 := startSrv("")
	ctx := context.Background()
	sharedSignals := testSignals("restart-pc")

	chSess, err := SignIn(ctx, addr, "Cheater", []byte("hunter2"), WithSRP(srp.WithMinIterations(srp.AbsoluteMinIterations)))
	if err != nil {
		t.Fatal(err)
	}
	cCh := IntegrityConsent{Digest: disc.Digest}
	chSess.AttachDeviceIdentity(&cCh, sharedSignals)
	if err := chSess.SendIntegrityConsent(ctx, cCh); err != nil {
		t.Fatal(err)
	}

	altSess, err := SignIn(ctx, addr, "Alt", []byte("hunter2"), WithSRP(srp.WithMinIterations(srp.AbsoluteMinIterations)))
	if err != nil {
		t.Fatal(err)
	}
	cAlt := IntegrityConsent{Digest: disc.Digest}
	altSess.AttachDeviceIdentity(&cAlt, sharedSignals)
	if err := altSess.SendIntegrityConsent(ctx, cAlt); err != nil {
		t.Fatal(err)
	}
	if err := echo(t, altSess); err != nil {
		t.Fatalf("Alt before restart: %v", err)
	}

	// Stop server 1 and keep live sessions (before Cheater is banned).
	stop1()
	if n, err := srv1.Keep(keptPath); err != nil || n != 2 {
		t.Fatalf("Keep = (%d, %v), want (2, nil)", n, err)
	}

	// Restart server 2 and restore kept sessions: Restore must repopulate DeviceStore.seen and session deviceTokens.
	srv2, _, stop2 := startSrv(addr)
	defer stop2()
	if n, err := srv2.Restore(keptPath); err != nil || n != 2 {
		t.Fatalf("Restore = (%d, %v), want (2, nil)", n, err)
	}

	// Bar Cheater AFTER restart without Cheater signing in again: restored seen tokens must bar the device!
	if n, _, err := srv2.BarDevice("Cheater", "post-restart ban", "A"); err != nil || n != 4 {
		t.Fatalf("BarDevice after Restore = (%d, %v), want (4, nil)", n, err)
	}

	// Restored Alt session on the same device must now be blocked!
	if err := echo(t, altSess); err == nil || (!errors.Is(err, ErrChannelRefused) && !closedByPeer(err)) {
		t.Fatalf("restored Alt channel after post-restart device bar: %v, want refusal/close", err)
	}
}

func TestRequireDeviceTokensRefusesMissingTokensAndBlockFeedProofs(t *testing.T) {
	u := &testSignUps{made: map[string]srp.Verifier{}}
	v, err := srp.NewVerifier(rand.Reader, "Player", []byte("hunter2"), srp.AbsoluteMinIterations)
	if err != nil {
		t.Fatal(err)
	}
	u.made["Player"] = v

	disc := &IntegrityDisclosure{
		Version:       IntegrityDisclosureVersion,
		Mode:          "enforce",
		Scope:         IntegrityScope{Modules: true, DeviceTokens: true},
		RetentionDays: 30,
	}
	disc.Digest = disc.ComputeDigest()

	srv, err := NewServer(Config{
		Records: u,
		Welcome: func(string, string) Welcome {
			return Welcome{Lobby: "192.0.2.1:13724", Game: "192.0.2.1:13730", Name: "req-dev-test"}
		},
		Channel:             func(_ string, ch *Channel) { _, _ = io.Copy(ch, ch) },
		Integrity:           disc,
		DeviceStateDir:      t.TempDir(),
		RequireDeviceTokens: true,
		FailuresToLock:      100,
		StartsPerSource:     100,
		StartsPerAccount:    100,
	})
	if err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- srv.Serve(ctx, l) }()
	defer func() { cancel(); <-done }()

	sess, err := SignIn(ctx, l.Addr().String(), "Player", []byte("hunter2"), WithSRP(srp.WithMinIterations(srp.AbsoluteMinIterations)))
	if err != nil {
		t.Fatal(err)
	}
	// Empty DeviceTokens must be refused when RequireDeviceTokens is true.
	if err := sess.SendIntegrityConsent(ctx, IntegrityConsent{Digest: disc.Digest}); !errors.Is(err, ErrIntegrityConsentRefused) {
		t.Fatalf("empty DeviceTokens with RequireDeviceTokens: %v, want ErrIntegrityConsentRefused", err)
	}
	// Valid DeviceTokens succeeds.
	c := IntegrityConsent{Digest: disc.Digest}
	sess.AttachDeviceIdentity(&c, testSignals("valid-pc"))
	if err := sess.SendIntegrityConsent(ctx, c); err != nil {
		t.Fatalf("valid DeviceTokens with RequireDeviceTokens: %v", err)
	}
	if err := echo(t, sess); err != nil {
		t.Fatalf("channel after valid device tokens: %v", err)
	}
}

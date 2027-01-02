// SPDX-FileCopyrightText: Copyright (C) 2026 OpenWatch Team
// SPDX-License-Identifier: LicenseRef-OpenWatch-Snapshot-1.0

package signon

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"openwatch/internal/deviceid"
	"openwatch/internal/srp"
)

func makePeerBanFeed(t *testing.T, priv ed25519.PrivateKey, publisher string, realmBytes []byte, seq uint64, signals map[int]string, expiresAt time.Time) []byte {
	t.Helper()
	localTokens := deviceid.ComputeLocalTokens(realmBytes, signals)
	buckets := make(map[int]string, len(localTokens))
	for b, tok := range localTokens {
		buckets[b] = deviceid.ComputeBanFingerprint(tok)
	}
	feed := BanFeed{
		Publisher: publisher,
		RealmID:   hex.EncodeToString(realmBytes),
		Seq:       seq,
		UpdatedAt: time.Now().UTC(),
		Entries: []BanFeedEntry{
			{
				ID:        "ban-001",
				Buckets:   buckets,
				Reason:    "confirmed cheat",
				Tier:      "confirmed",
				ExpiresAt: expiresAt,
			},
		},
	}
	signed, err := SignBanFeed(priv, feed)
	if err != nil {
		t.Fatalf("SignBanFeed: %v", err)
	}
	return signed
}

func TestSignVerifyBanFeedAndTamperRejection(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	otherPub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	peerRealm := make([]byte, 32)
	if _, err := rand.Read(peerRealm); err != nil {
		t.Fatal(err)
	}

	signed := makePeerBanFeed(t, priv, "CommunityA", peerRealm, 1, testSignals("cheater"), time.Now().Add(24*time.Hour))

	got, err := VerifyBanFeed(pub, signed)
	if err != nil {
		t.Fatalf("VerifyBanFeed valid feed: %v", err)
	}
	if got.Publisher != "CommunityA" || got.RealmID != hex.EncodeToString(peerRealm) || got.Seq != 1 || len(got.Entries) != 1 {
		t.Fatalf("unexpected verified feed: %+v", got)
	}

	// Wrong public key fails.
	if _, err := VerifyBanFeed(otherPub, signed); err == nil {
		t.Fatal("VerifyBanFeed accepted feed signed by a different key")
	}

	// Tampered payload fails.
	tampered := append([]byte(nil), signed...)
	tampered[len(tampered)/3] ^= 0x01
	if _, err := VerifyBanFeed(pub, tampered); err == nil {
		t.Fatal("VerifyBanFeed accepted tampered envelope")
	}

	// ParseBanFeedPublicKey supports both base64 and hex.
	if parsed, err := ParseBanFeedPublicKey(base64.StdEncoding.EncodeToString(pub)); err != nil || !parsed.Equal(pub) {
		t.Fatalf("ParseBanFeedPublicKey(base64) = %v, %v", parsed, err)
	}
	if parsed, err := ParseBanFeedPublicKey(hex.EncodeToString(pub)); err != nil || !parsed.Equal(pub) {
		t.Fatalf("ParseBanFeedPublicKey(hex) = %v, %v", parsed, err)
	}
}

func TestBanFeedPeerProofsMatchingExpiryRollbackAndUnlinkability(t *testing.T) {
	pubBlock, privBlock, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pubFlag, privFlag, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	realmBlock := make([]byte, 32)
	realmFlag := make([]byte, 32)
	if _, err := rand.Read(realmBlock); err != nil {
		t.Fatal(err)
	}
	if _, err := rand.Read(realmFlag); err != nil {
		t.Fatal(err)
	}
	realmBlockHex := hex.EncodeToString(realmBlock)
	realmFlagHex := hex.EncodeToString(realmFlag)

	clock := time.Date(2026, 7, 1, 12, 0, 0, 0, time.UTC)
	now := func() time.Time { return clock }

	cheaterSig := testSignals("peer-cheater")
	innocentSig := testSignals("innocent-player")

	store, err := NewBanFeedStore(nil, WithFeedNow(now))
	if err != nil {
		t.Fatal(err)
	}
	specBlock := FeedSpec{PubKey: pubBlock, Mode: FeedModeBlock}
	specFlag := FeedSpec{PubKey: pubFlag, Mode: FeedModeFlag}

	rawBlockV2 := makePeerBanFeed(t, privBlock, "TrustedLeague", realmBlock, 2, cheaterSig, clock.Add(30*24*time.Hour))
	if _, err := store.LoadSignedFeed(specBlock, rawBlockV2); err != nil {
		t.Fatalf("LoadSignedFeed(block v2): %v", err)
	}
	// Rollback to Seq 1 must be rejected.
	rawBlockV1 := makePeerBanFeed(t, privBlock, "TrustedLeague", realmBlock, 1, cheaterSig, clock.Add(30*24*time.Hour))
	if _, err := store.LoadSignedFeed(specBlock, rawBlockV1); err == nil {
		t.Fatal("expected rollback rejection for seq 1 < seq 2")
	}

	rawFlag := makePeerBanFeed(t, privFlag, "Watchlist", realmFlag, 1, cheaterSig, clock.Add(30*24*time.Hour))
	if _, err := store.LoadSignedFeed(specFlag, rawFlag); err != nil {
		t.Fatalf("LoadSignedFeed(flag): %v", err)
	}

	realms := store.PeerRealms()
	if len(realms) != 2 {
		t.Fatalf("PeerRealms = %v, want 2 realms", realms)
	}

	nonce1 := make([]byte, 32)
	nonce2 := make([]byte, 32)
	if _, err := rand.Read(nonce1); err != nil {
		t.Fatal(err)
	}
	if _, err := rand.Read(nonce2); err != nil {
		t.Fatal(err)
	}

	// Flag-only match returns hit with block=false.
	flagOnlyProofs := deviceid.ComputePeerProofs(nonce1, map[string][]byte{realmFlagHex: realmFlag}, cheaterSig)
	if hit, block := store.CheckPeerProofs(nonce1, flagOnlyProofs); hit == nil || block || hit.Publisher != "Watchlist" {
		t.Fatalf("flag-only match = (%+v, block=%v), want (Watchlist, false)", hit, block)
	}

	// When both flag and block feeds match, block takes precedence.
	bothProofs := deviceid.ComputePeerProofs(nonce1, map[string][]byte{
		realmFlagHex:  realmFlag,
		realmBlockHex: realmBlock,
	}, cheaterSig)
	if hit, block := store.CheckPeerProofs(nonce1, bothProofs); hit == nil || !block || hit.Publisher != "TrustedLeague" {
		t.Fatalf("block+flag match = (%+v, block=%v), want (TrustedLeague, true)", hit, block)
	}

	// TPM-only match blocks; 1 non-TPM bucket alone does NOT match federated feed.
	tpmOnlyProofs := deviceid.ComputePeerProofs(nonce1, map[string][]byte{realmBlockHex: realmBlock}, map[int]string{
		deviceid.BucketTPM: cheaterSig[deviceid.BucketTPM],
		deviceid.BucketOS:  innocentSig[deviceid.BucketOS],
	})
	if hit, block := store.CheckPeerProofs(nonce1, tpmOnlyProofs); hit == nil || !block || !hit.TPMMatch {
		t.Fatalf("TPM-only peer match = (%+v, block=%v), want block with TPMMatch", hit, block)
	}
	singleNonTPMProofs := deviceid.ComputePeerProofs(nonce1, map[string][]byte{realmBlockHex: realmBlock}, map[int]string{
		deviceid.BucketOS:      cheaterSig[deviceid.BucketOS],
		deviceid.BucketHW:      innocentSig[deviceid.BucketHW],
		deviceid.BucketInstall: innocentSig[deviceid.BucketInstall],
	})
	if hit, block := store.CheckPeerProofs(nonce1, singleNonTPMProofs); hit != nil || block {
		t.Fatalf("1-of-4 non-TPM peer proof should not match: (%+v, %v)", hit, block)
	}

	// Innocent player proofs across two logins must be uncorrelatable and non-matching.
	innocentP1 := deviceid.ComputePeerProofs(nonce1, map[string][]byte{realmBlockHex: realmBlock}, innocentSig)
	innocentP2 := deviceid.ComputePeerProofs(nonce2, map[string][]byte{realmBlockHex: realmBlock}, innocentSig)
	for b := 0; b < deviceid.NumBuckets; b++ {
		if innocentP1[realmBlockHex][b] == innocentP2[realmBlockHex][b] {
			t.Fatalf("innocent peer proof bucket %d identical across two logins!", b)
		}
	}
	if hit, block := store.CheckPeerProofs(nonce1, innocentP1); hit != nil || block {
		t.Fatalf("innocentP1 matched ban feed: (%+v, %v)", hit, block)
	}
	if hit, block := store.CheckPeerProofs(nonce2, innocentP2); hit != nil || block {
		t.Fatalf("innocentP2 matched ban feed: (%+v, %v)", hit, block)
	}

	// Past ExpiresAt: stops matching.
	clock = clock.Add(31 * 24 * time.Hour)
	if hit, block := store.CheckPeerProofs(nonce1, bothProofs); hit != nil || block {
		t.Fatalf("expired feed entry still matched: (%+v, %v)", hit, block)
	}
}

func TestBanFeedHTTPPollingAndServerEnforcement(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	peerRealm := make([]byte, 32)
	if _, err := rand.Read(peerRealm); err != nil {
		t.Fatal(err)
	}
	peerRealmHex := hex.EncodeToString(peerRealm)
	cheaterSig := testSignals("federated-cheater")
	innocentSig := testSignals("clean-player")

	signedFeed := makePeerBanFeed(t, priv, "AllianceNet", peerRealm, 1, cheaterSig, time.Now().Add(24*time.Hour))
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(signedFeed)
	}))
	defer ts.Close()

	feedStore, err := NewBanFeedStore(
		[]FeedSpec{{URL: ts.URL + "/bans.json", PubKey: pub, Mode: FeedModeBlock}},
		WithFeedHTTPClient(ts.Client()),
		WithFeedPollInterval(25*time.Millisecond),
	)
	if err != nil {
		t.Fatal(err)
	}
	pollCtx, pollCancel := context.WithCancel(context.Background())
	feedStore.Start(pollCtx)
	defer func() {
		pollCancel()
		feedStore.Wait()
	}()

	deadline := time.Now().Add(5 * time.Second)
	for feedStore.FeedCount() == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if feedStore.FeedCount() != 1 {
		t.Fatal("BanFeedStore.Start did not poll feed in time")
	}

	// Wire BanFeedStore into a live signon.Server.
	u := &testSignUps{made: map[string]srp.Verifier{}}
	for _, name := range []string{"PeerCheaterAlt", "Innocent"} {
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

	var blockMu sync.Mutex
	var blockReasons []string
	srv, err := NewServer(Config{
		Records: u,
		Welcome: func(string, string) Welcome {
			return Welcome{Lobby: "192.0.2.1:13724", Game: "192.0.2.1:13730", Name: "fed-test"}
		},
		Channel:        func(_ string, ch *Channel) { _, _ = io.Copy(ch, ch) },
		Integrity:      disc,
		DeviceStateDir: t.TempDir(),
		BanFeeds:       feedStore,
		OnDeviceBlock: func(account, _, _, reason string) {
			blockMu.Lock()
			blockReasons = append(blockReasons, account+":"+reason)
			blockMu.Unlock()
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
	srvCtx, srvCancel := context.WithCancel(context.Background())
	served := make(chan error, 1)
	go func() { served <- srv.Serve(srvCtx, l) }()
	defer func() { srvCancel(); <-served }()

	addr := l.Addr().String()
	signIn := func(name string) *Session {
		t.Helper()
		sess, err := SignIn(srvCtx, addr, name, []byte("hunter2"), WithSRP(srp.WithMinIterations(srp.AbsoluteMinIterations)))
		if err != nil {
			t.Fatalf("SignIn(%s): %v", name, err)
		}
		return sess
	}

	// PeerCheaterAlt signs in on the federated cheater's machine: Welcome advertises PeerRealms + LoginNonce.
	badSess := signIn("PeerCheaterAlt")
	if len(badSess.Welcome.PeerRealms) != 1 || badSess.Welcome.PeerRealms[0] != peerRealmHex {
		t.Fatalf("Welcome.PeerRealms = %v, want [%s]", badSess.Welcome.PeerRealms, peerRealmHex)
	}
	cBad := IntegrityConsent{Digest: disc.Digest}
	badSess.AttachDeviceIdentity(&cBad, cheaterSig)
	if len(cBad.PeerProofs[peerRealmHex]) != 4 {
		t.Fatalf("PeerProofs missing for peer realm: %+v", cBad.PeerProofs)
	}
	if err := badSess.SendIntegrityConsent(srvCtx, cBad); err != nil {
		t.Fatalf("PeerCheaterAlt consent: %v", err)
	}
	if err := echo(t, badSess); err == nil || (!errors.Is(err, ErrChannelRefused) && !closedByPeer(err)) {
		t.Fatalf("PeerCheaterAlt channel: %v, want refusal/close", err)
	}

	blockMu.Lock()
	if len(blockReasons) == 0 {
		t.Fatal("expected OnDeviceBlock callback for federated ban hit")
	}
	blockMu.Unlock()

	// Innocent player signs in twice: distinct LoginNonces -> uncorrelatable PeerProofs, both allowed!
	in1 := signIn("Innocent")
	in2 := signIn("Innocent")
	if in1.Welcome.LoginNonce == "" || in1.Welcome.LoginNonce == in2.Welcome.LoginNonce {
		t.Fatalf("expected distinct non-empty LoginNonces: %q vs %q", in1.Welcome.LoginNonce, in2.Welcome.LoginNonce)
	}
	cIn1 := IntegrityConsent{Digest: disc.Digest}
	cIn2 := IntegrityConsent{Digest: disc.Digest}
	in1.AttachDeviceIdentity(&cIn1, innocentSig)
	in2.AttachDeviceIdentity(&cIn2, innocentSig)
	if cIn1.PeerProofs[peerRealmHex][deviceid.BucketOS] == cIn2.PeerProofs[peerRealmHex][deviceid.BucketOS] {
		t.Fatal("innocent peer proofs correlated across two server logins")
	}
	if err := in1.SendIntegrityConsent(srvCtx, cIn1); err != nil {
		t.Fatalf("Innocent consent 1: %v", err)
	}
	if err := echo(t, in1); err != nil {
		t.Fatalf("Innocent channel 1: %v", err)
	}
	if err := in2.SendIntegrityConsent(srvCtx, cIn2); err != nil {
		t.Fatalf("Innocent consent 2: %v", err)
	}
	if err := echo(t, in2); err != nil {
		t.Fatalf("Innocent channel 2: %v", err)
	}
}

func TestBanFeedGenerationCachesPeerProofsAndRequireBlockFeedProofs(t *testing.T) {
	pubBlock, privBlock, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pubFlag, privFlag, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	realmBlock := make([]byte, 32)
	realmFlag := make([]byte, 32)
	if _, err := rand.Read(realmBlock); err != nil {
		t.Fatal(err)
	}
	if _, err := rand.Read(realmFlag); err != nil {
		t.Fatal(err)
	}
	realmBlockHex := hex.EncodeToString(realmBlock)

	store, err := NewBanFeedStore(nil)
	if err != nil {
		t.Fatal(err)
	}
	gen0 := store.Generation()
	if gen0 == 0 {
		t.Fatal("initial Generation() must be non-zero")
	}

	specBlock := FeedSpec{PubKey: pubBlock, Mode: FeedModeBlock}
	specFlag := FeedSpec{PubKey: pubFlag, Mode: FeedModeFlag}

	otherCheater := testSignals("other-cheater")
	playerSig := testSignals("player-pc")

	// Load initial block feed (does NOT ban playerSig yet) + flag feed.
	rawBlock1 := makePeerBanFeed(t, privBlock, "LeagueBlock", realmBlock, 1, otherCheater, time.Now().Add(24*time.Hour))
	if _, err := store.LoadSignedFeed(specBlock, rawBlock1); err != nil {
		t.Fatal(err)
	}
	gen1 := store.Generation()
	if gen1 <= gen0 {
		t.Fatalf("Generation did not increment on LoadSignedFeed: %d -> %d", gen0, gen1)
	}
	rawFlag := makePeerBanFeed(t, privFlag, "LeagueFlag", realmFlag, 1, otherCheater, time.Now().Add(24*time.Hour))
	if _, err := store.LoadSignedFeed(specFlag, rawFlag); err != nil {
		t.Fatal(err)
	}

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
			return Welcome{Lobby: "192.0.2.1:13724", Game: "192.0.2.1:13730", Name: "gen-cache-test"}
		},
		Channel:             func(_ string, ch *Channel) { _, _ = io.Copy(ch, ch) },
		Integrity:           disc,
		DeviceStateDir:      t.TempDir(),
		BanFeeds:            store,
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

	// With RequireDeviceTokens=true, sending DeviceTokens without block-feed PeerProofs must be refused.
	cNoProofs := IntegrityConsent{Digest: disc.Digest}
	sess.AttachDeviceIdentity(&cNoProofs, playerSig)
	cNoProofs.PeerProofs = nil
	if err := sess.SendIntegrityConsent(ctx, cNoProofs); !errors.Is(err, ErrIntegrityConsentRefused) {
		t.Fatalf("missing block-feed peer proofs: %v, want ErrIntegrityConsentRefused", err)
	}

	// Sending DeviceTokens + block-feed PeerProofs (even omitting flag-only feed) must succeed.
	cBlockOnly := IntegrityConsent{Digest: disc.Digest}
	sess.AttachDeviceIdentity(&cBlockOnly, playerSig)
	cBlockOnly.PeerProofs = map[string]map[int]string{realmBlockHex: cBlockOnly.PeerProofs[realmBlockHex]}
	beforeConsent := store.peerCheckCalls.Load()
	if err := sess.SendIntegrityConsent(ctx, cBlockOnly); err != nil {
		t.Fatalf("consent with block-feed peer proofs: %v", err)
	}
	afterConsent := store.peerCheckCalls.Load()
	if afterConsent != beforeConsent+1 {
		t.Fatalf("CheckPeerProofs calls on consent = %d, want 1", afterConsent-beforeConsent)
	}

	// Opening multiple channels without a feed update must NOT recompute CheckPeerProofs (H4).
	for i := range 3 {
		if err := echo(t, sess); err != nil {
			t.Fatalf("channel %d failed: %v", i, err)
		}
	}
	if got := store.peerCheckCalls.Load(); got != afterConsent {
		t.Fatalf("CheckPeerProofs recomputed on channel opens: calls=%d, want %d", got, afterConsent)
	}

	// Now update the block feed with a new Seq that bans playerSig: Generation() increments,
	// so the next channel open recomputes CheckPeerProofs ONCE and blocks the channel!
	rawBlock2 := makePeerBanFeed(t, privBlock, "LeagueBlock", realmBlock, 2, playerSig, time.Now().Add(24*time.Hour))
	if _, err := store.LoadSignedFeed(specBlock, rawBlock2); err != nil {
		t.Fatal(err)
	}
	if err := echo(t, sess); err == nil || (!errors.Is(err, ErrChannelRefused) && !closedByPeer(err)) {
		t.Fatalf("channel after block feed update: %v, want refusal/close", err)
	}
	afterBlock := store.peerCheckCalls.Load()
	if afterBlock != afterConsent+1 {
		t.Fatalf("CheckPeerProofs calls after feed update = %d, want %d", afterBlock, afterConsent+1)
	}
	// Another channel open at the same generation uses the cached block decision without recomputing!
	if err := echo(t, sess); err == nil || (!errors.Is(err, ErrChannelRefused) && !closedByPeer(err)) {
		t.Fatalf("second blocked channel: %v, want refusal/close", err)
	}
	if got := store.peerCheckCalls.Load(); got != afterBlock {
		t.Fatalf("CheckPeerProofs recomputed on cached blocked session: calls=%d, want %d", got, afterBlock)
	}
}

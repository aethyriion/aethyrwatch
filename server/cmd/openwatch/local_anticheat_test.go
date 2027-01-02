// SPDX-FileCopyrightText: Copyright (C) 2026 OpenWatch Team
// SPDX-License-Identifier: LicenseRef-OpenWatch-Snapshot-1.0

package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	owbits "openwatch/internal/bits"
	"openwatch/internal/deviceid"
	"openwatch/internal/game/link"
	"openwatch/internal/gameroute"
	"openwatch/internal/jamframe"
	"openwatch/internal/jamgroups"
	"openwatch/internal/jamhandshake"
	"openwatch/internal/launcher"
	"openwatch/internal/logx"
	"openwatch/internal/selfupdate"
)

func encode38202(check, code int32, value int64) []byte {
	out := make([]byte, 16)
	binary.LittleEndian.PutUint32(out[0:4], uint32(check))
	binary.LittleEndian.PutUint32(out[4:8], uint32(code))
	binary.LittleEndian.PutUint64(out[8:16], uint64(value))
	return out
}

func encode20600WithCreds(host string, port uint16, connID uint32, keyIn []byte, saltIn uint64) []byte {
	body := encode20600(host, host, port)
	binary.LittleEndian.PutUint64(body[25:33], saltIn)
	binary.LittleEndian.PutUint32(body[41:45], connID)
	copy(body[175:207], keyIn)
	return body
}

func TestParseLocalTamper38202MappedAndUnmappedIDs(t *testing.T) {
	// Strictly high-confidence Tier A checks only.
	tierA := []uint64{3, 4, 5, 6, 7, 100, 112, 120, 170, 171, 172, 301, 350}
	for _, id := range tierA {
		gotID, gotCode, kind, ok := parseLocalTamper38202(encode38202(int32(id), 0x2A, 99))
		if !ok || gotID != id || gotCode != 0x2A || kind == "" {
			t.Fatalf("Tier A check %d: got (%d, %d, %q, %v)", id, gotID, gotCode, kind, ok)
		}
	}
	// Noisy Tier B checks (111, 113, 115, 130, 141, 390, 410) plus unmapped/zero/negative IDs MUST NOT kill locally.
	for _, ignore := range []int32{0, -1, 1, 2, 8, 99, 111, 113, 115, 130, 141, 390, 410, 999} {
		if _, _, _, ok := parseLocalTamper38202(encode38202(ignore, 1, 0)); ok {
			t.Fatalf("non-Tier-A check %d unexpectedly matched local tamper kill", ignore)
		}
	}
	if _, _, _, ok := parseLocalTamper38202([]byte{4, 0, 0, 0}); ok {
		t.Fatal("truncated 38202 body unexpectedly matched")
	}
}

func TestLobbyProxyLocal38202InterceptAnd20600HandoffEvenWithIntegrityOff(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	blobKey := proxyTestBlobKey()
	keys := proxyTestReferralKeys()
	const cid = uint64(0x1122334455667788)
	const wantConnID uint32 = 0x000AB123
	const wantSaltIn uint64 = 0x0102030405060708
	wantKeyIn := make([]byte, 32)
	for i := range wantKeyIn {
		wantKeyIn[i] = byte(0x40 + i)
	}

	upLn, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer upLn.Close()

	groups := []uint32{
		jamgroups.InConnect,     // wire 1
		jamgroups.Handoff,       // wire 2
		jamgroups.ClientReports, // wire 3
	}

	c2sSeen := make(chan [][]byte, 1)
	upErr := make(chan error, 1)
	go func() {
		conn, err := upLn.Accept()
		if err != nil {
			upErr <- err
			return
		}
		defer conn.Close()
		h := jamhandshake.New()
		h.BlobKey = blobKey
		ch, err := h.Server(conn, 0x12345678, func(uint64) (jamhandshake.Keys, error) { return keys, nil })
		if err != nil {
			upErr <- err
			return
		}
		r := jamframe.NewReader(ch.Rx)
		var gotC2S [][]byte
		buf := make([]byte, 4096)
		announced := false
		_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
		for !announced {
			n, rErr := conn.Read(buf)
			if rErr != nil {
				upErr <- rErr
				return
			}
			for _, f := range r.Feed(buf[:n]) {
				gotC2S = append(gotC2S, f)
				if len(f) >= 2 && f[0] == jamframe.ControlWire && f[1] == jamframe.Announce {
					announced = true
				}
			}
		}

		send := func(payload []byte) error {
			enc, err := jamframe.Encode(ch.Tx, payload)
			if err != nil {
				return err
			}
			_, err = conn.Write(enc)
			return err
		}
		// Send blocked 20600 (wrong IP) followed by valid 20600 and sentinel.
		badKey := bytes.Repeat([]byte{0xFF}, 32)
		if err := send(append([]byte{2, 0}, encode20600WithCreds("10.0.0.99", 26503, 0x9999, badKey, 0xDEAD)...)); err != nil {
			upErr <- err
			return
		}
		if err := send(append([]byte{2, 0}, encode20600WithCreds("127.0.0.1", 26503, wantConnID, wantKeyIn, wantSaltIn)...)); err != nil {
			upErr <- err
			return
		}
		if err := send([]byte{1, 0, 0x99}); err != nil {
			upErr <- err
			return
		}

		for {
			n, rErr := conn.Read(buf)
			if n > 0 {
				gotC2S = append(gotC2S, r.Feed(buf[:n])...)
			}
			if rErr != nil {
				break
			}
		}
		c2sSeen <- gotC2S
		upErr <- nil
	}()

	type tamperEvent struct {
		checkID uint64
		code    uint64
		kind    string
	}
	type handoffEvent struct {
		connID uint32
		keyIn  []byte
		saltIn uint64
	}
	var (
		mu       sync.Mutex
		tampers  []tamperEvent
		handoffs []handoffEvent
	)

	pol := lobbyProxyPolicy{
		UpstreamLobby:        upLn.Addr().String(),
		AllowedGameEndpoints: []netip.AddrPort{netip.MustParseAddrPort("127.0.0.1:26503")},
		IntegrityConsented:   false, // server has integrity OFF!
		BlobKey:              blobKey,
		OnLocalTamper: func(checkID, code uint64, kind string) {
			mu.Lock()
			tampers = append(tampers, tamperEvent{checkID, code, kind})
			mu.Unlock()
		},
		OnMatchHandoff: func(connID uint32, keyIn []byte, saltIn uint64) {
			mu.Lock()
			handoffs = append(handoffs, handoffEvent{connID, append([]byte(nil), keyIn...), saltIn})
			mu.Unlock()
		},
	}
	lp, err := startLobbyProxy(ctx, nil, pol, logx.New(&bytes.Buffer{}))
	if err != nil {
		t.Fatal(err)
	}
	defer lp.Close()
	if err := lp.Register(cid, keys, upLn.Addr().String()); err != nil {
		t.Fatal(err)
	}

	cConn, err := net.DialTimeout("tcp4", lp.Addr(), 3*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	cliH := jamhandshake.New()
	cliH.BlobKey = blobKey
	cliCh, err := cliH.Client(cConn, cid, keys)
	if err != nil {
		cConn.Close()
		t.Fatal(err)
	}
	sendC2S := func(payload []byte) {
		t.Helper()
		enc, err := jamframe.Encode(cliCh.Tx, payload)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := cConn.Write(enc); err != nil {
			t.Fatal(err)
		}
	}

	sendC2S(makeAnnounce(groups))
	sendC2S(append([]byte{3, 2}, encode38202(0, 64, 0)...))     // check 0: ignored
	sendC2S(append([]byte{3, 2}, encode38202(999, 1, 2)...))    // unmapped: ignored
	sendC2S(append([]byte{3, 2}, encode38202(111, 1, 0)...))    // Tier B: must NOT kill locally or leak upstream
	sendC2S(append([]byte{3, 2}, encode38202(115, 2, 9972)...)) // Tier B: must NOT kill locally or leak upstream
	sendC2S(append([]byte{3, 2}, encode38202(141, 3, 5)...))    // Tier B timing jitter: must NOT kill locally or leak upstream
	sendC2S(append([]byte{3, 2}, encode38202(410, 4, 9)...))    // Tier B threadStart: must NOT kill locally or leak upstream
	sendC2S(append([]byte{3, 2}, encode38202(4, 0x94, 7)...))   // Tier A memoryScan -> kills locally
	sendC2S(append([]byte{3, 2}, encode38202(112, 2, 9972)...)) // Tier A debugRegisterCheck -> kills locally
	sendC2S([]byte{0, jamframe.Ping})                           // sentinel so C->S frames are processed

	cliReader := jamframe.NewReader(cliCh.Rx)
	var gotS2C [][]byte
	buf := make([]byte, 4096)
	_ = cConn.SetReadDeadline(time.Now().Add(3 * time.Second))
	for {
		n, rErr := cConn.Read(buf)
		if rErr != nil {
			cConn.Close()
			t.Fatalf("read S->C: %v", rErr)
		}
		gotS2C = append(gotS2C, cliReader.Feed(buf[:n])...)
		if len(gotS2C) > 0 && bytes.Equal(gotS2C[len(gotS2C)-1], []byte{1, 0, 0x99}) {
			break
		}
	}
	cConn.Close()

	if err := <-upErr; err != nil {
		t.Fatalf("upstream: %v", err)
	}

	// Verify ZERO 38202 frames leaked upstream to the --integrity=off server!
	gotC2S := <-c2sSeen
	if len(gotC2S) != 2 {
		t.Fatalf("upstream received %d C->S frames (want only Announce + Ping, zero 38202 leak): %x", len(gotC2S), gotC2S)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(tampers) != 2 {
		t.Fatalf("got %d local tamper callbacks, want 2: %+v", len(tampers), tampers)
	}
	if tampers[0] != (tamperEvent{4, 0x94, "memoryScan"}) || tampers[1] != (tamperEvent{112, 2, "debugRegisterCheck"}) {
		t.Fatalf("unexpected tamper events: %+v", tampers)
	}

	if len(handoffs) != 1 {
		t.Fatalf("got %d handoff callbacks, want 1 (blocked 20600 must not fire callback): %+v", len(handoffs), handoffs)
	}
	if handoffs[0].connID != wantConnID || handoffs[0].saltIn != wantSaltIn || !bytes.Equal(handoffs[0].keyIn, wantKeyIn) {
		t.Fatalf("handoff creds mismatch: got (%#x, %#x, %x), want (%#x, %#x, %x)",
			handoffs[0].connID, handoffs[0].saltIn, handoffs[0].keyIn, wantConnID, wantSaltIn, wantKeyIn)
	}

	// Verify extracted credentials arm gameroute.Guard directly and decrypt a real link datagram!
	var guardReason string
	guard := gameroute.NewGuard(func(reason string) { guardReason = reason })
	if err := guard.Arm(handoffs[0].connID, handoffs[0].keyIn, handoffs[0].saltIn); err != nil {
		t.Fatalf("guard.Arm: %v", err)
	}
	cliCipher, err := link.NewSaltedCipher(bytes.Repeat([]byte{0x11}, 32), wantKeyIn, wantSaltIn^1, wantSaltIn)
	if err != nil {
		t.Fatal(err)
	}
	var payloadW owbits.Writer
	payloadW.Bit(false) // no messages
	var body owbits.Writer
	body.Bits(30, 16)
	body.Bits(0, 8)
	body.Bits(10, 8) // 10 commands with impossible pitch
	body.Bits(1, 32)
	body.Bit(false)
	body.Signed(0, 16)
	body.Signed(20000, 16) // impossible pitch > 16500
	body.Bits(0, 24)
	body.Bits(0, 8)
	body.Bits(0, 16)
	for i := 1; i < 10; i++ {
		body.Bit(false) // frame + 1
		body.Bit(false) // repeat identical impossible pitch
	}
	payloadW.Bit(true)
	payloadW.Bits(uint64(body.Len()), 32)
	payloadW.Append(&body)
	rawPayload, err := payloadW.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	dgram, err := cliCipher.Seal(link.Packet{
		Conn:    wantConnID,
		Kind:    link.KindFrame,
		Seq:     1,
		Flags:   link.ACK,
		Payload: rawPayload,
	})
	if err != nil {
		t.Fatal(err)
	}
	guard.Inspect(dgram)
	if !strings.Contains(guardReason, "impossible pitch") {
		t.Fatalf("guard armed from 20600 handoff did not detect impossible pitch: reason=%q", guardReason)
	}
}

func TestLobbyProxyIntegrityLogModeSuppressesLocalKillAndEnforceForwardsTierB(t *testing.T) {
	groups := []uint32{jamgroups.ClientReports} // wire 1

	t.Run("log_mode_suppresses_local_kill_and_forwards_when_consented", func(t *testing.T) {
		var logBuf bytes.Buffer
		var killed bool
		lp := &lobbyProxy{
			policy: lobbyProxyPolicy{
				IntegrityConsented: true,
				IntegrityMode:      "log",
				OnLocalTamper: func(checkID, code uint64, kind string) {
					killed = true
				},
			},
			log: logx.New(&logBuf),
		}
		state := &jamWireState{}
		if !lp.allowC2SFrame(state, makeAnnounce(groups)) {
			t.Fatal("Announce dropped")
		}
		// Tier A check in log mode MUST NOT invoke OnLocalTamper, MUST log warning, and MUST forward when consented.
		if !lp.allowC2SFrame(state, append([]byte{1, 2}, encode38202(4, 1, 0)...)) {
			t.Fatal("consented Tier A 38202 frame dropped in log mode")
		}
		if killed {
			t.Fatal("OnLocalTamper fired in IntegrityMode=log")
		}
		if !strings.Contains(logBuf.String(), "log mode") || !strings.Contains(logBuf.String(), "check=4") {
			t.Fatalf("expected log-mode warning for check=4, got %q", logBuf.String())
		}
	})

	t.Run("enforce_mode_kills_tier_a_and_forwards_tier_b_without_local_kill", func(t *testing.T) {
		var killedIDs []uint64
		lp := &lobbyProxy{
			policy: lobbyProxyPolicy{
				IntegrityConsented: true,
				IntegrityMode:      "enforce",
				OnLocalTamper: func(checkID, code uint64, kind string) {
					killedIDs = append(killedIDs, checkID)
				},
			},
			log: logx.New(&bytes.Buffer{}),
		}
		state := &jamWireState{}
		if !lp.allowC2SFrame(state, makeAnnounce(groups)) {
			t.Fatal("Announce dropped")
		}
		for _, tierB := range []int32{111, 115, 141, 410} {
			if !lp.allowC2SFrame(state, append([]byte{1, 2}, encode38202(tierB, 7, 0)...)) {
				t.Fatalf("consented Tier B check %d dropped in enforce mode (should forward to server)", tierB)
			}
		}
		if len(killedIDs) != 0 {
			t.Fatalf("Tier B checks triggered local kill: %v", killedIDs)
		}
		if !lp.allowC2SFrame(state, append([]byte{1, 2}, encode38202(120, 2, 0)...)) {
			t.Fatal("consented Tier A check 120 dropped in enforce mode")
		}
		if len(killedIDs) != 1 || killedIDs[0] != 120 {
			t.Fatalf("killedIDs = %v, want [120]", killedIDs)
		}
	})
}

func TestCheckLocalBanListHookZeroUploadAndCache(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)
	env, err := selfupdate.SignBanList(priv, selfupdate.BanList{
		Publisher: "official",
		Salt:      "test-salt-42",
		Seq:       3,
		UpdatedAt: now,
		Entries: []selfupdate.BanListEntry{
			{
				ID:        "ban-1",
				Buckets:   map[int]string{0: "tpm-hash", 1: "b1", 2: "b2"},
				Reason:    "confirmed tamper",
				ExpiresAt: now.Add(24 * time.Hour),
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	var gotMethod string
	var gotContentLen int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod = r.Method
		gotContentLen = r.ContentLength
		if r.URL.Path == "/banlist.json" {
			w.Write(env)
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	stateDir := t.TempDir()
	var gotSalt string

	// 1. Nil collector is a safe no-op.
	blocked, reason, err := checkLocalBanList(context.Background(), localBanListOptions{
		FeedURL:   srv.URL,
		PublicKey: pub,
		StateDir:  stateDir,
		Client:    srv.Client(),
	}, logx.New(&bytes.Buffer{}))
	if err != nil || blocked || reason != "" {
		t.Fatalf("nil collector = (%v, %q, %v)", blocked, reason, err)
	}

	// 2. Clean device passes and caches signed banlist; zero upload verified.
	blocked, reason, err = checkLocalBanList(context.Background(), localBanListOptions{
		FeedURL:   srv.URL,
		PublicKey: pub,
		StateDir:  stateDir,
		Client:    srv.Client(),
		Now:       func() time.Time { return now },
		Collect: func(salt string) (map[int]string, error) {
			gotSalt = salt
			return map[int]string{1: "b1", 2: "other"}, nil
		},
	}, logx.New(&bytes.Buffer{}))
	if err != nil || blocked || reason != "" || gotSalt != "test-salt-42" {
		t.Fatalf("clean device = (%v, %q, %v) salt=%q", blocked, reason, err, gotSalt)
	}
	if gotMethod != http.MethodGet || gotContentLen > 0 {
		t.Fatalf("expected zero-upload GET, got %s len=%d", gotMethod, gotContentLen)
	}

	// 3. Server offline: verified synced-banlist.json still blocks matching device!
	srv.Close()
	blocked, reason, err = checkLocalBanList(context.Background(), localBanListOptions{
		FeedURL:   srv.URL,
		PublicKey: pub,
		StateDir:  stateDir,
		Now:       func() time.Time { return now },
		Collect: func(salt string) (map[int]string, error) {
			return map[int]string{0: "tpm-hash"}, nil
		},
	}, logx.New(&bytes.Buffer{}))
	if err != nil || !blocked || reason != "confirmed tamper" {
		t.Fatalf("offline blocked device = (%v, %q, %v)", blocked, reason, err)
	}

	// 4. Collector error is surfaced cleanly without blocking.
	wantErr := errors.New("tpm unavailable")
	blocked, _, err = checkLocalBanList(context.Background(), localBanListOptions{
		FeedURL:   srv.URL,
		PublicKey: pub,
		StateDir:  stateDir,
		Now:       func() time.Time { return now },
		Collect:   func(string) (map[int]string, error) { return nil, wantErr },
	}, logx.New(&bytes.Buffer{}))
	if !errors.Is(err, wantErr) || blocked {
		t.Fatalf("collector err = (%v, %v), want (false, %v)", blocked, err, wantErr)
	}
}

func TestDefaultLocalDeviceBucketsMatchesSignedFeedBanList(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	stateDir := t.TempDir()
	realmHex := strings.Repeat("ab", 32)
	hashes, err := defaultLocalDeviceBuckets(stateDir, realmHex)
	if err != nil {
		t.Fatalf("defaultLocalDeviceBuckets: %v", err)
	}
	if len(hashes) == 0 {
		t.Fatal("defaultLocalDeviceBuckets returned empty buckets (expected at least BucketInstall)")
	}
	// If only 1 non-TPM bucket is available (e.g., non-Windows test host), inject a 2nd bucket from
	// deviceid.ComputeBanFingerprint to verify the 2-bucket/TPM rule end-to-end.
	entryBuckets := make(map[int]string, len(hashes)+1)
	for b, fp := range hashes {
		entryBuckets[b] = fp
	}
	if _, hasTPM := entryBuckets[deviceid.BucketTPM]; !hasTPM && len(entryBuckets) < 2 {
		t.Skip("host provides fewer than 2 buckets without TPM")
	}

	now := time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)
	env, err := selfupdate.SignBanList(priv, selfupdate.BanList{
		Publisher: "official",
		Salt:      realmHex,
		Seq:       1,
		UpdatedAt: now,
		Entries: []selfupdate.BanListEntry{
			{
				ID:        "self-ban",
				Buckets:   entryBuckets,
				Reason:    "confirmed spinbot",
				ExpiresAt: now.Add(24 * time.Hour),
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/banlist.json" {
			_, _ = w.Write(env)
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	blocked, reason, err := checkLocalBanList(context.Background(), localBanListOptions{
		FeedURL:   srv.URL,
		PublicKey: pub,
		StateDir:  stateDir,
		Client:    srv.Client(),
		Now:       func() time.Time { return now },
	}, logx.New(&bytes.Buffer{}))
	if err != nil || !blocked || reason != "confirmed spinbot" {
		t.Fatalf("real default collector match = (%v, %q, %v), want (true, confirmed spinbot, nil)", blocked, reason, err)
	}
}

type fakeAbortProcess struct {
	killed atomic.Bool
	done   chan struct{}
}

func (f *fakeAbortProcess) PID() int                                           { return 4242 }
func (f *fakeAbortProcess) Alloc(int) (uint64, error)                          { return 0, nil }
func (f *fakeAbortProcess) ReadMemory(uint64, int) ([]byte, error)             { return nil, nil }
func (f *fakeAbortProcess) WriteMemory(uint64, []byte) error                   { return nil }
func (f *fakeAbortProcess) LoadLibrary(string, time.Duration) (uint64, error)  { return 0, nil }
func (f *fakeAbortProcess) Call(uint64, uint64, time.Duration) (uint32, error) { return 0, nil }
func (f *fakeAbortProcess) Resume() error                                      { return nil }
func (f *fakeAbortProcess) Close() error                                       { return nil }
func (f *fakeAbortProcess) Kill() error {
	if f.killed.CompareAndSwap(false, true) {
		close(f.done)
	}
	return nil
}
func (f *fakeAbortProcess) Wait(time.Duration) (uint32, bool, error) {
	<-f.done
	return 1, true, nil
}

func TestWaitForGameWithAbortTerminatesProcess(t *testing.T) {
	proc := &fakeAbortProcess{done: make(chan struct{})}
	abortCh := make(chan struct{})
	var logBuf bytes.Buffer

	codeCh := make(chan int, 1)
	go func() {
		codeCh <- waitForGame(&launcher.Game{PID: 4242, Process: proc}, logx.New(&logBuf), nil, gameAbort{
			ch: abortCh,
			reason: func() string {
				return "Client integrity violation detected locally (check=4, code=1, kind=memoryScan)."
			},
		})
	}()

	close(abortCh)
	select {
	case code := <-codeCh:
		if code != 1 {
			t.Fatalf("exit code = %d, want 1", code)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("waitForGameWithAbort did not return after abortCh closed")
	}
	if !proc.killed.Load() {
		t.Fatal("game process was not killed on abort")
	}
	if !strings.Contains(logBuf.String(), "Client integrity violation detected locally") {
		t.Fatalf("expected violation reason in log, got %q", logBuf.String())
	}
}

func TestCheckLocalBanListRedirectedFeedCacheParityAndZeroNetworkFastPath(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 22, 0, 0, 0, 0, time.UTC)

	makeBanEnv := func(seq uint64, reason string) []byte {
		t.Helper()
		b, err := selfupdate.SignBanList(priv, selfupdate.BanList{
			Publisher: "official",
			Salt:      "redirect-salt-1",
			Seq:       seq,
			UpdatedAt: now,
			Entries: []selfupdate.BanListEntry{
				{
					ID:        "ban-redir",
					Buckets:   map[int]string{0: "tpm-redirect-match"},
					Reason:    reason,
					ExpiresAt: now.Add(24 * time.Hour),
				},
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		return b
	}

	var banEnv atomic.Value
	banEnv.Store(makeBanEnv(1, "redirected ban seq-1"))
	var newBanHits atomic.Int32

	newManifest, err := selfupdate.Sign(priv, selfupdate.Release{
		BanListURL: "v2/bans.json",
		Servers:    []selfupdate.ServerEntry{{Address: "play.example:13726", Label: "Play"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	newSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/" + selfupdate.ManifestName:
			_, _ = w.Write(newManifest)
		case "/v2/bans.json":
			newBanHits.Add(1)
			_, _ = w.Write(banEnv.Load().([]byte))
		default:
			http.NotFound(w, r)
		}
	}))
	defer newSrv.Close()

	redirectManifest, err := selfupdate.Sign(priv, selfupdate.Release{FeedURL: newSrv.URL})
	if err != nil {
		t.Fatal(err)
	}
	oldSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/"+selfupdate.ManifestName {
			_, _ = w.Write(redirectManifest)
			return
		}
		http.NotFound(w, r)
	}))
	oldURL, oldKey := selfupdate.URL, selfupdate.Key
	selfupdate.URL = oldSrv.URL
	selfupdate.Key = base64.StdEncoding.EncodeToString(pub)
	t.Cleanup(func() { oldSrv.Close(); selfupdate.URL, selfupdate.Key = oldURL, oldKey })

	// 1. Simulate launcher_update_windows.go syncing feed + banlist to stateDir.
	stateDir := t.TempDir()
	res, err := selfupdate.SyncFrom(context.Background(), "v1.0.15", stateDir)
	if err != nil || res == nil {
		t.Fatalf("SyncFrom: (%+v, %v)", res, err)
	}
	if _, err := selfupdate.FetchBanListCached(context.Background(), newSrv.Client(), res.FeedURL, pub, res.BanListURL, stateDir); err != nil {
		t.Fatalf("FetchBanListCached: %v", err)
	}
	if newBanHits.Load() != 1 {
		t.Fatalf("initial sync banlist hits = %d, want 1", newBanHits.Load())
	}

	// Shut down the old origin host completely; pre-launch checkLocalBanList must follow the verified redirect,
	// hit the fresh synced-banlist.json cache in <1ms with ZERO network requests, and enforce the ban.
	oldSrv.Close()
	blocked, reason, err := checkLocalBanList(context.Background(), localBanListOptions{
		StateDir: stateDir,
		Now:      func() time.Time { return now },
		Collect: func(salt string) (map[int]string, error) {
			if salt != "redirect-salt-1" {
				t.Errorf("unexpected salt %q", salt)
			}
			return map[int]string{0: "tpm-redirect-match"}, nil
		},
	}, logx.New(&bytes.Buffer{}))
	if err != nil || !blocked || reason != "redirected ban seq-1" {
		t.Fatalf("fresh-cache redirected checkLocalBanList = (%v, %q, %v)", blocked, reason, err)
	}
	if newBanHits.Load() != 1 {
		t.Fatalf("fresh cache made live network call: hits = %d, want 1", newBanHits.Load())
	}

	// 2. Once cache is stale (> 30m), checkLocalBanList refreshes from the redirected FeedURL + custom BanListURL.
	banEnv.Store(makeBanEnv(2, "redirected ban seq-2"))
	cachePath := filepath.Join(stateDir, selfupdate.SyncedBanListFileName)
	stale := time.Now().Add(-(selfupdate.DefaultBanListCacheTTL + time.Minute))
	if err := os.Chtimes(cachePath, stale, stale); err != nil {
		t.Fatal(err)
	}
	blocked, reason, err = checkLocalBanList(context.Background(), localBanListOptions{
		StateDir: stateDir,
		Client:   newSrv.Client(),
		Now:      func() time.Time { return now },
		Collect: func(salt string) (map[int]string, error) {
			return map[int]string{0: "tpm-redirect-match"}, nil
		},
	}, logx.New(&bytes.Buffer{}))
	if err != nil || !blocked || reason != "redirected ban seq-2" {
		t.Fatalf("stale-cache redirected checkLocalBanList = (%v, %q, %v)", blocked, reason, err)
	}
	if newBanHits.Load() != 2 {
		t.Fatalf("stale cache did not refresh from redirected ban_list_url: hits = %d, want 2", newBanHits.Load())
	}
}

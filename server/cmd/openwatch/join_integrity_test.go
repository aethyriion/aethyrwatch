// SPDX-FileCopyrightText: Copyright (C) 2026 OpenWatch Team
// SPDX-License-Identifier: LicenseRef-OpenWatch-Snapshot-1.0

package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"openwatch/internal/cleanpolicy"
	"openwatch/internal/launcher"
	"openwatch/internal/logx"
	"openwatch/internal/signon"
	"openwatch/internal/srp"
)

func TestJoinResolveIntegrityConsentNonInteractiveAndInteractive(t *testing.T) {
	oldInteractive := isInteractiveInput
	t.Cleanup(func() { isInteractiveInput = oldInteractive })

	disc := signon.IntegrityDisclosure{
		Version:       1,
		Mode:          "enforce",
		PollSeconds:   60,
		RetentionDays: 14,
		Scope: signon.IntegrityScope{
			CleanInstall: true,
			Modules:      true,
			WindowHashes: true,
		},
	}
	disc.Digest = disc.ComputeDigest()
	server := "play.example:13726"

	t.Run("non-interactive without flag refuses and prints digest", func(t *testing.T) {
		isInteractiveInput = func(io.Reader) bool { return false }
		storePath := integrityConsentPath(t.TempDir())
		var out bytes.Buffer
		err := resolveJoinIntegrityConsent(server, disc, joinOptions{}, joinEnvironment{}, storePath, strings.NewReader(""), &out, logx.New(io.Discard))
		if err == nil || !strings.Contains(err.Error(), disc.Digest) {
			t.Fatalf("err = %v, want digest guidance", err)
		}
		if !strings.Contains(out.String(), "never sent in plaintext") {
			t.Fatalf("disclosure output missing window-hash note:\n%s", out.String())
		}
	})

	t.Run("non-interactive rejects --accept-integrity=yes", func(t *testing.T) {
		isInteractiveInput = func(io.Reader) bool { return false }
		storePath := integrityConsentPath(t.TempDir())
		var out bytes.Buffer
		err := resolveJoinIntegrityConsent(server, disc, joinOptions{acceptIntegrity: "yes"}, joinEnvironment{}, storePath, strings.NewReader(""), &out, logx.New(io.Discard))
		if err == nil || !strings.Contains(err.Error(), "interactive") {
			t.Fatalf("non-interactive yes err = %v, want interactive-only error", err)
		}
	})

	t.Run("non-interactive rejects mismatched digest", func(t *testing.T) {
		isInteractiveInput = func(io.Reader) bool { return false }
		storePath := integrityConsentPath(t.TempDir())
		var out bytes.Buffer
		err := resolveJoinIntegrityConsent(server, disc, joinOptions{acceptIntegrity: strings.Repeat("0", 16)}, joinEnvironment{}, storePath, strings.NewReader(""), &out, logx.New(io.Discard))
		if err == nil || !strings.Contains(err.Error(), "does not match") {
			t.Fatalf("mismatched digest err = %v", err)
		}
	})

	t.Run("non-interactive accepts pinned digest prefix and caches consent", func(t *testing.T) {
		isInteractiveInput = func(io.Reader) bool { return false }
		storePath := integrityConsentPath(t.TempDir())
		var out bytes.Buffer
		err := resolveJoinIntegrityConsent(server, disc, joinOptions{acceptIntegrity: disc.Digest[:16]}, joinEnvironment{}, storePath, strings.NewReader(""), &out, logx.New(io.Discard))
		if err != nil {
			t.Fatalf("pinned digest prefix failed: %v", err)
		}
		// Subsequent run reuses stored consent without needing the flag.
		if err := resolveJoinIntegrityConsent(server, disc, joinOptions{}, joinEnvironment{}, storePath, strings.NewReader(""), &out, logx.New(io.Discard)); err != nil {
			t.Fatalf("stored consent reuse failed: %v", err)
		}
		// Scope/digest change invalidates stored consent.
		changed := disc
		changed.Scope.Handles = true
		changed.Digest = changed.ComputeDigest()
		if err := resolveJoinIntegrityConsent(server, changed, joinOptions{}, joinEnvironment{}, storePath, strings.NewReader(""), &out, logx.New(io.Discard)); err == nil {
			t.Fatal("changed digest unexpectedly reused old consent")
		}
	})

	t.Run("interactive prompt accepts yes and declines anything else", func(t *testing.T) {
		isInteractiveInput = func(io.Reader) bool { return true }
		storePath := integrityConsentPath(t.TempDir())
		var out bytes.Buffer
		if err := resolveJoinIntegrityConsent(server, disc, joinOptions{}, joinEnvironment{}, storePath, strings.NewReader("no\n"), &out, logx.New(io.Discard)); err == nil {
			t.Fatal("typing 'no' should decline consent")
		}
		if err := resolveJoinIntegrityConsent(server, disc, joinOptions{}, joinEnvironment{}, storePath, strings.NewReader("yes\n"), &out, logx.New(io.Discard)); err != nil {
			t.Fatalf("typing 'yes' failed: %v", err)
		}
	})
}

func TestParseJoinAcceptIntegrityFlag(t *testing.T) {
	o, err := parseJoin([]string{"192.0.2.10", "--account", "Alice", "--accept-integrity", "0123456789abcdef"}, io.Discard)
	if err != nil || o.acceptIntegrity != "0123456789abcdef" {
		t.Fatalf("parseJoin: %+v, %v", o, err)
	}
}

type fakeTimeoutErr struct{}

func (fakeTimeoutErr) Error() string   { return "i/o timeout" }
func (fakeTimeoutErr) Timeout() bool   { return true }
func (fakeTimeoutErr) Temporary() bool { return true }

func TestFetchCleanPolicyWaitsAndRetriesWhileServerHashes(t *testing.T) {
	oldWait, oldRetry, oldProgress := cleanPolicyWaitTimeout, cleanPolicyRetryInterval, cleanPolicyProgressEvery
	t.Cleanup(func() {
		cleanPolicyWaitTimeout, cleanPolicyRetryInterval, cleanPolicyProgressEvery = oldWait, oldRetry, oldProgress
	})
	cleanPolicyWaitTimeout = 2 * time.Second
	cleanPolicyRetryInterval = 5 * time.Millisecond
	cleanPolicyProgressEvery = 10 * time.Millisecond

	t.Run("retries pending and timeout then succeeds", func(t *testing.T) {
		want := []byte(`{"version":3,"build":"1.0.0.1"}`)
		attempts := 0
		var buf bytes.Buffer
		var steps []joinStep
		got, err := fetchCleanPolicy(context.Background(), func(context.Context) ([]byte, error) {
			attempts++
			switch attempts {
			case 1, 2:
				return nil, signon.ErrPolicyPending
			case 3:
				return nil, fakeTimeoutErr{}
			default:
				return want, nil
			}
		}, logx.New(&buf), func(step joinStep, _ uint32) { steps = append(steps, step) })
		if err != nil || !bytes.Equal(got, want) {
			t.Fatalf("fetchCleanPolicy = %q, %v (attempts=%d)", got, err, attempts)
		}
		if attempts != 4 {
			t.Fatalf("attempts = %d, want 4", attempts)
		}
		if !strings.Contains(buf.String(), "still hashing") {
			t.Fatalf("expected waiting log, got:\n%s", buf.String())
		}
		if len(steps) != 1 || steps[0] != policyWaiting {
			t.Fatalf("steps = %v, want [policyWaiting]", steps)
		}
	})

	t.Run("does not retry non-timeout refusal", func(t *testing.T) {
		attempts := 0
		_, err := fetchCleanPolicy(context.Background(), func(context.Context) ([]byte, error) {
			attempts++
			return nil, signon.ErrNoPolicy
		}, logx.New(io.Discard), nil)
		if !errors.Is(err, signon.ErrNoPolicy) || attempts != 1 {
			t.Fatalf("got err=%v attempts=%d, want ErrNoPolicy on 1 attempt", err, attempts)
		}
	})

	t.Run("stops on overall wait timeout", func(t *testing.T) {
		cleanPolicyWaitTimeout = 25 * time.Millisecond
		_, err := fetchCleanPolicy(context.Background(), func(context.Context) ([]byte, error) {
			return nil, signon.ErrPolicyPending
		}, logx.New(io.Discard), nil)
		if err == nil || !strings.Contains(err.Error(), "timed out waiting") {
			t.Fatalf("got err=%v, want wait timeout error", err)
		}
	})
}

func TestJoinConfigGuardsWelcomeLobbyAndGameAllowList(t *testing.T) {
	treatAsPublic(t, "203.0.113.0/24")
	replaceInterfaces(t, "192.168.1.50", "203.0.113.99")

	opts, err := parseJoin([]string{"203.0.113.10", "--account", "Alice"}, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	remote := netip.MustParseAddr("203.0.113.10")
	lan := netip.MustParseAddr("10.0.0.7")
	loop := netip.MustParseAddr("127.0.0.1")

	for _, tc := range []struct {
		name    string
		reached netip.Addr
		welcome signon.Welcome
		wantOK  bool
	}{
		{
			name:    "remote matching reached allowed",
			reached: remote,
			welcome: signon.Welcome{Lobby: "203.0.113.10:13724", Game: "203.0.113.10:13730"},
			wantOK:  true,
		},
		{
			name:    "remote other public IP allowed",
			reached: remote,
			welcome: signon.Welcome{Lobby: "203.0.113.10:13724", Game: "203.0.113.20:13730"},
			wantOK:  true,
		},
		{
			name:    "remote loopback lobby rejected",
			reached: remote,
			welcome: signon.Welcome{Lobby: "127.0.0.1:8080", Game: "203.0.113.10:13730"},
			wantOK:  false,
		},
		{
			name:    "remote loopback game rejected",
			reached: remote,
			welcome: signon.Welcome{Lobby: "203.0.113.10:13724", Game: "127.0.0.1:13730"},
			wantOK:  false,
		},
		{
			name:    "remote thisPC private IP rejected",
			reached: remote,
			welcome: signon.Welcome{Lobby: "192.168.1.50:13724", Game: "203.0.113.10:13730"},
			wantOK:  false,
		},
		{
			name:    "remote thisPC public IP rejected",
			reached: remote,
			welcome: signon.Welcome{Lobby: "203.0.113.99:13724", Game: "203.0.113.10:13730"},
			wantOK:  false,
		},
		{
			name:    "remote private LAN lobby rejected",
			reached: remote,
			welcome: signon.Welcome{Lobby: "10.0.0.8:13724", Game: "203.0.113.10:13730"},
			wantOK:  false,
		},
		{
			name:    "remote private LAN game rejected",
			reached: remote,
			welcome: signon.Welcome{Lobby: "203.0.113.10:13724", Game: "192.168.1.1:13730"},
			wantOK:  false,
		},
		{
			name:    "remote CGNAT rejected",
			reached: remote,
			welcome: signon.Welcome{Lobby: "100.64.0.1:13724", Game: "203.0.113.10:13730"},
			wantOK:  false,
		},
		{
			name:    "remote link-local rejected",
			reached: remote,
			welcome: signon.Welcome{Lobby: "169.254.169.254:80", Game: "203.0.113.10:13730"},
			wantOK:  false,
		},
		{
			name:    "remote unspecified rejected",
			reached: remote,
			welcome: signon.Welcome{Lobby: "0.0.0.0:13724", Game: "203.0.113.10:13730"},
			wantOK:  false,
		},
		{
			name:    "LAN server matching reached allowed",
			reached: lan,
			welcome: signon.Welcome{Lobby: "10.0.0.7:13724", Game: "10.0.0.7:13730"},
			wantOK:  true,
		},
		{
			name:    "LAN server different private IP rejected",
			reached: lan,
			welcome: signon.Welcome{Lobby: "10.0.0.8:13724", Game: "10.0.0.7:13730"},
			wantOK:  false,
		},
		{
			name:    "LAN server loopback rejected",
			reached: lan,
			welcome: signon.Welcome{Lobby: "127.0.0.1:13724", Game: "10.0.0.7:13730"},
			wantOK:  false,
		},
		{
			name:    "loopback server allows loopback and thisPC",
			reached: loop,
			welcome: signon.Welcome{Lobby: "127.0.0.1:13724", Game: "192.168.1.50:13730"},
			wantOK:  true,
		},
		{
			name:    "loopback server rejects unrelated private IP",
			reached: loop,
			welcome: signon.Welcome{Lobby: "127.0.0.1:13724", Game: "10.0.0.8:13730"},
			wantOK:  false,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg, err := opts.joinConfig("client.exe", "openwatch.dll", "", "enUS", tc.welcome, tc.reached)
			if tc.wantOK && err != nil {
				t.Fatalf("joinConfig(%+v, %v) failed: %v", tc.welcome, tc.reached, err)
			}
			if !tc.wantOK && err == nil {
				t.Fatalf("joinConfig(%+v, %v) unexpectedly allowed: %+v", tc.welcome, tc.reached, cfg.Request.Allow)
			}
		})
	}
}

func TestFormatVerifyProgressEdgeCases(t *testing.T) {
	msgGB, fracGB := formatVerifyProgress(cleanpolicy.VerifyProgress{DoneBytes: 5 << 30, TotalBytes: 20 << 30, DoneFiles: 4, TotalFiles: 20})
	if !strings.Contains(msgGB, "5.0 / 20.0 GB") || !strings.Contains(msgGB, "25%") || fracGB < 0.24 || fracGB > 0.26 {
		t.Fatalf("GB format = %q (frac=%v)", msgGB, fracGB)
	}
	// 25 GB minus 1024 B must not prematurely round to 100% or float32 1.0.
	msgNearDone, fracNearDone := formatVerifyProgress(cleanpolicy.VerifyProgress{DoneBytes: (25 << 30) - 1024, TotalBytes: 25 << 30, DoneFiles: 19, TotalFiles: 20})
	if !strings.Contains(msgNearDone, "99%") || fracNearDone >= 1 {
		t.Fatalf("near-done 25 GB rounded prematurely: %q (frac=%v)", msgNearDone, fracNearDone)
	}
	// Bytes complete while trailing 0-byte file remains must still cap at 99%.
	msgTrailFile, fracTrailFile := formatVerifyProgress(cleanpolicy.VerifyProgress{DoneBytes: 500 << 10, TotalBytes: 500 << 10, DoneFiles: 3, TotalFiles: 4})
	if !strings.Contains(msgTrailFile, "500 / 500 KB") || !strings.Contains(msgTrailFile, "99%") || fracTrailFile >= 1 {
		t.Fatalf("trailing file capped format = %q (frac=%v)", msgTrailFile, fracTrailFile)
	}
	// Exact completion reaches 100% and 1.0.
	msgDone, fracDone := formatVerifyProgress(cleanpolicy.VerifyProgress{DoneBytes: 100 << 20, TotalBytes: 100 << 20, DoneFiles: 2, TotalFiles: 2})
	if !strings.Contains(msgDone, "100 / 100 MB") || !strings.Contains(msgDone, "100%") || fracDone != 1 {
		t.Fatalf("complete MB format = %q (frac=%v)", msgDone, fracDone)
	}
	// Zero-byte files fall back to file counts.
	msgFiles, fracFiles := formatVerifyProgress(cleanpolicy.VerifyProgress{DoneFiles: 3, TotalFiles: 4})
	if !strings.Contains(msgFiles, "3/4 files") || !strings.Contains(msgFiles, "75%") || fracFiles < 0.74 || fracFiles > 0.76 {
		t.Fatalf("file format = %q (frac=%v)", msgFiles, fracFiles)
	}
	// Negative and empty inputs stay clamped and well-formed.
	msgNeg, fracNeg := formatVerifyProgress(cleanpolicy.VerifyProgress{DoneBytes: -10, TotalBytes: 20 << 30, DoneFiles: -1, TotalFiles: 4})
	if !strings.Contains(msgNeg, "0.0 / 20.0 GB") || fracNeg != 0 {
		t.Fatalf("negative input = %q (frac=%v)", msgNeg, fracNeg)
	}
	msgEmpty, fracEmpty := formatVerifyProgress(cleanpolicy.VerifyProgress{})
	if msgEmpty != "Verifying game files…" || fracEmpty != 0 {
		t.Fatalf("empty input = %q (frac=%v)", msgEmpty, fracEmpty)
	}
}

type singleRecord struct{ v srp.Verifier }

func (r singleRecord) FirstReply(string) (srp.Verifier, error) { return r.v, nil }

func TestRunJoinWithContentInvalidatesStaleSessionOnNoPolicy(t *testing.T) {
	savedID := launcher.DefaultIdentity()
	t.Cleanup(func() { launcher.SetDefaultIdentity(savedID) })

	root := t.TempDir()
	gameDir := filepath.Join(root, "game")
	retailDir := filepath.Join(gameDir, "_retail_")
	if err := os.MkdirAll(retailDir, 0o700); err != nil {
		t.Fatal(err)
	}
	exeBytes := make([]byte, 512)
	copy(exeBytes[0:2], "MZ")
	binary.LittleEndian.PutUint32(exeBytes[0x3c:0x40], 0x80)
	copy(exeBytes[0x80:0x84], "PE\x00\x00")
	binary.LittleEndian.PutUint16(exeBytes[0x84:0x86], 0x8664)
	binary.LittleEndian.PutUint16(exeBytes[0x98:0x9a], 0x20b)
	exePath := filepath.Join(retailDir, "Overwatch.exe")
	if err := os.WriteFile(exePath, exeBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(exeBytes)
	launcher.SetDefaultIdentity(launcher.Identity{Size: int64(len(exeBytes)), SHA256: hex.EncodeToString(sum[:])})

	dllPath := filepath.Join(root, "openwatch.dll")
	if err := os.WriteFile(dllPath, []byte("stub"), 0o600); err != nil {
		t.Fatal(err)
	}

	v, err := srp.NewVerifier(rand.Reader, "Alice", []byte("pw"), srp.AbsoluteMinIterations)
	if err != nil {
		t.Fatal(err)
	}
	srv, err := signon.NewServer(signon.Config{
		Records: singleRecord{v},
		Welcome: func(_, _ string) signon.Welcome {
			return signon.Welcome{Lobby: "127.0.0.1:13724", Game: "127.0.0.1:13730"}
		},
		Channel: func(string, *signon.Channel) {},
		Policy:  func(string) ([]byte, error) { return []byte(`{"version":3}`), nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srvCtx, srvCancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = srv.Serve(srvCtx, ln)
	}()
	t.Cleanup(func() {
		srvCancel()
		<-done
	})

	sess, err := signon.SignIn(context.Background(), ln.Addr().String(), "Alice", []byte("pw"), signon.WithSRP(srp.WithMinIterations(srp.AbsoluteMinIterations)))
	if err != nil {
		t.Fatalf("SignIn: %v", err)
	}
	// Simulate server restart / session eviction before the player clicks Play.
	srv.End("Alice")

	ws := filepath.Join(root, "ws")
	var invalidated bool
	var failure string
	var steps []joinStep
	var out bytes.Buffer
	code := runJoinWithContent(
		[]string{ln.Addr().String(), "--account", "Alice", "--game", exePath, "--dll", dllPath},
		strings.NewReader(""), &out, &out,
		joinEnvironment{
			root:             ws,
			session:          sess,
			profilePrepared:  true,
			notice:           func(s joinStep, _ uint32) { steps = append(steps, s) },
			onSessionInvalid: func() { invalidated = true },
			onFailure:        func(msg string) { failure = msg },
		},
	)
	if code == 0 {
		t.Fatal("expected non-zero exit when server refuses stale session policy")
	}
	if !invalidated {
		t.Fatalf("onSessionInvalid was not called on ErrNoPolicy (log:\n%s)", out.String())
	}
	if !strings.Contains(failure, "Sign in again") || strings.Contains(failure, root) {
		t.Fatalf("unexpected failure summary: %q", failure)
	}
	if len(steps) < 2 || steps[0] != gameVerified || steps[1] != policyFetching {
		t.Fatalf("unexpected steps: %v", steps)
	}
}

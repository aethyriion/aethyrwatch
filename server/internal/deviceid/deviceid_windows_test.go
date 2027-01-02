// SPDX-FileCopyrightText: Copyright (C) 2026 OpenWatch Team
// SPDX-License-Identifier: LicenseRef-OpenWatch-Snapshot-1.0

//go:build windows

package deviceid

import (
	"crypto/rand"
	"encoding/hex"
	"syscall"
	"testing"
	"unsafe"
)

var procRegDeleteKeyW = advapi32.NewProc("RegDeleteKeyW")

func isolateInstallShadowForTest(t *testing.T) func() {
	t.Helper()
	var suffix [8]byte
	if _, err := rand.Read(suffix[:]); err != nil {
		t.Fatal(err)
	}
	prev := installRegKey
	testKey := `Software\OpenWatch\TestDeviceID_` + hex.EncodeToString(suffix[:])
	installRegKey = testKey
	return func() {
		if p, err := syscall.UTF16PtrFromString(testKey); err == nil && procRegDeleteKeyW.Find() == nil {
			_, _, _ = procRegDeleteKeyW.Call(uintptr(syscall.HKEY_CURRENT_USER), uintptr(unsafe.Pointer(p)))
		}
		installRegKey = prev
	}
}

func testParseSMBIOSHelper(t *testing.T, raw []byte, wantUUID, wantSys, wantBoard string) {
	t.Helper()
	gotUUID, gotSys, gotBoard := parseSMBIOS(raw)
	if gotUUID != wantUUID || gotSys != wantSys || gotBoard != wantBoard {
		t.Fatalf("parseSMBIOS = (%q, %q, %q), want (%q, %q, %q)", gotUUID, gotSys, gotBoard, wantUUID, wantSys, wantBoard)
	}
}

func TestWindowsInstallSecretShadowCopyRecovery(t *testing.T) {
	restore := isolateInstallShadowForTest(t)
	defer restore()

	dir1 := t.TempDir()
	sig1 := Collect(dir1)
	if len(sig1[BucketInstall]) != 64 {
		t.Fatalf("missing BucketInstall in dir1: %q", sig1[BucketInstall])
	}

	// Simulate deleting the launcher folder by collecting into a brand-new empty directory.
	// The HKCU shadow copy must recover the exact same install secret.
	dir2 := t.TempDir()
	sig2 := Collect(dir2)
	if sig2[BucketInstall] != sig1[BucketInstall] {
		t.Fatalf("shadow copy recovery failed: dir1=%q dir2=%q", sig1[BucketInstall], sig2[BucketInstall])
	}
}

func TestWindowsDPAPIRoundTrip(t *testing.T) {
	if isWine() {
		t.Skip("DPAPI skipped under Wine")
	}
	seed := make([]byte, seedLen)
	if _, err := rand.Read(seed); err != nil {
		t.Fatal(err)
	}
	blob := encodeSeedBlob(seed)
	if string(blob[:len(seedMagicDPAPI)]) != seedMagicDPAPI {
		t.Fatalf("expected DPAPI magic prefix %q, got %q", seedMagicDPAPI, string(blob[:len(seedMagicDPAPI)]))
	}
	got, ok := decodeSeedBlob(blob)
	if !ok || hex.EncodeToString(got) != hex.EncodeToString(seed) {
		t.Fatalf("DPAPI roundtrip mismatch: ok=%v", ok)
	}
}

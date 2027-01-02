// SPDX-FileCopyrightText: Copyright (C) 2026 OpenWatch Team
// SPDX-License-Identifier: LicenseRef-OpenWatch-Snapshot-1.0

package deviceid

import (
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"runtime"
	"testing"
)

func TestIsPlaceholder(t *testing.T) {
	bad := []string{
		"",
		"   ",
		"abc123",
		"00000000-0000-0000-0000-000000000000",
		"ffffffff-ffff-ffff-ffff-ffffffffffff",
		"FFFFFFFF-FFFF-FFFF-FFFF-FFFFFFFFFFFF",
		"03000200-0400-0500-0006-000700080009",
		"{03000200-0400-0500-0006-000700080009}",
		"Default string",
		"To be filled by O.E.M.",
		"TO BE FILLED BY OEM",
		"System Serial Number",
		"Base Board Serial Number",
		"None",
		"Unknown",
		"Not Specified",
		"123456789",
		"0123456789abcdef",
		"xxxxxxxxxxxx",
		// Real-world OEM motherboard defaults and underscore/dash/dot variants (M1)
		"00020003-0004-0005-0006-000700080009",
		"00020003000400050006000700080009",
		"{00020003-0004-0005-0006-000700080009}",
		"BSN12345678901234567",
		"bsn12345678901234567",
		"MB-1234567890",
		"mb-1234567890",
		"ToBeFilledByOEM",
		"to_be_filled_by_o.e.m.",
		"TO_BE_FILLED_BY_O.E.M.",
		"filled_by_o.e.m.",
		"defaultstring",
		"default_string",
		"Default-String",
		"systemserialnumber",
		"system_serial_number",
		"baseboardserialnumber",
		"baseboard_serial_number",
		"Base_Board_Serial_Number",
		"chassisserialnumber",
		"chassis_serial_number",
		"notpresent",
		"not_present",
		"notset",
		"not_set",
		"00000000-0000-0000-0000-000000000001",
		"{00000000-0000-0000-0000-000000000001}",
		"00000000000000000000000000000001",
	}
	for _, s := range bad {
		if !IsPlaceholder(s) {
			t.Errorf("IsPlaceholder(%q) = false, want true", s)
		}
	}

	good := []string{
		"4c4c4544-0046-3510-8053-b8c04f323433",
		"a7f2b1c9-4e11-4d89-93a0-1b2c3d4e5f60",
		"PF2AB91C",
		"mg:a7f2b1c9-4e11-4d89-93a0-1b2c3d4e5f60|vol:9e4a12bc",
		"uuid:4c4c4544-0046-3510-8053-b8c04f323433",
		"7f3e21b098a76c5d4e3f2a1b0c9d8e7f6a5b4c3d2e1f0a9b8c7d6e5f4a3b2c1d",
	}
	for _, s := range good {
		if IsPlaceholder(s) {
			t.Errorf("IsPlaceholder(%q) = true, want false", s)
		}
	}
}

func TestLocalTokensDeterministicAndUnlinkableAcrossRealms(t *testing.T) {
	realmA := make([]byte, 32)
	realmB := make([]byte, 32)
	for i := range realmA {
		realmA[i] = byte(i + 1)
		realmB[i] = byte(i + 101)
	}
	signals := map[int]string{
		BucketTPM:     "pcp:11223344556677889900aabbccddeeff11223344556677889900aabbccddeeff",
		BucketOS:      "mg:a7f2b1c9-4e11-4d89-93a0-1b2c3d4e5f60",
		BucketHW:      "uuid:4c4c4544-0046-3510-8053-b8c04f323433",
		BucketInstall: "99887766554433221100ffeeddccbbaa99887766554433221100ffeeddccbbaa",
	}
	// Uppercase / whitespace variant must produce identical tokens.
	signalsUpper := map[int]string{
		BucketTPM:     "  PCP:11223344556677889900AABBCCDDEEFF11223344556677889900AABBCCDDEEFF \n",
		BucketOS:      "MG:A7F2B1C9-4E11-4D89-93A0-1B2C3D4E5F60",
		BucketHW:      "UUID:4C4C4544-0046-3510-8053-B8C04F323433",
		BucketInstall: "99887766554433221100FFEEDDCCBBAA99887766554433221100FFEEDDCCBBAA",
	}

	tokA1 := ComputeLocalTokens(realmA, signals)
	tokA2 := ComputeLocalTokens(realmA, signalsUpper)
	tokB := ComputeLocalTokens(realmB, signals)

	if len(tokA1) != NumBuckets {
		t.Fatalf("got %d buckets, want %d", len(tokA1), NumBuckets)
	}
	for b := 0; b < NumBuckets; b++ {
		if len(tokA1[b]) != 64 {
			t.Fatalf("bucket %d token length = %d, want 64", b, len(tokA1[b]))
		}
		if tokA1[b] != tokA2[b] {
			t.Fatalf("bucket %d non-deterministic: %q vs %q", b, tokA1[b], tokA2[b])
		}
		if tokA1[b] == tokB[b] {
			t.Fatalf("bucket %d identical across distinct realms!", b)
		}
		if ComputeBanFingerprint(tokA1[b]) == ComputeBanFingerprint(tokB[b]) {
			t.Fatalf("bucket %d ban fingerprint identical across distinct realms!", b)
		}
	}

	// Placeholder signals and invalid bucket indices must be excluded.
	badSignals := map[int]string{
		BucketOS: "To be filled by O.E.M.",
		BucketHW: "03000200-0400-0500-0006-000700080009",
		99:       "valid-looking-string-12345678",
	}
	if got := ComputeLocalTokens(realmA, badSignals); got != nil {
		t.Fatalf("expected nil tokens for placeholders/invalid buckets, got %v", got)
	}
}

func TestPeerProofsBlindedAndVerified(t *testing.T) {
	peerRealm := make([]byte, 32)
	if _, err := rand.Read(peerRealm); err != nil {
		t.Fatal(err)
	}
	peerHex := hex.EncodeToString(peerRealm)
	nonce1 := make([]byte, 32)
	nonce2 := make([]byte, 32)
	if _, err := rand.Read(nonce1); err != nil {
		t.Fatal(err)
	}
	if _, err := rand.Read(nonce2); err != nil {
		t.Fatal(err)
	}

	signals := map[int]string{
		BucketOS:      "mg:a7f2b1c9-4e11-4d89-93a0-1b2c3d4e5f60",
		BucketHW:      "uuid:4c4c4544-0046-3510-8053-b8c04f323433",
		BucketInstall: "99887766554433221100ffeeddccbbaa99887766554433221100ffeeddccbbaa",
	}
	otherSignals := map[int]string{
		BucketOS:      "mg:11112222-3333-4444-5555-666677778888",
		BucketHW:      "uuid:99998888-7777-6666-5555-444433332222",
		BucketInstall: "00112233445566778899aabbccddeeff00112233445566778899aabbccddeeff",
	}

	peerTokens := ComputeLocalTokens(peerRealm, signals)
	banFPs := map[int]string{}
	for b, tok := range peerTokens {
		banFPs[b] = ComputeBanFingerprint(tok)
	}

	proofs1 := ComputePeerProofs(nonce1, map[string][]byte{peerHex: peerRealm}, signals)
	proofs2 := ComputePeerProofs(nonce2, map[string][]byte{peerHex: peerRealm}, signals)
	otherProofs := ComputePeerProofs(nonce1, map[string][]byte{peerHex: peerRealm}, otherSignals)

	for b, fp := range banFPs {
		p1 := proofs1[peerHex][b]
		p2 := proofs2[peerHex][b]
		if !VerifyPeerProof(nonce1, p1, fp) {
			t.Fatalf("bucket %d valid proof failed verification", b)
		}
		if VerifyPeerProof(nonce2, p1, fp) {
			t.Fatalf("bucket %d proof verified under wrong nonce", b)
		}
		if p1 == p2 {
			t.Fatalf("bucket %d proof identical across distinct nonces (correlatable!)", b)
		}
		if VerifyPeerProof(nonce1, otherProofs[peerHex][b], fp) {
			t.Fatalf("bucket %d unrelated device proof matched ban fingerprint", b)
		}
	}
}

func TestCollectWorksCleanlyWithoutAdmin(t *testing.T) {
	dir := t.TempDir()
	// On Windows, keep tests isolated from the host's live HKCU shadow key.
	restore := isolateInstallShadowForTest(t)
	defer restore()

	sig1 := Collect(dir)
	if len(sig1[BucketInstall]) != 64 {
		t.Fatalf("BucketInstall missing or invalid: %q", sig1[BucketInstall])
	}
	for b, v := range sig1 {
		if !ValidBucket(b) {
			t.Fatalf("invalid bucket %d returned", b)
		}
		if IsPlaceholder(v) {
			t.Fatalf("bucket %d (%s) returned placeholder value %q", b, BucketName(b), v)
		}
	}
	sig2 := Collect(dir)
	if sig1[BucketInstall] != sig2[BucketInstall] {
		t.Fatalf("BucketInstall not persistent across calls: %q vs %q", sig1[BucketInstall], sig2[BucketInstall])
	}
	if runtime.GOOS == "windows" {
		if sig1[BucketOS] == "" {
			t.Log("warning: BucketOS unavailable in this environment")
		}
		t.Logf("collected %d buckets on Windows (TPM=%v OS=%v HW=%v Install=%v)",
			len(sig1), sig1[BucketTPM] != "", sig1[BucketOS] != "", sig1[BucketHW] != "", sig1[BucketInstall] != "")
	}
}

func TestSMBIOSParserSafetyAndExtraction(t *testing.T) {
	if runtime.GOOS != "windows" {
		return
	}
	// Construct a minimal RawSMBIOSData table with Type 1 (UUID + Serial) and Type 2 (Board Serial) + Type 127.
	var table []byte
	// Type 1: length 27, handle 1, serial idx = 1 at offset 7, UUID at 8..24.
	t1 := make([]byte, 27)
	t1[0] = 1
	t1[1] = 27
	t1[7] = 1 // string 1 = system serial
	// UUID bytes for 4c4c4544-0046-3510-8053-b8c04f323433 (SMBIOS 2.6+ LE first 3 fields)
	binary.LittleEndian.PutUint32(t1[8:12], 0x4c4c4544)
	binary.LittleEndian.PutUint16(t1[12:14], 0x0046)
	binary.LittleEndian.PutUint16(t1[14:16], 0x3510)
	binary.BigEndian.PutUint16(t1[16:18], 0x8053)
	copy(t1[18:24], []byte{0xb8, 0xc0, 0x4f, 0x32, 0x34, 0x33})
	table = append(table, t1...)
	table = append(table, []byte("SYS-99887766\x00\x00")...)

	// Type 2: length 15, board serial idx = 1 at offset 7.
	t2 := make([]byte, 15)
	t2[0] = 2
	t2[1] = 15
	t2[7] = 1
	table = append(table, t2...)
	table = append(table, []byte("BRD-11223344\x00\x00")...)

	// Type 127: End-of-table (no strings: double NUL).
	table = append(table, 127, 4, 0, 0, 0, 0)

	raw := make([]byte, 8+len(table))
	raw[1] = 3
	raw[2] = 0
	binary.LittleEndian.PutUint32(raw[4:8], uint32(len(table)))
	copy(raw[8:], table)

	testParseSMBIOSHelper(t, raw, "4c4c4544-0046-3510-8053-b8c04f323433", "SYS-99887766", "BRD-11223344")
	// Corrupt/truncated inputs must never panic.
	testParseSMBIOSHelper(t, nil, "", "", "")
	testParseSMBIOSHelper(t, []byte{1, 2, 3}, "", "", "")
	testParseSMBIOSHelper(t, []byte{0, 3, 0, 0, 0xff, 0, 0, 0, 1, 2, 0, 0}, "", "", "")
}

func TestBuildOSBucketAndTPMEKAllZeroRejection(t *testing.T) {
	// Standalone volume serial (e.g. Wine / VM without MachineGuid or MachineId) must never emit BucketOS.
	if got := buildOSBucket("", "", 0x9e4a12bc, true); got != "" {
		t.Fatalf("standalone vol emitted BucketOS = %q, want empty", got)
	}
	if got := buildOSBucket("00000000-0000-0000-0000-000000000000", "default_string", 0x9e4a12bc, true); got != "" {
		t.Fatalf("placeholder MachineGuid/MachineId with vol emitted BucketOS = %q, want empty", got)
	}
	// Placeholder volume serial (e.g. 0x12345678 or 0x00000000) is omitted even when MachineGuid is valid.
	validMG := "a7f2b1c9-4e11-4d89-93a0-1b2c3d4e5f60"
	if got := buildOSBucket("{"+validMG+"}", "", 0x12345678, true); got != "mg:"+validMG {
		t.Fatalf("placeholder vol not filtered: got %q, want %q", got, "mg:"+validMG)
	}
	// Non-placeholder MachineGuid + non-placeholder vol produces both parts.
	if got := buildOSBucket(validMG, "", 0x9e4a12bc, true); got != "mg:"+validMG+"|vol:9e4a12bc" {
		t.Fatalf("valid mg+vol = %q, want %q", got, "mg:"+validMG+"|vol:9e4a12bc")
	}
	// Non-placeholder MachineId alone suffices.
	validSQM := "4c4c4544-0046-3510-8053-b8c04f323433"
	if got := buildOSBucket("", validSQM, 0x9e4a12bc, true); got != "sqm:"+validSQM+"|vol:9e4a12bc" {
		t.Fatalf("valid sqm+vol = %q, want %q", got, "sqm:"+validSQM+"|vol:9e4a12bc")
	}

	// All-zero or empty TPM EK byte slices must be rejected before SHA-256 hashing.
	if got := hashTPMEK("pcp:", nil); got != "" {
		t.Fatalf("nil EK hashed to %q, want empty", got)
	}
	if got := hashTPMEK("pcp:", make([]byte, 64)); got != "" {
		t.Fatalf("all-zero EK hashed to %q, want empty", got)
	}
	nonZero := make([]byte, 64)
	nonZero[63] = 1
	if got := hashTPMEK("tbs:", nonZero); len(got) != len("tbs:")+64 {
		t.Fatalf("non-zero EK hash = %q, want tbs:<64-hex>", got)
	}
}

// SPDX-FileCopyrightText: Copyright (C) 2026 OpenWatch Team
// SPDX-License-Identifier: LicenseRef-OpenWatch-Snapshot-1.0

package lobby

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"openwatch/internal/jamcodec"
)

// makeReleasePEForTest builds a synthetic x64 PE image with distinct timestamp, checksum, entry bytes, and OwCommit.
func makeReleasePEForTest(ts, checkSum uint32, entrySeed byte, commit string) []byte {
	entry := make([]byte, 32)
	for i := range entry {
		entry[i] = entrySeed + byte(i)
	}
	raw := makeSyntheticPE64ForTest(entry, commit)
	binary.LittleEndian.PutUint32(raw[0x88:0x8C], ts)
	binary.LittleEndian.PutUint32(raw[0x98+64:0x98+68], checkSum)
	return raw
}

func stampToModuleReport(stamp ModuleStamp, dllFile string) jamcodec.Message {
	secs := make([]jamcodec.Message, len(stamp.Sections))
	for i, s := range stamp.Sections {
		secs[i] = jamcodec.Message{
			"name":            s.Name,
			"virtualSize":     s.VirtualSize,
			"characteristics": s.Characteristics,
		}
	}
	return jamcodec.Message{
		"kind":          "module",
		"machine":       stamp.Machine,
		"timeDateStamp": stamp.TimeDateStamp,
		"sizeOfImage":   stamp.SizeOfImage,
		"checkSum":      stamp.CheckSum,
		"majorLinker":   stamp.MajorLinker,
		"minorLinker":   stamp.MinorLinker,
		"sectionsCount": stamp.SectionsCount,
		"entryBytes":    stamp.EntryBytes,
		"entryHash":     uint64(1),
		"sections":      secs,
		"dllFile":       dllFile,
	}
}

func TestMultiVersionModuleManifestTagsThreeReleasesAndFlagsTampered(t *testing.T) {
	dir := t.TempDir()
	specs := []struct {
		file     string
		ts       uint32
		checkSum uint32
		seed     byte
		commit   string
	}{
		{"v1015.dll", 0x67000015, 0x10150001, 0x11, "rel1015aaa"},
		{"v1016.dll", 0x67000016, 0x10160002, 0x22, "rel1016bbb"},
		{"v1017.dll", 0x67000017, 0x10170003, 0x33, "rel1017ccc"},
	}

	var stamps []ModuleStamp
	for _, sp := range specs {
		p := filepath.Join(dir, sp.file)
		if err := os.WriteFile(p, makeReleasePEForTest(sp.ts, sp.checkSum, sp.seed, sp.commit), 0o600); err != nil {
			t.Fatal(err)
		}
		st, err := ReadModuleStamp(p, RoleOwnDLL)
		if err != nil {
			t.Fatalf("ReadModuleStamp(%s): %v", sp.file, err)
		}
		st.Name = defaultOwnDLLName
		stamps = append(stamps, st)
	}

	// Build a 4th tampered openwatch.dll not present in the manifest.
	tamperedPath := filepath.Join(dir, "tampered.dll")
	if err := os.WriteFile(tamperedPath, makeReleasePEForTest(0x67000099, 0x99999999, 0x77, "tampered99"), 0o600); err != nil {
		t.Fatal(err)
	}
	tampered, err := ReadModuleStamp(tamperedPath, RoleOwnDLL)
	if err != nil {
		t.Fatalf("ReadModuleStamp(tampered): %v", err)
	}

	manifestPath := filepath.Join(dir, "known-modules.json")
	raw, err := json.MarshalIndent(ModuleManifest{
		Version: ModuleManifestVersion,
		Modules: stamps,
	}, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(manifestPath, raw, 0o600); err != nil {
		t.Fatal(err)
	}

	loaded, err := LoadModuleManifest(manifestPath)
	if err != nil {
		t.Fatalf("LoadModuleManifest: %v", err)
	}
	if len(loaded) != 3 {
		t.Fatalf("loaded len = %d, want 3", len(loaded))
	}

	for i, want := range stamps {
		if !VerifyOwnDLLHash(loaded, want.SHA256) {
			t.Fatalf("release %d hash not verified by VerifyOwnDLLHash", i)
		}
		mod := stampToModuleReport(want, defaultOwnDLLName)
		rel, imp := tagReleaseModule(loaded, mod)
		if imp || rel == nil {
			t.Fatalf("release %d flagged impersonation=%v release=%v", i, imp, rel)
		}
		if rel["build"] != want.SHA256 || rel["commit"] != want.Commit || rel["role"] != RoleOwnDLL {
			t.Fatalf("release %d tag = %#v, want build=%s commit=%s", i, rel, want.SHA256, want.Commit)
		}
		if mod["release"] == nil || mod["impersonation"] != nil {
			t.Fatalf("release %d mod fields unexpected: %#v", i, mod)
		}
	}

	// 4th tampered DLL claiming openwatch.dll must be flagged as impersonation and fail SHA-256 verification.
	if VerifyOwnDLLHash(loaded, tampered.SHA256) {
		t.Fatal("VerifyOwnDLLHash accepted tampered openwatch.dll")
	}
	tamperedMod := stampToModuleReport(tampered, defaultOwnDLLName)
	rel, imp := tagReleaseModule(loaded, tamperedMod)
	if rel != nil || !imp || tamperedMod["impersonation"] != true {
		t.Fatalf("tampered openwatch.dll = (release=%#v, imp=%v, mod=%#v), want impersonation=true", rel, imp, tamperedMod)
	}
}

func TestSignedModuleManifestVerifyAndRejectTampering(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	otherPub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}

	dir := t.TempDir()
	p := filepath.Join(dir, defaultOwnDLLName)
	if err := os.WriteFile(p, makeReleasePEForTest(0x67000017, 0x12345678, 0x44, "signed1017"), 0o600); err != nil {
		t.Fatal(err)
	}
	st, err := ReadModuleStamp(p, RoleOwnDLL)
	if err != nil {
		t.Fatal(err)
	}

	signed, err := SignModuleManifest(priv, ModuleManifest{
		Version: ModuleManifestVersion,
		Modules: []ModuleStamp{st},
	})
	if err != nil {
		t.Fatalf("SignModuleManifest: %v", err)
	}
	if strings.Contains(string(signed), dir) {
		t.Fatalf("signed manifest leaked local build path %q", dir)
	}

	got, err := VerifySignedModuleManifest(pub, signed)
	if err != nil {
		t.Fatalf("VerifySignedModuleManifest: %v", err)
	}
	if len(got) != 1 || got[0].SHA256 != st.SHA256 || got[0].Commit != "signed1017" || got[0].Path != "" {
		t.Fatalf("verified stamps = %+v", got)
	}

	// Wrong public key fails.
	if _, err := VerifySignedModuleManifest(otherPub, signed); err == nil {
		t.Fatal("VerifySignedModuleManifest accepted wrong public key")
	}
	// Short public key fails cleanly without panicking.
	if _, err := VerifySignedModuleManifest(ed25519.PublicKey("short"), signed); err == nil {
		t.Fatal("VerifySignedModuleManifest accepted invalid key length")
	}

	// Tampered manifest bytes fail signature check.
	var env SignedModuleManifest
	if err := json.Unmarshal(signed, &env); err != nil {
		t.Fatal(err)
	}
	tamperedEnv := env
	tamperedEnv.Manifest = bytes.Replace(bytes.Clone(env.Manifest), []byte("signed1017"), []byte("signed9999"), 1)
	tamperedBytes, _ := json.Marshal(tamperedEnv)
	if _, err := VerifySignedModuleManifest(pub, tamperedBytes); err == nil {
		t.Fatal("VerifySignedModuleManifest accepted tampered manifest payload")
	}

	// Tampered signature byte fails.
	badSigEnv := env
	badSigEnv.Signature = bytes.Clone(env.Signature)
	badSigEnv.Signature[0] ^= 0xFF
	badSigBytes, _ := json.Marshal(badSigEnv)
	if _, err := VerifySignedModuleManifest(pub, badSigBytes); err == nil {
		t.Fatal("VerifySignedModuleManifest accepted flipped signature bit")
	}
}

func TestParseModuleManifestValidation(t *testing.T) {
	validSHA := strings.Repeat("a", 64)
	cases := []struct {
		name string
		raw  string
	}{
		{"empty", ``},
		{"bad-json", `{`},
		{"wrong-version", `{"version":2,"modules":[]}`},
		{"missing-name", `{"version":1,"modules":[{"role":"own-dll","sha256":"` + validSHA + `"}]}`},
		{"bad-role", `{"version":1,"modules":[{"name":"openwatch.dll","role":"unknown","sha256":"` + validSHA + `"}]}`},
		{"short-sha", `{"version":1,"modules":[{"name":"openwatch.dll","role":"own-dll","sha256":"abcd"}]}`},
		{"nonhex-sha", `{"version":1,"modules":[{"name":"openwatch.dll","role":"own-dll","sha256":"` + strings.Repeat("z", 64) + `"}]}`},
	}
	for _, tc := range cases {
		if _, err := ParseModuleManifest([]byte(tc.raw)); err == nil {
			t.Errorf("%s: expected error, got nil", tc.name)
		}
	}
}

func TestMergeKnownModulesDeduplicatesBySHA256(t *testing.T) {
	sha1 := strings.Repeat("1", 64)
	sha2 := strings.Repeat("2", 64)
	sha3 := strings.Repeat("3", 64)

	g1 := []ModuleStamp{
		{Name: "OpenWatch.dll", Role: RoleOwnDLL, Commit: "c1", SHA256: strings.ToUpper(sha1), Sections: []ModuleSection{{Name: ".text", VirtualSize: 1}}},
		{Name: "openwatch.dll", Role: RoleOwnDLL, Commit: "c2", SHA256: sha2},
	}
	g2 := []ModuleStamp{
		{Name: "openwatch.dll", Role: RoleOwnDLL, Commit: "c1-dup", SHA256: sha1},
		{Name: "openwatch.dll", Role: RoleOwnDLL, Commit: "c3", SHA256: sha3},
	}

	merged := MergeKnownModules(nil, g1, g2)
	if len(merged) != 3 {
		t.Fatalf("merged len = %d, want 3 (%+v)", len(merged), merged)
	}
	if merged[0].SHA256 != sha1 || merged[0].Commit != "c1" || merged[0].Name != "openwatch.dll" {
		t.Fatalf("merged[0] = %+v", merged[0])
	}
	if merged[1].SHA256 != sha2 || merged[2].SHA256 != sha3 {
		t.Fatalf("merged[1:] = %+v", merged[1:])
	}

	// Mutating original Sections must not mutate merged stamp.
	g1[0].Sections[0].VirtualSize = 999
	if merged[0].Sections[0].VirtualSize != 1 {
		t.Fatalf("MergeKnownModules aliased Sections slice")
	}
}

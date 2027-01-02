// SPDX-FileCopyrightText: Copyright (C) 2026 OpenWatch Team
// SPDX-License-Identifier: LicenseRef-OpenWatch-Snapshot-1.0

// Package deviceid collects local hardware and install signals and derives
// privacy-preserving, realm-scoped, anonymized device tokens and nonce-blinded
// federated ban-feed proofs without exposing raw hardware identifiers.
package deviceid

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"
)

// Bucket indices for the 4-bucket anonymized device identity model.
const (
	BucketTPM     = 0 // TPM 2.0 public endorsement key hash ("tpm_ek")
	BucketOS      = 1 // OS machine identifier + system volume serial ("os_id")
	BucketHW      = 2 // SMBIOS system UUID + baseboard/system serial ("hw_root")
	BucketInstall = 3 // Persistent CSPRNG launcher install secret ("install_secret")

	// NumBuckets is the total number of defined device identity buckets.
	NumBuckets = 4
)

const (
	localTokenDomain = "ow-dev-v1:"
	banFPDomain      = "ow-ban-v1:"
	seedFileName     = "device_seed.dat"
	seedLen          = 32
	seedMagicPlain   = "OWDP1"
)

// ValidBucket reports whether b is one of the 4 defined device buckets.
func ValidBucket(b int) bool {
	return b >= BucketTPM && b <= BucketInstall
}

// BucketName returns the canonical name for bucket b, or empty for unknown buckets.
func BucketName(b int) string {
	switch b {
	case BucketTPM:
		return "tpm_ek"
	case BucketOS:
		return "os_id"
	case BucketHW:
		return "hw_root"
	case BucketInstall:
		return "install_secret"
	default:
		return ""
	}
}

var exactPlaceholders = map[string]struct{}{
	"default string":                       {},
	"default":                              {},
	"to be filled by o.e.m.":               {},
	"to be filled by oem":                  {},
	"filled by o.e.m.":                     {},
	"system serial number":                 {},
	"system manufacturer":                  {},
	"system product name":                  {},
	"base board serial number":             {},
	"baseboard serial number":              {},
	"chassis serial number":                {},
	"serial number":                        {},
	"asset tag":                            {},
	"no asset tag":                         {},
	"none":                                 {},
	"unknown":                              {},
	"not specified":                        {},
	"not applicable":                       {},
	"not available":                        {},
	"unavailable":                          {},
	"undefined":                            {},
	"uninitialized":                        {},
	"n/a":                                  {},
	"empty":                                {},
	"invalid":                              {},
	"null":                                 {},
	"o.e.m.":                               {},
	"oem":                                  {},
	"standard":                             {},
	"generic":                              {},
	"placeholder":                          {},
	"test":                                 {},
	"sample":                               {},
	"12345678":                             {},
	"123456789":                            {},
	"1234567890":                           {},
	"0123456789":                           {},
	"0123456789abcdef":                     {},
	"abcdef1234567890":                     {},
	"03000200-0400-0500-0006-000700080009": {},
	"03000200040005000006000700080009":     {},
	"00020003-0004-0005-0006-000700080009": {},
	"00020003000400050006000700080009":     {},
	"00000000-0000-0000-0000-000000000001": {},
	"00000000000000000000000000000001":     {},
	"bsn12345678901234567":                 {},
	"mb-1234567890":                        {},
	"mb 1234567890":                        {},
	"mb1234567890":                         {},
	"tobefilledbyoem":                      {},
	"to be filled by o e m":                {},
	"filled by o e m":                      {},
	"o e m":                                {},
	"defaultstring":                        {},
	"systemserialnumber":                   {},
	"baseboardserialnumber":                {},
	"chassisserialnumber":                  {},
	"notpresent":                           {},
	"not present":                          {},
	"notset":                               {},
	"not set":                              {},
}

var placeholderSepReplacer = strings.NewReplacer("_", " ", "-", " ", ".", " ")

var placeholderSubstrings = []string{
	"to be filled by",
	"filled by o.e.m.",
	"filled by o e m",
	"default string",
	"system serial number",
	"base board serial number",
	"baseboard serial number",
	"chassis serial number",
	"not specified",
	"not applicable",
	"not available",
}

// IsPlaceholder reports whether s is empty, too short, all-repeated characters,
// or a known OEM/BIOS default placeholder string or UUID that must not be used
// as a hardware signal.
func IsPlaceholder(s string) bool {
	cleaned := strings.TrimSpace(strings.Trim(s, "\x00"))
	cleaned = strings.Trim(cleaned, "{}")
	cleaned = strings.TrimSpace(cleaned)
	if len(cleaned) < 8 {
		return true
	}
	low := strings.ToLower(cleaned)
	if _, bad := exactPlaceholders[low]; bad {
		return true
	}
	// Replace _, -, and . with spaces before normalizing whitespace runs so
	// variants like "to_be_filled_by_o.e.m.", "default_string", and
	// "system_serial_number" match phrase checks.
	collapsed := strings.Join(strings.Fields(placeholderSepReplacer.Replace(low)), " ")
	if _, bad := exactPlaceholders[collapsed]; bad {
		return true
	}
	for _, sub := range placeholderSubstrings {
		if strings.Contains(collapsed, sub) {
			return true
		}
	}
	stripped := stripSeparators(low)
	if len(stripped) < 8 {
		return true
	}
	if _, bad := exactPlaceholders[stripped]; bad {
		return true
	}
	if allSameByte(stripped) {
		return true
	}
	// Reject alternating 0x00/0xff-only hex strings and simple ascending hex/digit runs.
	if isSequentialDigitsOrHex(stripped) {
		return true
	}
	return false
}

func stripSeparators(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '-', ':', '_', ' ', '\t', '\r', '\n', '{', '}', '.':
			continue
		default:
			b.WriteByte(s[i])
		}
	}
	return b.String()
}

func allSameByte(s string) bool {
	if len(s) == 0 {
		return true
	}
	first := s[0]
	for i := 1; i < len(s); i++ {
		if s[i] != first {
			return false
		}
	}
	return true
}

func isSequentialDigitsOrHex(s string) bool {
	const seqDec = "0123456789012345678901234567890123456789"
	const seqHex = "0123456789abcdef0123456789abcdef0123456789abcdef"
	return strings.Contains(seqDec, s) || strings.Contains(seqHex, s)
}

func canonicalize(s string) string {
	cleaned := strings.TrimSpace(strings.Trim(s, "\x00"))
	return strings.ToLower(cleaned)
}

// isAllZeroBytes reports whether b is empty or contains only 0x00 bytes.
func isAllZeroBytes(b []byte) bool {
	for _, v := range b {
		if v != 0 {
			return false
		}
	}
	return true
}

// hashTPMEK hashes a TPM endorsement key blob after rejecting empty or all-zero slices.
func hashTPMEK(prefix string, raw []byte) string {
	if isAllZeroBytes(raw) {
		return ""
	}
	sum := sha256.Sum256(raw)
	return prefix + hex.EncodeToString(sum[:])
}

// buildOSBucket composes BucketOS from MachineGuid, SQM MachineId, and an optional
// system volume serial. At least one of MachineGuid or MachineId must be non-placeholder;
// standalone "vol:<8-hex>" values are never emitted so Wine/VM defaults cannot collide.
func buildOSBucket(mg, sqm string, vol uint32, hasVol bool) string {
	var parts []string
	if mg != "" {
		mg = strings.Trim(strings.TrimSpace(mg), "{}")
		if !IsPlaceholder(mg) {
			parts = append(parts, "mg:"+strings.ToLower(mg))
		}
	}
	if sqm != "" {
		sqm = strings.Trim(strings.TrimSpace(sqm), "{}")
		if !IsPlaceholder(sqm) {
			parts = append(parts, "sqm:"+strings.ToLower(sqm))
		}
	}
	if len(parts) == 0 {
		return ""
	}
	if hasVol {
		volHex := fmt.Sprintf("%08x", vol)
		if !IsPlaceholder(volHex) {
			parts = append(parts, "vol:"+volHex)
		}
	}
	return strings.Join(parts, "|")
}

// Collect gathers all available local hardware and install signals on this
// machine. It never fails hard: unavailable buckets are omitted, and
// BucketInstall is always populated.
func Collect(stateDir string) map[int]string {
	raw := collectPlatform(stateDir)
	out := make(map[int]string, len(raw))
	for b, v := range raw {
		if !ValidBucket(b) {
			continue
		}
		c := canonicalize(v)
		if IsPlaceholder(c) {
			continue
		}
		out[b] = c
	}
	return out
}

// ComputeLocalTokens derives per-realm HMAC-SHA256 anonymized tokens for each
// non-placeholder signal bucket:
//
//	hex(HMAC-SHA256(key=realmID, msg="ow-dev-v1:" + strconv.Itoa(b) + ":" + canonical))
func ComputeLocalTokens(realmID []byte, signals map[int]string) map[int]string {
	if len(realmID) == 0 || len(signals) == 0 {
		return nil
	}
	out := make(map[int]string, len(signals))
	for b, v := range signals {
		if !ValidBucket(b) {
			continue
		}
		c := canonicalize(v)
		if IsPlaceholder(c) {
			continue
		}
		mac := hmac.New(sha256.New, realmID)
		mac.Write([]byte(localTokenDomain + strconv.Itoa(b) + ":" + c))
		out[b] = hex.EncodeToString(mac.Sum(nil))
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// ComputeBanFingerprint computes the publishable ban-feed fingerprint for a
// single realm-scoped local token:
//
//	hex(SHA256("ow-ban-v1:" + localToken))
func ComputeBanFingerprint(localToken string) string {
	tok := canonicalize(localToken)
	if tok == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(banFPDomain + tok))
	return hex.EncodeToString(sum[:])
}

// ComputePeerProofs computes per-login nonce-blinded proofs for each subscribed
// peer realm:
//
//	hex(HMAC-SHA256(key=loginNonce, msg=ComputeBanFingerprint(localToken_peer[b])))
//
// Because each login uses a fresh random loginNonce, innocent players' proofs
// cannot be correlated across logins or across servers.
func ComputePeerProofs(loginNonce []byte, peerRealms map[string][]byte, signals map[int]string) map[string]map[int]string {
	if len(loginNonce) == 0 || len(peerRealms) == 0 || len(signals) == 0 {
		return nil
	}
	out := make(map[string]map[int]string, len(peerRealms))
	for realmHex, realmBytes := range peerRealms {
		keyHex := canonicalize(realmHex)
		if keyHex == "" || len(realmBytes) == 0 {
			continue
		}
		peerTokens := ComputeLocalTokens(realmBytes, signals)
		if len(peerTokens) == 0 {
			continue
		}
		bucketProofs := make(map[int]string, len(peerTokens))
		for b, tok := range peerTokens {
			fp := ComputeBanFingerprint(tok)
			if fp == "" {
				continue
			}
			mac := hmac.New(sha256.New, loginNonce)
			mac.Write([]byte(fp))
			bucketProofs[b] = hex.EncodeToString(mac.Sum(nil))
		}
		if len(bucketProofs) > 0 {
			out[keyHex] = bucketProofs
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// VerifyPeerProof checks in constant time whether proofHex equals
// hex(HMAC-SHA256(key=loginNonce, msg=banFPHex)).
func VerifyPeerProof(loginNonce []byte, proofHex, banFPHex string) bool {
	if len(loginNonce) == 0 {
		return false
	}
	proofBytes, err := hex.DecodeString(strings.TrimSpace(proofHex))
	if err != nil || len(proofBytes) != sha256.Size {
		return false
	}
	fp := canonicalize(banFPHex)
	if fp == "" {
		return false
	}
	mac := hmac.New(sha256.New, loginNonce)
	mac.Write([]byte(fp))
	return hmac.Equal(proofBytes, mac.Sum(nil))
}

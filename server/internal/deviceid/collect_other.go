// SPDX-FileCopyrightText: Copyright (C) 2026 OpenWatch Team
// SPDX-License-Identifier: LicenseRef-OpenWatch-Snapshot-1.0

//go:build !windows

package deviceid

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"

	"openwatch/internal/fileutil"
)

func collectPlatform(stateDir string) map[int]string {
	out := make(map[int]string, NumBuckets)
	if v := collectTPM(); v != "" {
		out[BucketTPM] = v
	}
	if v := collectOSBucket(); v != "" {
		out[BucketOS] = v
	}
	if v := collectHWBucket(); v != "" {
		out[BucketHW] = v
	}
	if v := collectInstallSecret(stateDir); v != "" {
		out[BucketInstall] = v
	}
	return out
}

func collectTPM() string {
	for _, path := range []string{
		"/sys/class/tpm/tpm0/ek_pub",
		"/sys/class/tpm/tpm0/pubek",
		"/sys/class/tpm/tpm0/device/pubek",
	} {
		data, err := os.ReadFile(path)
		if err != nil || len(data) < 32 {
			continue
		}
		trimmed := strings.TrimSpace(string(data))
		if trimmed == "" || IsPlaceholder(trimmed) {
			continue
		}
		sum := sha256.Sum256(data)
		return "tpm:" + hex.EncodeToString(sum[:])
	}
	return ""
}

func collectOSBucket() string {
	for _, path := range []string{"/etc/machine-id", "/var/lib/dbus/machine-id"} {
		data, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		id := strings.TrimSpace(string(data))
		if !IsPlaceholder(id) {
			return "mid:" + strings.ToLower(id)
		}
	}
	return ""
}

func collectHWBucket() string {
	var parts []string
	if data, err := os.ReadFile("/sys/class/dmi/id/product_uuid"); err == nil {
		u := strings.TrimSpace(string(data))
		if !IsPlaceholder(u) {
			parts = append(parts, "uuid:"+strings.ToLower(u))
		}
	}
	if data, err := os.ReadFile("/sys/class/dmi/id/board_serial"); err == nil {
		s := strings.TrimSpace(string(data))
		if !IsPlaceholder(s) {
			parts = append(parts, "board:"+strings.ToLower(s))
		}
	}
	return strings.Join(parts, "|")
}

func collectInstallSecret(stateDir string) string {
	seedPath := ""
	if stateDir != "" {
		seedPath = filepath.Join(stateDir, seedFileName)
		if raw, err := os.ReadFile(seedPath); err == nil {
			if len(raw) == len(seedMagicPlain)+seedLen && string(raw[:len(seedMagicPlain)]) == seedMagicPlain {
				return hex.EncodeToString(raw[len(seedMagicPlain):])
			}
		}
	}
	seed := make([]byte, seedLen)
	if _, err := rand.Read(seed); err != nil {
		return ""
	}
	if seedPath != "" {
		if err := os.MkdirAll(filepath.Dir(seedPath), 0o700); err == nil {
			blob := make([]byte, len(seedMagicPlain)+seedLen)
			copy(blob, seedMagicPlain)
			copy(blob[len(seedMagicPlain):], seed)
			_ = fileutil.WriteAtomic(seedPath, blob, 0o600)
		}
	}
	return hex.EncodeToString(seed)
}

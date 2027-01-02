// SPDX-FileCopyrightText: Copyright (C) 2026 OpenWatch Team
// SPDX-License-Identifier: LicenseRef-OpenWatch-Snapshot-1.0

//go:build owclient

package main

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
)

var (
	wineDetectOnce sync.Once
	wineDetected   bool
)

// runningUnderWine reports whether the launcher is running under Wine or Proton (via ntdll!wine_get_version).
func runningUnderWine() bool {
	wineDetectOnce.Do(func() {
		wineDetected = syscall.NewLazyDLL("ntdll.dll").NewProc("wine_get_version").Find() == nil
	})
	return wineDetected
}

// normalizeLauncherGamePath trims whitespace and accidental quotes, and under Wine/Proton translates
// pasted Linux absolute paths (such as /home/user/Games/Overwatch/...) into Z:\... when present.
func normalizeLauncherGamePath(raw string, underWine bool, stat func(string) (os.FileInfo, error)) string {
	trimmed := strings.TrimSpace(raw)
	if len(trimmed) >= 2 {
		if (trimmed[0] == '"' && trimmed[len(trimmed)-1] == '"') || (trimmed[0] == '\'' && trimmed[len(trimmed)-1] == '\'') {
			trimmed = strings.TrimSpace(trimmed[1 : len(trimmed)-1])
		}
	}
	if !underWine || trimmed == "" || !strings.HasPrefix(trimmed, "/") || strings.HasPrefix(trimmed, "//") {
		return trimmed
	}
	if stat != nil {
		if _, err := stat(trimmed); err == nil {
			return trimmed
		}
	}
	candidate := `Z:\` + filepath.FromSlash(strings.TrimPrefix(trimmed, "/"))
	if stat == nil {
		return candidate
	}
	if _, err := stat(candidate); err == nil {
		return candidate
	}
	return trimmed
}

// initialBrowseDir picks a helpful starting directory for the game file picker: the current game's folder
// when set, or the Linux user's Z:\home directory when running under Wine/Proton so players do not land
// inside the hidden Wine prefix.
func initialBrowseDir(currentPath string, underWine bool, stat func(string) (os.FileInfo, error)) string {
	if stat == nil {
		stat = os.Stat
	}
	if p := normalizeLauncherGamePath(currentPath, underWine, stat); p != "" {
		if info, err := stat(p); err == nil {
			if info.IsDir() {
				return p
			}
			dir := filepath.Dir(p)
			if dir != "" && dir != "." {
				return dir
			}
		} else {
			dir := filepath.Dir(p)
			if info, err := stat(dir); err == nil && info.IsDir() {
				return dir
			}
		}
	}
	if !underWine {
		return ""
	}
	for _, envName := range []string{"HOME", "WINEUSERNAME", "USER", "USERNAME"} {
		v := strings.TrimSpace(os.Getenv(envName))
		if v == "" {
			continue
		}
		var candidate string
		if strings.HasPrefix(v, "/") {
			candidate = `Z:\` + filepath.FromSlash(strings.TrimPrefix(v, "/"))
		} else {
			candidate = filepath.Join(`Z:\home`, v)
		}
		if info, err := stat(candidate); err == nil && info.IsDir() {
			return candidate
		}
	}
	if info, err := stat(`Z:\home`); err == nil && info.IsDir() {
		return `Z:\home`
	}
	return ""
}

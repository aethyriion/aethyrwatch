// SPDX-FileCopyrightText: Copyright (C) 2026 OpenWatch Team
// SPDX-License-Identifier: LicenseRef-OpenWatch-Snapshot-1.0

//go:build owclient

package main

import (
	"os"
	"path/filepath"
	"testing"

	"gioui.org/text"
)

func countShapedGlyphs(sh *text.Shaper, s string) (total, missing int) {
	sh.LayoutString(text.Parameters{
		PxPerEm:  14 << 6,
		MaxWidth: 2000,
	}, s)
	for {
		g, ok := sh.NextGlyph()
		if !ok {
			break
		}
		total++
		if g.ID == 0 {
			missing++
		}
	}
	return total, missing
}

func TestLauncherBaseEmbeddedFontsCoverNonCJKScripts(t *testing.T) {
	theme := newLauncherTheme()
	cases := []struct {
		name string
		text string
	}{
		{"English", "OpenWatch Play Settings Mods Wiki"},
		{"UISymbols", "· — • … →"},
		{"Russian", "Привет мир Кириллица"},
		{"RetroflexClick", "MINTJUULPODǃ"},
		{"Vietnamese", "Tiếng Việt Đồng Đội"},
		{"Greek", "Ελληνικά Αθήνα"},
		{"Arabic", "أوفرواتش العربية"},
		{"Thai", "โอเวอร์วอตช์ ภาษาไทย"},
	}
	for _, tc := range cases {
		total, missing := countShapedGlyphs(theme.Shaper, tc.text)
		if total == 0 {
			t.Fatalf("%s (%q): shaped 0 glyphs", tc.name, tc.text)
		}
		if missing != 0 {
			t.Fatalf("%s (%q): %d missing glyphs out of %d (expected 0 from embedded Go + Noto fonts)", tc.name, tc.text, missing, total)
		}
	}
}

func TestClassifyFallbackRunesAvoidsOSFontsForEmbeddedScripts(t *testing.T) {
	for _, sample := range []string{
		"OpenWatch Play 12345",
		"OpenWatch · Play — Settings → … •",
		"MINTJUULPODǃ",
		"Привет мир",
		"Tiếng Việt",
		"Ελληνικά",
		"أوفرواتش العربية",
		"โอเวอร์วอตช์ ภาษาไทย",
	} {
		if got := classifyFallbackRunes(sample, 0); got != 0 {
			t.Fatalf("classifyFallbackRunes(%q) = %d, want 0 (already covered by embedded fonts)", sample, got)
		}
	}

	if got := classifyFallbackRunes("오버워치", 0); got != fallbackHangul {
		t.Fatalf("Korean mask = %d, want %d", got, fallbackHangul)
	}
	if got := classifyFallbackRunes("オーバーウォッチ", 0); got != fallbackKana {
		t.Fatalf("Japanese Kana mask = %d, want %d", got, fallbackKana)
	}
	if got := classifyFallbackRunes("守望先锋 鬥陣特攻", 0); got != fallbackHan {
		t.Fatalf("Chinese Han mask = %d, want %d", got, fallbackHan)
	}
	if got := classifyFallbackRunes("Player★Name", 0); got != fallbackSymbols {
		t.Fatalf("Symbol mask = %d, want %d", got, fallbackSymbols)
	}
	if got := classifyFallbackRunes("오버워치 オーバーウォッチ 守望先锋 ★", fallbackAll); got != 0 {
		t.Fatalf("mask with fallbackAll already loaded = %d, want 0", got)
	}
}

func TestLauncherAllowlistedFallbackIgnoresCorruptAndUnlistedFonts(t *testing.T) {
	dir := t.TempDir()
	// Simulate corrupt/unreadable or hostile font files (like Adobe Blank or cloud placeholders).
	for _, name := range []string{"AdobeBlank.ttf", "malgun.ttf", "YuGothR.ttc", "msyh.ttc", "seguisym.ttf"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("not a valid font file"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	loaded := loadAllowlistedFallbackFonts(fallbackAll, dir, false)
	if len(loaded) != 0 {
		t.Fatalf("expected 0 loaded faces from corrupt font dir, got %d", len(loaded))
	}
	// Embedded text must remain completely unaffected.
	u := newLauncherUI(t.TempDir(), "unused.exe")
	u.mergeFallbackFonts(fallbackAll, loaded)
	total, missing := countShapedGlyphs(u.theme.Shaper, "OpenWatch MINTJUULPODǃ Привет أوفرواتش ไทย")
	if total == 0 || missing != 0 {
		t.Fatalf("embedded fonts broken after corrupt fallback dir: total=%d missing=%d", total, missing)
	}
}

func TestLauncherLazyCJKFallbackCoversKoreanJapaneseChineseOnWindows(t *testing.T) {
	winFonts := defaultWindowsFontsDir()
	if _, err := os.Stat(filepath.Join(winFonts, "malgun.ttf")); err != nil {
		t.Skip("stock Windows CJK fonts not present in test environment")
	}

	u := newLauncherUI(t.TempDir(), "unused.exe")
	u.account.SetText("MINTJUULPODǃ")
	if got := u.detectNeededFallbackMask(); got != 0 {
		t.Fatalf("expected 0 fallback mask for MINTJUULPODǃ, got %d", got)
	}

	u.activity = "Players: 오버워치 オーバーウォッチ 守望先锋 鬥陣特攻 ★"
	need := u.detectNeededFallbackMask()
	if need != fallbackAll {
		t.Fatalf("expected fallbackAll (%d), got %d", fallbackAll, need)
	}

	loaded := loadAllowlistedFallbackFonts(need, winFonts, false)
	if len(loaded) == 0 {
		t.Fatalf("expected Windows allowlisted CJK/symbol fonts to load from %s", winFonts)
	}
	u.mergeFallbackFonts(need, loaded)
	if got := u.detectNeededFallbackMask(); got != 0 {
		t.Fatalf("expected 0 remaining fallback mask after merge, got %d", got)
	}

	samples := []struct {
		name string
		text string
	}{
		{"English", "OpenWatch Play"},
		{"Russian", "Привет мир"},
		{"RetroflexClick", "MINTJUULPODǃ"},
		{"Arabic", "أوفرواتش العربية"},
		{"Thai", "โอเวอร์วอตช์ ภาษาไทย"},
		{"Korean", "오버워치 한국어"},
		{"Japanese", "オーバーウォッチ 日本語"},
		{"SimpChinese", "守望先锋 简体中文"},
		{"TradChinese", "鬥陣特攻 繁體中文"},
		{"Symbols", "★ ♠ ♪"},
	}
	for _, tc := range samples {
		total, missing := countShapedGlyphs(u.theme.Shaper, tc.text)
		if total == 0 || missing != 0 {
			t.Fatalf("%s (%q): total=%d missing=%d after lazy allowlisted fallback", tc.name, tc.text, total, missing)
		}
	}
}

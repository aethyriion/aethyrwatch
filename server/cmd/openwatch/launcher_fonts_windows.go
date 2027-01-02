// SPDX-FileCopyrightText: Copyright (C) 2026 OpenWatch Team
// SPDX-License-Identifier: LicenseRef-OpenWatch-Snapshot-1.0

//go:build owclient

package main

import (
	_ "embed"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"unicode"

	"gioui.org/font/gofont"
	gioot "gioui.org/font/opentype"
	"gioui.org/text"
	"gioui.org/widget/material"
	fontapi "github.com/go-text/typesetting/font"
	gotextot "github.com/go-text/typesetting/font/opentype"
)

//go:embed fonts/NotoSans-Regular.ttf
var notoSansRegularTTF []byte

//go:embed fonts/NotoSansArabic-Regular.ttf
var notoSansArabicRegularTTF []byte

//go:embed fonts/NotoSansThai-Regular.ttf
var notoSansThaiRegularTTF []byte

type fontFallbackMask uint8

const (
	fallbackHangul  fontFallbackMask = 1 << iota // Korean Hangul
	fallbackKana                                 // Japanese Hiragana / Katakana
	fallbackHan                                  // Simplified & Traditional Chinese / Kanji
	fallbackSymbols                              // Other non-ASCII symbols/scripts not in Go + Noto base
	fallbackAll     = fallbackHangul | fallbackKana | fallbackHan | fallbackSymbols
)

type loadedFontFace struct {
	path string
	face text.FontFace
}

type launcherFontState struct {
	loaded  fontFallbackMask
	pending fontFallbackMask
	paths   map[string]bool
	faces   []text.FontFace
}

type parsedFontFace struct {
	ft *fontapi.Font
}

func (p parsedFontFace) Face() *fontapi.Face {
	return fontapi.NewFace(p.ft)
}

var (
	baseFontsOnce   sync.Once
	baseFontsCache  []text.FontFace
	baseCoverageSet []*fontapi.Font

	allowlistCacheMu sync.Mutex
	allowlistCache   = map[string]cachedFontLookup{}
)

type cachedFontLookup struct {
	face text.FontFace
	ok   bool
}

func initBaseLauncherFonts() {
	baseFontsOnce.Do(func() {
		col := append([]text.FontFace(nil), gofont.Collection()...)
		embedded := [][]byte{
			notoSansRegularTTF,
			notoSansArabicRegularTTF,
			notoSansThaiRegularTTF,
		}
		for _, raw := range embedded {
			if face, err := gioot.Parse(raw); err == nil {
				col = append(col, text.FontFace{Font: face.Font(), Face: face})
			}
		}
		seen := make(map[*fontapi.Font]bool, len(col))
		cov := make([]*fontapi.Font, 0, len(col))
		for _, ff := range col {
			if f := ff.Face.Face(); f != nil && f.Font != nil && !seen[f.Font] {
				seen[f.Font] = true
				cov = append(cov, f.Font)
			}
		}
		baseFontsCache = col
		baseCoverageSet = cov
	})
}

func baseLauncherFonts() []text.FontFace {
	initBaseLauncherFonts()
	return baseFontsCache
}

func baseEmbeddedCovers(r rune) bool {
	initBaseLauncherFonts()
	for _, ft := range baseCoverageSet {
		if _, ok := ft.NominalGlyph(r); ok {
			return true
		}
	}
	return false
}

func newLauncherShaper(extra []text.FontFace) *text.Shaper {
	base := baseLauncherFonts()
	col := make([]text.FontFace, 0, len(base)+len(extra))
	col = append(col, base...)
	col = append(col, extra...)
	// Always pass text.NoSystemFonts() so go-text/typesetting never scans Windows/Wine font directories:
	// Adobe Creative Cloud and stripped Wine/Proton prefixes can contain protected/empty/unreadable font files
	// that abort the directory scan or hijack the default face, making all launcher text invisible.
	return text.NewShaper(text.NoSystemFonts(), text.WithCollection(col))
}

func newLauncherTheme() *material.Theme {
	theme := material.NewTheme()
	theme.Shaper = newLauncherShaper(nil)
	theme.Palette.Fg = launcherColor(0xe5e5e5)
	theme.Palette.Bg = launcherColor(launcherSurface)
	theme.Palette.ContrastBg = launcherColor(launcherAccent)
	theme.Palette.ContrastFg = launcherColor(0xffffff)
	return theme
}

func hasNonASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return true
		}
	}
	return false
}

func classifyFallbackRunes(s string, already fontFallbackMask) fontFallbackMask {
	if already == fallbackAll || !hasNonASCII(s) {
		return 0
	}
	var need fontFallbackMask
	for _, r := range s {
		if r < 0x80 || unicode.IsSpace(r) || unicode.IsControl(r) || r == unicode.ReplacementChar {
			continue
		}
		if r == '\uFEFF' || r == '\u200B' || r == '\u200C' || r == '\u200D' || r == '\u200E' || r == '\u200F' {
			continue
		}
		if baseEmbeddedCovers(r) {
			continue
		}
		switch {
		case unicode.Is(unicode.Hangul, r):
			need |= fallbackHangul
		case unicode.Is(unicode.Hiragana, r) || unicode.Is(unicode.Katakana, r) ||
			(r >= 0x3040 && r <= 0x30FF) || (r >= 0x31F0 && r <= 0x31FF) || (r >= 0xFF65 && r <= 0xFF9F):
			need |= fallbackKana
		case unicode.Is(unicode.Han, r) || (r >= 0x3000 && r <= 0x303F) || (r >= 0xFF00 && r <= 0xFF64):
			need |= fallbackHan
		default:
			need |= fallbackSymbols
		}
		if (need | already) == fallbackAll {
			break
		}
	}
	return need &^ already
}

func defaultWindowsFontsDir() string {
	if windir := strings.TrimSpace(os.Getenv("WINDIR")); windir != "" {
		return filepath.Join(windir, "Fonts")
	}
	if root := strings.TrimSpace(os.Getenv("SystemRoot")); root != "" {
		return filepath.Join(root, "Fonts")
	}
	return `C:\Windows\Fonts`
}

// loadFirstFontFace opens a single allowlisted font file read-only and parses only face 0
// (avoiding full TTC expansion or directory scans). Missing/unreadable files return an error cleanly.
func loadFirstFontFace(path string) (text.FontFace, error) {
	key := strings.ToLower(filepath.Clean(path))
	allowlistCacheMu.Lock()
	if cached, found := allowlistCache[key]; found {
		allowlistCacheMu.Unlock()
		if !cached.ok {
			return text.FontFace{}, os.ErrNotExist
		}
		return cached.face, nil
	}
	allowlistCacheMu.Unlock()

	f, err := os.Open(path)
	if err != nil {
		allowlistCacheMu.Lock()
		allowlistCache[key] = cachedFontLookup{ok: false}
		allowlistCacheMu.Unlock()
		return text.FontFace{}, err
	}
	defer f.Close()

	lds, err := gotextot.NewLoaders(f)
	if err != nil || len(lds) == 0 {
		allowlistCacheMu.Lock()
		allowlistCache[key] = cachedFontLookup{ok: false}
		allowlistCacheMu.Unlock()
		if err == nil {
			err = fmt.Errorf("empty font collection %s", path)
		}
		return text.FontFace{}, err
	}
	ft, err := fontapi.NewFont(lds[0])
	if err != nil {
		allowlistCacheMu.Lock()
		allowlistCache[key] = cachedFontLookup{ok: false}
		allowlistCacheMu.Unlock()
		return text.FontFace{}, err
	}
	ff := text.FontFace{
		Font: gioot.DescriptionToFont(ft.Describe()),
		Face: parsedFontFace{ft: ft},
	}
	allowlistCacheMu.Lock()
	allowlistCache[key] = cachedFontLookup{face: ff, ok: true}
	allowlistCacheMu.Unlock()
	return ff, nil
}

func loadFirstAvailable(paths []string) (loadedFontFace, bool) {
	for _, p := range paths {
		if ff, err := loadFirstFontFace(p); err == nil {
			return loadedFontFace{path: strings.ToLower(filepath.Clean(p)), face: ff}, true
		}
	}
	return loadedFontFace{}, false
}

var linuxPanCJKPaths = []string{
	`Z:\usr\share\fonts\opentype\noto\NotoSansCJK-Regular.ttc`,
	`Z:\usr\share\fonts\noto-cjk\NotoSansCJK-Regular.ttc`,
	`Z:\usr\share\fonts\google-noto-cjk\NotoSansCJK-Regular.ttc`,
	`Z:\usr\share\fonts\google-noto-sans-cjk-fonts\NotoSansCJK-Regular.ttc`,
	`Z:\usr\share\fonts\truetype\noto\NotoSansCJK-Regular.ttc`,
	`Z:\usr\share\fonts\noto\NotoSansCJK-Regular.ttc`,
	`Z:\run\host\usr\share\fonts\opentype\noto\NotoSansCJK-Regular.ttc`,
	`Z:\run\host\usr\share\fonts\noto-cjk\NotoSansCJK-Regular.ttc`,
	`Z:\run\host\usr\share\fonts\google-noto-cjk\NotoSansCJK-Regular.ttc`,
}

var linuxSymbolPaths = []string{
	`Z:\usr\share\fonts\truetype\noto\NotoSansSymbols2-Regular.ttf`,
	`Z:\usr\share\fonts\noto\NotoSansSymbols2-Regular.ttf`,
	`Z:\usr\share\fonts\truetype\dejavu\DejaVuSans.ttf`,
	`Z:\usr\share\fonts\TTF\DejaVuSans.ttf`,
	`Z:\usr\share\fonts\dejavu\DejaVuSans.ttf`,
	`Z:\run\host\usr\share\fonts\truetype\dejavu\DejaVuSans.ttf`,
}

// loadAllowlistedFallbackFonts loads only strict built-in OS font paths for the requested script mask.
// It never walks directories and never touches %LOCALAPPDATA%\Microsoft\Windows\Fonts or Adobe fonts.
func loadAllowlistedFallbackFonts(mask fontFallbackMask, winFontsDir string, wine bool) []loadedFontFace {
	if mask == 0 {
		return nil
	}
	var out []loadedFontFace
	seen := make(map[string]bool)
	add := func(item loadedFontFace, ok bool) bool {
		if !ok || seen[item.path] {
			return ok
		}
		seen[item.path] = true
		out = append(out, item)
		return true
	}

	cjkCovered := false
	if wine && mask&(fallbackHangul|fallbackKana|fallbackHan) != 0 {
		if item, ok := loadFirstAvailable(linuxPanCJKPaths); ok {
			add(item, true)
			cjkCovered = true
		}
	}

	if winFontsDir != "" {
		join := func(names ...string) []string {
			paths := make([]string, len(names))
			for i, n := range names {
				paths[i] = filepath.Join(winFontsDir, n)
			}
			return paths
		}
		if !cjkCovered && mask&fallbackHangul != 0 {
			add(loadFirstAvailable(join("malgun.ttf", "gulim.ttc", "batang.ttc")))
		}
		if !cjkCovered && mask&fallbackKana != 0 {
			add(loadFirstAvailable(join("YuGothR.ttc", "meiryo.ttc", "msgothic.ttc")))
		}
		if !cjkCovered && mask&fallbackHan != 0 {
			// msyh.ttc (Microsoft YaHei) covers Simplified Chinese, Traditional Chinese, and common Kanji in one file.
			add(loadFirstAvailable(join("msyh.ttc", "msjh.ttc", "simsun.ttc", "mingliub.ttc", "simhei.ttf")))
		}
		if mask&fallbackSymbols != 0 {
			if !add(loadFirstAvailable(join("seguisym.ttf", "segoeui.ttf", "tahoma.ttf"))) && wine {
				add(loadFirstAvailable(linuxSymbolPaths))
			}
		}
	} else if wine && mask&fallbackSymbols != 0 {
		add(loadFirstAvailable(linuxSymbolPaths))
	}

	return out
}

func (u *launcherUI) detectNeededFallbackMask() fontFallbackMask {
	already := u.fonts.loaded | u.fonts.pending
	if already == fallbackAll {
		return 0
	}
	var need fontFallbackMask
	scan := func(s string) {
		if s == "" || (already|need) == fallbackAll {
			return
		}
		need |= classifyFallbackRunes(s, already|need)
	}
	scan(u.account.Text())
	scan(u.game.Text())
	scan(u.serverInput.Text())
	scan(u.serverName.Text())
	scan(u.launchArgs.Text())
	scan(u.cascPackInput.Text())
	scan(u.resPackageInput.Text())
	scan(u.status)
	scan(u.serverError)
	scan(u.activity)
	scan(u.identity.Account)
	scan(u.server)
	scan(u.savedGame)
	scan(u.savedCascPack)
	scan(u.savedResPackage)
	for _, s := range u.servers {
		if s == nil {
			continue
		}
		scan(s.label)
		scan(s.given)
		scan(s.address)
	}
	for addr, saved := range u.saved {
		scan(addr)
		scan(saved.Account)
	}
	return need
}

func (u *launcherUI) mergeFallbackFonts(mask fontFallbackMask, loaded []loadedFontFace) {
	u.fonts.pending &^= mask
	u.fonts.loaded |= mask
	if len(loaded) == 0 {
		return
	}
	if u.fonts.paths == nil {
		u.fonts.paths = make(map[string]bool, len(loaded))
	}
	added := false
	for _, item := range loaded {
		if u.fonts.paths[item.path] {
			continue
		}
		u.fonts.paths[item.path] = true
		u.fonts.faces = append(u.fonts.faces, item.face)
		added = true
	}
	if added {
		u.theme.Shaper = newLauncherShaper(u.fonts.faces)
	}
}

func (u *launcherUI) syncFallbackFonts() {
	need := u.detectNeededFallbackMask()
	if need == 0 {
		return
	}
	u.fonts.pending |= need
	winDir := defaultWindowsFontsDir()
	wine := runningUnderWine()
	go func(mask fontFallbackMask) {
		loaded := loadAllowlistedFallbackFonts(mask, winDir, wine)
		u.post(func() {
			u.mergeFallbackFonts(mask, loaded)
		})
	}(need)
}

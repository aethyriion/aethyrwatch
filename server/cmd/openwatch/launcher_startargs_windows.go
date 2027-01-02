// SPDX-FileCopyrightText: Copyright (C) 2026 OpenWatch Team
// SPDX-License-Identifier: LicenseRef-OpenWatch-Snapshot-1.0

//go:build owclient

package main

import (
	"errors"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/sys/windows"
)

func isValidTankRegion(v string) bool {
	switch strings.ToUpper(v) {
	case "US", "EU", "KR", "TW", "SG", "CN", "DEV":
		return true
	default:
		return false
	}
}

func isValidTankLocale(v string) bool {
	if len(v) != 4 {
		return false
	}
	for i := 0; i < 4; i++ {
		c := v[i]
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')) {
			return false
		}
	}
	return true
}

func isLookalikeDash(r rune) bool {
	switch r {
	case '\u2010', '\u2011', '\u2012', '\u2013', '\u2014', '\u2015', '\u2212', '\uFE58', '\uFE63', '\uFF0D':
		return true
	default:
		return false
	}
}

func isFlagLookalikeDash(arg string) (rune, bool) {
	first, _ := utf8.DecodeRuneInString(arg)
	if isLookalikeDash(first) {
		return first, true
	}
	// Japanese IME maps '-' to Katakana prolonged sound mark 'ー' (U+30FC). Flag it only when leading an ASCII flag name
	// so legitimate Katakana values (e.g., "ーテスト") are never rejected.
	if first == '\u30FC' {
		trimmed := strings.TrimLeft(arg, "\u30FC-")
		if trimmed != "" && ((trimmed[0] >= 'a' && trimmed[0] <= 'z') || (trimmed[0] >= 'A' && trimmed[0] <= 'Z')) {
			return first, true
		}
	}
	return 0, false
}

func isLookalikeEquals(r rune) bool {
	return r == '\uFF1D' || r == '\uFE66'
}

func isNonASCIIDoubleQuote(r rune) bool {
	switch r {
	case '\u201C', '\u201D', '\u201E', '\u00AB', '\u00BB', '\uFF02':
		return true
	default:
		return false
	}
}

func isNonASCIISingleOrCornerQuote(r rune) bool {
	switch r {
	case '\u2018', '\u2019', '\uFF07', '\u300C', '\u300D', '\u300E', '\u300F':
		return true
	default:
		return false
	}
}

func isZeroWidth(r rune) bool {
	switch r {
	case '\u200B', '\u200C', '\u200D', '\u2060', '\uFEFF':
		return true
	default:
		return false
	}
}

func isFullwidthASCII(r rune) bool {
	return (r >= '\uFF10' && r <= '\uFF19') || (r >= '\uFF21' && r <= '\uFF3A') || (r >= '\uFF41' && r <= '\uFF5A')
}

// launcherGameArgs uses Windows quoting without running a shell.
func launcherGameArgs(raw string) ([]string, error) {
	if strings.ContainsRune(raw, '\x00') {
		return nil, errors.New("launch arguments contain an invalid NUL character")
	}
	var command strings.Builder
	command.WriteString("client.exe ")
	runes := []rune(raw)
	quoted, backslashes := false, 0
	for i := 0; i < len(runes); i++ {
		r := runes[i]
		if isNonASCIIDoubleQuote(r) {
			return nil, fmt.Errorf("launch arguments contain a non-ASCII quote (%q); use standard ASCII double quotes (\")", string(r))
		}
		if r == '"' && backslashes%2 == 0 {
			// CommandLineToArgvW treats "" inside quotes as a literal '"' and exits quoted mode.
			if quoted && i+1 < len(runes) && runes[i+1] == '"' {
				command.WriteString(`""`)
				i++
				quoted = false
				backslashes = 0
				continue
			}
			quoted = !quoted
			command.WriteRune('"')
			backslashes = 0
			continue
		}
		if !quoted {
			if isZeroWidth(r) {
				// Preserve backslashes count because nothing is emitted to command.
				continue
			}
			if unicode.IsSpace(r) {
				r = ' '
			}
		}
		command.WriteRune(r)
		if r == '\\' {
			backslashes++
		} else {
			backslashes = 0
		}
	}
	if quoted {
		return nil, errors.New("close the double quote in launch arguments")
	}
	parsed, err := windows.DecomposeCommandLine(command.String())
	if err != nil {
		return nil, err
	}
	rest := parsed[1:]
	if len(rest) > 0 && !strings.HasPrefix(rest[0], "-") && strings.HasSuffix(strings.ToLower(rest[0]), ".exe") {
		rest = rest[1:]
	}
	if err := validateGameArgs(rest); err != nil {
		return nil, err
	}
	var args []string
	for _, arg := range rest {
		name, _, _ := strings.Cut(arg, "=")
		if strings.EqualFold(name, "--tank_Locale") {
			// The game's text language is explicit, so omit the automatic one.
			args = append(args, "--locale=none")
			break
		}
	}
	for _, arg := range rest {
		args = append(args, "--game-arg="+arg)
	}
	return args, nil
}

func validateGameArgs(rest []string) error {
	for i := 0; i < len(rest); i++ {
		arg := rest[i]
		if arg == "" {
			return errors.New("launch arguments contain an empty quoted argument")
		}
		first, _ := utf8.DecodeRuneInString(arg)
		last, _ := utf8.DecodeLastRuneInString(arg)
		if isZeroWidth(first) {
			return errors.New("launch arguments contain an invisible zero-width character inside quotes; retype the argument in plain ASCII")
		}
		if isNonASCIISingleOrCornerQuote(first) {
			return fmt.Errorf("launch arguments contain a non-ASCII quote (%q); use standard ASCII double quotes (\")", string(first))
		}
		if isNonASCIISingleOrCornerQuote(last) {
			return fmt.Errorf("launch arguments contain a non-ASCII quote (%q); use standard ASCII double quotes (\")", string(last))
		}
		if dash, ok := isFlagLookalikeDash(arg); ok {
			return fmt.Errorf("launch arguments contain a typographic or fullwidth dash (%q); use standard ASCII hyphens (--), for example --tank_Region=US", string(dash))
		}

		name, val, hasEq := strings.Cut(arg, "=")
		if strings.HasPrefix(name, "-") {
			for _, r := range name {
				switch {
				case isLookalikeDash(r) || r == '\u30FC':
					return fmt.Errorf("launch arguments contain a typographic or fullwidth dash (%q); use standard ASCII hyphens (--), for example --tank_Region=US", string(r))
				case isLookalikeEquals(r):
					return fmt.Errorf("launch arguments contain a fullwidth equals sign (%q); use standard ASCII '=', for example --tank_Region=US", string(r))
				case r == '\uFF3F':
					return fmt.Errorf("launch arguments contain a fullwidth underscore (%q); use standard ASCII '_', for example --tank_Region=US", string(r))
				case isFullwidthASCII(r):
					return fmt.Errorf("launch arguments contain fullwidth characters (%q); switch to standard ASCII input, for example --tank_Region=US", string(r))
				}
			}
		}
		if strings.EqualFold(name, "--BNetServer") || strings.EqualFold(name, "-BNetServer") {
			return errors.New("do not set --BNetServer in launch arguments; OpenWatch sets the sign-in server automatically")
		}

		dashes := len(name) - len(strings.TrimLeft(name, "-"))
		base := name[dashes:]
		lowBase := strings.ToLower(base)
		if !strings.HasPrefix(lowBase, "tank_") {
			continue
		}
		if dashes == 0 {
			if hasEq || lowBase == "tank_region" || lowBase == "tank_locale" || lowBase == "tank_audiolocale" {
				return fmt.Errorf("launch argument %q must start with two hyphens (--), for example --%s", arg, base)
			}
			continue
		}
		if dashes != 2 {
			return fmt.Errorf("launch argument %q must start with two hyphens (--), for example --%s", arg, base)
		}

		if hasEq {
			for _, r := range val {
				if isFullwidthASCII(r) {
					return fmt.Errorf("launch arguments contain fullwidth characters (%q); switch to standard ASCII input, for example --tank_Region=US", string(r))
				}
			}
			if strings.HasPrefix(val, "=") {
				cleaned := strings.TrimLeft(val, "=")
				if strings.EqualFold(name, "--tank_Region") && cleaned != "" && !isValidTankRegion(cleaned) {
					if strings.EqualFold(cleaned, "NA") {
						return fmt.Errorf("launch argument %q has extra '=' signs and uses unknown region %q; use a single '=' and US for Americas (for example, --tank_Region=US)", arg, cleaned)
					}
					return fmt.Errorf("launch argument %q has extra '=' signs and uses unknown region %q; use a single '=' with US, EU, KR, TW, SG, CN, or DEV", arg, cleaned)
				}
				if (strings.EqualFold(name, "--tank_Locale") || strings.EqualFold(name, "--tank_AudioLocale")) && cleaned != "" && !isValidTankLocale(cleaned) {
					noDash := strings.ReplaceAll(cleaned, "-", "")
					if noDash != cleaned && isValidTankLocale(noDash) {
						return fmt.Errorf("launch argument %q has extra '=' signs and a hyphenated language code; write %s=%s", arg, name, noDash)
					}
					return fmt.Errorf("launch argument %q has extra '=' signs and invalid language code %q; use a single '=' with a 4-letter code (for example, %s=enUS)", arg, cleaned, name)
				}
				if cleaned != "" {
					return fmt.Errorf("launch argument %q has extra '=' signs; use a single '=' (for example, %s=%s)", arg, name, cleaned)
				}
				return fmt.Errorf("launch argument %q has extra '=' signs; use a single '='", arg)
			}
			if strings.TrimSpace(val) == "" {
				return fmt.Errorf("launch argument %q is missing a value after '='", arg)
			}
		} else if i+1 < len(rest) && strings.HasPrefix(rest[i+1], "=") {
			return fmt.Errorf("launch argument %q must not have spaces around '='; write %s=<value> with a single '='", arg, name)
		}

		if strings.EqualFold(name, "--tank_Region") {
			regionVal := val
			if !hasEq {
				if i+1 >= len(rest) || strings.TrimSpace(rest[i+1]) == "" || strings.HasPrefix(rest[i+1], "-") {
					return fmt.Errorf("launch argument %q is missing a region value (use US, EU, KR, TW, SG, CN, or DEV)", arg)
				}
				i++
				regionVal = rest[i]
			}
			if !isValidTankRegion(regionVal) {
				if strings.EqualFold(regionVal, "NA") {
					return fmt.Errorf("launch argument %q uses unknown region %q; use US for Americas (for example, --tank_Region=US)", arg, regionVal)
				}
				return fmt.Errorf("launch argument %q uses unknown region %q (valid regions: US, EU, KR, TW, SG, CN, DEV)", arg, regionVal)
			}
			continue
		}
		if strings.EqualFold(name, "--tank_Locale") || strings.EqualFold(name, "--tank_AudioLocale") {
			localeVal := val
			if !hasEq {
				if i+1 >= len(rest) || strings.TrimSpace(rest[i+1]) == "" || strings.HasPrefix(rest[i+1], "-") {
					return fmt.Errorf("launch argument %q is missing a language value (for example, %s=enUS)", arg, name)
				}
				i++
				localeVal = rest[i]
			}
			if !isValidTankLocale(localeVal) {
				noDash := strings.ReplaceAll(localeVal, "-", "")
				if noDash != localeVal && isValidTankLocale(noDash) {
					return fmt.Errorf("launch argument %q uses hyphenated language code %q; write %s=%s without a hyphen", arg, localeVal, name, noDash)
				}
				return fmt.Errorf("launch argument %q uses invalid language code %q (use a 4-letter code such as enUS or zhCN)", arg, localeVal)
			}
		}
	}
	return nil
}

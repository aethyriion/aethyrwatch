// SPDX-FileCopyrightText: Copyright (C) 2026 OpenWatch Team
// SPDX-License-Identifier: LicenseRef-OpenWatch-Snapshot-1.0

//go:build owclient

package main

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"openwatch/internal/signon"
)

func TestLauncherGameArgumentsPassTextVoiceAndQuotedValues(t *testing.T) {
	raw := "--tank_Locale ruRU --tank_AudioLocale=enUS\n--name \"A B\""
	extra, err := launcherGameArgs(raw)
	if err != nil {
		t.Fatal(err)
	}
	options, err := parseJoin(append([]string{"127.0.0.1", "--account", "Player"}, extra...), t.Output())
	if err != nil {
		t.Fatal(err)
	}
	config, err := options.joinConfig("client.exe", "openwatch.dll", "", "enUS", signon.Welcome{Lobby: "127.0.0.1:1119", Game: "127.0.0.1:21120"})
	if err != nil {
		t.Fatal(err)
	}
	args, err := config.Arguments()
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"--tank_Locale", "ruRU", "--tank_AudioLocale=enUS", "--name", "A B"}
	if !reflect.DeepEqual(args[1:], want) {
		t.Fatalf("game args = %q, want %q", args, want)
	}
}

func TestLauncherGameArgumentsEndToEndWithBuildInfo(t *testing.T) {
	root := t.TempDir()
	retail := filepath.Join(root, "_retail_")
	if err := os.MkdirAll(retail, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".build.info"), []byte(
		"Branch!STRING:0|Active!DEC:1|Tags!STRING:0|Product!STRING:0\n"+
			"kr|1|enUS text?:zhCN text?|pro\n",
	), 0o600); err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(retail, "Overwatch.exe")
	welcome := signon.Welcome{Lobby: "127.0.0.1:1119", Game: "127.0.0.1:21120"}

	// Empty launch args: Chinese Windows user gets automatic --tank_Locale=zhCN and --tank_Region=US.
	extra, err := launcherGameArgs("")
	if err != nil || len(extra) != 0 {
		t.Fatalf("launcherGameArgs(\"\") = (%q, %v), want (nil, nil)", extra, err)
	}
	options, err := parseJoin([]string{"127.0.0.1", "--account", "Player"}, t.Output())
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := options.joinConfig(exe, "openwatch.dll", "", "zhCN", welcome)
	if err != nil {
		t.Fatal(err)
	}
	args, err := cfg.Arguments()
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"--tank_Locale=zhCN", "--tank_Region=US"}
	if !reflect.DeepEqual(args[1:], want) {
		t.Fatalf("default args = %q, want %q", args[1:], want)
	}

	// Explicit --tank_Region=EU suppresses automatic --tank_Region=US while keeping --tank_Locale=zhCN.
	extra, err = launcherGameArgs("--tank_Region=EU")
	if err != nil {
		t.Fatal(err)
	}
	options, err = parseJoin(append([]string{"127.0.0.1", "--account", "Player"}, extra...), t.Output())
	if err != nil {
		t.Fatal(err)
	}
	cfg, err = options.joinConfig(exe, "openwatch.dll", "", "zhCN", welcome)
	if err != nil {
		t.Fatal(err)
	}
	args, err = cfg.Arguments()
	if err != nil {
		t.Fatal(err)
	}
	want = []string{"--tank_Locale=zhCN", "--tank_Region=EU"}
	if !reflect.DeepEqual(args[1:], want) {
		t.Fatalf("override region args = %q, want %q", args[1:], want)
	}
}

func TestLauncherGameArgumentsRejectAnUnclosedQuote(t *testing.T) {
	if _, err := launcherGameArgs("--name \"missing"); err == nil {
		t.Fatal("accepted an unclosed quote")
	}
}

func TestLauncherGameArgumentsStripLeadingExecutable(t *testing.T) {
	got, err := launcherGameArgs(`GameClient.exe --windowed --name "A B"`)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"--game-arg=--windowed", "--game-arg=--name", "--game-arg=A B"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("args = %q, want %q", got, want)
	}

	// Quoted executable path with typographic dash in folder name strips cleanly.
	got, err = launcherGameArgs(`"C:\Games\OW — Old\Overwatch.exe" --tank_Region=US`)
	if err != nil {
		t.Fatalf("quoted exe with dash in folder failed: %v", err)
	}
	want = []string{"--game-arg=--tank_Region=US"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("args = %q, want %q", got, want)
	}

	// Bare executable alone leaves no custom game args.
	got, err = launcherGameArgs("Overwatch.exe")
	if err != nil || len(got) != 0 {
		t.Fatalf("launcherGameArgs(Overwatch.exe) = (%q, %v), want empty", got, err)
	}
}

func TestLauncherGameArgumentsRejectIMEPunctuationAndTankTypos(t *testing.T) {
	for _, tc := range []struct {
		name string
		raw  string
		want string
	}{
		{"em dash copied from mobile IME", "—tank_Region==US", "typographic or fullwidth dash"},
		{"double em dash", "——tank_Region=US", "typographic or fullwidth dash"},
		{"en dash", "–tank_Region=US", "typographic or fullwidth dash"},
		{"unicode hyphen", "\u2010\u2010tank_Region=US", "typographic or fullwidth dash"},
		{"non-breaking hyphen", "\u2011\u2011tank_Region=US", "typographic or fullwidth dash"},
		{"small hyphen-minus", "\uFE63\uFE63tank_Region=US", "typographic or fullwidth dash"},
		{"japanese IME prolonged sound mark", "ーーtank_Region=US", "typographic or fullwidth dash"},
		{"fullwidth hyphen", "－tank_Region=US", "typographic or fullwidth dash"},
		{"quoted em dash flag", "\"—tank_Region=US\"", "typographic or fullwidth dash"},
		{"quoted mixed ASCII and em dash flag", "\"-—tank_Region=US\"", "typographic or fullwidth dash"},
		{"quoted zero-width prefix flag", "\"\u200B--tank_Region=US\"", "zero-width"},
		{"backslash plus zero-width before quote", "a\\\u200B\"foo\" --tank_Region=MARS", "close the double quote"},
		{"quoted exe plus em dash flag", "\"C:\\Games\\Overwatch.exe\" —tank_Region=US", "typographic or fullwidth dash"},
		{"fullwidth equals", "--tank_Region＝US", "fullwidth equals"},
		{"small equals", "--tank_Region\uFE66US", "fullwidth equals"},
		{"quoted fullwidth equals flag", "\"--tank_Region＝US\"", "fullwidth equals"},
		{"fullwidth underscore", "--tank\uFF3FRegion=US", "fullwidth underscore"},
		{"quoted fullwidth underscore flag", "\"--tank\uFF3FRegion=US\"", "fullwidth underscore"},
		{"fullwidth ASCII letters", "--ｔａｎｋ_Region=US", "fullwidth characters"},
		{"quoted fullwidth region", "\"--tank_Region=ＵＳ\"", "fullwidth characters"},
		{"curly quotes", "--name “A B”", "non-ASCII quote"},
		{"fullwidth quotes", "--name ＂A B＂", "non-ASCII quote"},
		{"cjk corner quotes", "--name 「A B」", "non-ASCII quote"},
		{"mismatched closing curly quote", "--name \"foo”", "non-ASCII quote"},
		{"paired mismatched ASCII and curly quotes", "--tank_Locale=\"zhCN” --tank_AudioLocale=“enUS\"", "non-ASCII quote"},
		{"doubled quotes leaving unclosed quote", "--name \"a\"\"b\" --tank_Region=MARS", "close the double quote"},
		{"doubled quotes leaving unclosed quote after dash", "--name \"a\"\" — b\"", "close the double quote"},
		{"doubled quotes exposing typographic dash", "--name \"a\"\" —tank_Region=US", "typographic or fullwidth dash"},
		{"NUL byte", "--tank_Region=US\x00", "invalid NUL"},
		{"empty quoted arg", `""`, "empty quoted argument"},
		{"single dash tank_Region", "-tank_Region=US", "two hyphens"},
		{"single dash tank_Locale", "-tank_Locale=zhCN", "two hyphens"},
		{"triple dash tank_Region", "---tank_Region=US", "two hyphens"},
		{"dashless tank_Region", "tank_Region=US", "two hyphens"},
		{"BNetServer override", "--BNetServer=127.0.0.1:1119", "do not set --BNetServer"},
		{"double equals on tank_Region", "--tank_Region==US", "extra '=' signs"},
		{"triple equals empty", "--tank_Region===", "extra '=' signs"},
		{"double equals on tank_Region with NA", "--tank_Region==NA", "US for Americas"},
		{"double equals on tank_Locale", "--tank_Locale==zhCN", "extra '=' signs"},
		{"double equals on tank_Locale with hyphen", "--tank_Locale==zh-CN", "--tank_Locale=zhCN"},
		{"double equals on tank_AudioLocale", "--tank_AudioLocale==enUS", "extra '=' signs"},
		{"spaces around equals on tank_Region", "--tank_Region = US", "spaces around '='"},
		{"spaces around double equals on tank_Locale", "--tank_Locale == zhCN", "spaces around '='"},
		{"space before equals on tank_Locale", "--tank_Locale =zhCN", "spaces around '='"},
		{"spaces around equals on tank_AudioLocale", "--tank_AudioLocale = enUS", "spaces around '='"},
		{"space after equals on tank_Region", "--tank_Region= US", "missing a value"},
		{"empty value after equals", "--tank_Region=", "missing a value"},
		{"empty quoted value after equals", `--tank_Region=""`, "missing a value"},
		{"empty quoted space-separated region", `--tank_Region ""`, "missing a region value"},
		{"missing space-separated tank_Region value", "--tank_Region", "missing a region value"},
		{"missing tank_Region before next flag", "--tank_Region --tank_Locale=zhCN", "missing a region value"},
		{"NA instead of US", "--tank_Region=NA", "use US for Americas"},
		{"unknown region", "--tank_Region=MARS", "unknown region"},
		{"duplicate region with second invalid", "--tank_Region=US --tank_Region=MARS", "unknown region"},
		{"missing space-separated tank_Locale value", "--tank_Locale", "missing a language value"},
		{"empty quoted space-separated locale", `--tank_Locale ""`, "missing a language value"},
		{"hyphenated locale", "--tank_Locale=zh-CN", "--tank_Locale=zhCN"},
		{"region code passed as locale", "--tank_Locale=US", "invalid language code"},
		{"missing space-separated tank_AudioLocale value", "--tank_AudioLocale", "missing a language value"},
		{"hyphenated audio locale", "--tank_AudioLocale=en-US", "--tank_AudioLocale=enUS"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got, err := launcherGameArgs(tc.raw); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("launcherGameArgs(%q) = (%q, %v), want error containing %q", tc.raw, got, err, tc.want)
			}
		})
	}
}

func TestLauncherGameArgumentsNormalizeSpacesZeroWidthAndAcceptValidValues(t *testing.T) {
	// Whitespace-only input (including CJK/NBSP) returns no args.
	if got, err := launcherGameArgs(" \t\u00A0\u2003\u3000\r\n"); err != nil || len(got) != 0 {
		t.Fatalf("whitespace-only input = (%q, %v), want empty", got, err)
	}

	// Zero-width chars and Unicode spaces outside quotes normalize cleanly; typographic dash inside quotes stays intact.
	got, err := launcherGameArgs("\uFEFF\u200B--tank_Locale=zhCN\u3000--tank_Region=\"US\"\u2003\"--tank_AudioLocale=enUS\"\u00A0--name \"A — B\"")
	if err != nil {
		t.Fatalf("launcherGameArgs valid CJK-spaced args: %v", err)
	}
	want := []string{
		"--locale=none",
		"--game-arg=--tank_Locale=zhCN",
		"--game-arg=--tank_Region=US",
		"--game-arg=--tank_AudioLocale=enUS",
		"--game-arg=--name",
		"--game-arg=A — B",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("args = %q, want %q", got, want)
	}

	// Doubled quotes inside quoted arg matching CommandLineToArgvW (""" -> literal quote) works cleanly.
	got, err = launcherGameArgs(`--name """ --tank_Region=US`)
	if err != nil {
		t.Fatalf("doubled quote literal failed: %v", err)
	}
	want = []string{"--game-arg=--name", `--game-arg="`, "--game-arg=--tank_Region=US"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("doubled quote args = %q, want %q", got, want)
	}

	// Legitimate Japanese/CJK paths, Katakana prolonged sound mark 'ー', unquoted leading .exe paths with special
	// chars, and non-tank flag values with fullwidth text must NOT trigger false positives.
	for _, tc := range []struct {
		name string
		raw  string
		want []string
	}{
		{
			"Japanese Overwatch path with Katakana prolonged mark",
			`D:\オーバーウォッチ\_retail_\Overwatch.exe --tank_Region=US`,
			[]string{"--game-arg=--tank_Region=US"},
		},
		{
			"unquoted exe with em-dash and apostrophe in folder",
			`C:\Games\Bob’s—OW\Overwatch.exe --tank_Region=US`,
			[]string{"--game-arg=--tank_Region=US"},
		},
		{
			"unquoted exe with fullwidth folder name",
			`D:\ＯＷ\Overwatch.exe --tank_Region=US`,
			[]string{"--game-arg=--tank_Region=US"},
		},
		{
			"non-tank flags with Katakana, fullwidth, equals, and underscore values",
			`--log=C:\ユーザー\ow.log --name プレイヤー --title="A＝B" --label="A＿B" --tag="Ｐｌａｙｅｒ１" --jp "ーテスト"`,
			[]string{
				`--game-arg=--log=C:\ユーザー\ow.log`,
				"--game-arg=--name",
				"--game-arg=プレイヤー",
				"--game-arg=--title=A＝B",
				"--game-arg=--label=A＿B",
				"--game-arg=--tag=Ｐｌａｙｅｒ１",
				"--game-arg=--jp",
				"--game-arg=ーテスト",
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := launcherGameArgs(tc.raw)
			if err != nil {
				t.Fatalf("launcherGameArgs(%q) falsely rejected valid input: %v", tc.raw, err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("launcherGameArgs(%q) = %q, want %q", tc.raw, got, tc.want)
			}
		})
	}

	// All valid Tank region codes pass with '=' or space separation (case-insensitive).
	for _, raw := range []string{
		"--tank_Region=US",
		"--tank_region eu",
		"--TANK_REGION=KR",
		"--tank_Region=TW",
		"--tank_Region=SG",
		"--tank_Region=CN",
		"--tank_Region=DEV",
	} {
		if _, err := launcherGameArgs(raw); err != nil {
			t.Errorf("launcherGameArgs(%q) rejected valid region: %v", raw, err)
		}
	}
}

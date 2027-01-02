// SPDX-FileCopyrightText: Copyright (C) 2026 OpenWatch Team
// SPDX-License-Identifier: LicenseRef-OpenWatch-Snapshot-1.0

package launcher

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func makeBuildInfoInstall(t *testing.T, content string) string {
	t.Helper()
	root := t.TempDir()
	retail := filepath.Join(root, "_retail_")
	if err := os.MkdirAll(retail, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".build.info"), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return filepath.Join(retail, "Overwatch.exe")
}

func TestGameRegionDefaultsToUSOnGlobalInstallAndCNOnCNBranch(t *testing.T) {
	globalExe := makeBuildInfoInstall(t,
		"Branch!STRING:0|Active!DEC:1|Tags!STRING:0|Product!STRING:0\n"+
			"kr|1|DevReg KR? geoip-CN? enUS text?:zhCN text?|pro\n")
	if region, err := GameRegion(globalExe); err != nil || region != "US" {
		t.Fatalf("GameRegion(global kr with geoip-CN?) = (%q, %v), want (\"US\", nil)", region, err)
	}

	cnExe := makeBuildInfoInstall(t,
		"Branch!STRING:0|Active!DEC:1|Tags!STRING:0|Product!STRING:0\n"+
			"cn|1|CN? zhCN text?|pro\n")
	if region, err := GameRegion(cnExe); err != nil || region != "CN" {
		t.Fatalf("GameRegion(cn) = (%q, %v), want (\"CN\", nil)", region, err)
	}

	// CN sub-branch and Tags-only CN? region tag resolve to CN.
	cnBetaExe := makeBuildInfoInstall(t,
		"Branch!STRING:0|Active!DEC:1|Tags!STRING:0|Product!STRING:0\n"+
			"cn_beta|1|CN? zhCN text?|pro\n")
	if region, err := GameRegion(cnBetaExe); err != nil || region != "CN" {
		t.Fatalf("GameRegion(cn_beta) = (%q, %v), want (\"CN\", nil)", region, err)
	}
	tagsOnlyCNExe := makeBuildInfoInstall(t,
		"Tags!STRING:0\n"+
			"CN? zhCN text?\n")
	if region, err := GameRegion(tagsOnlyCNExe); err != nil || region != "CN" {
		t.Fatalf("GameRegion(tags-only CN?) = (%q, %v), want (\"CN\", nil)", region, err)
	}
	tagsOnlyGlobalExe := makeBuildInfoInstall(t,
		"Tags!STRING:0\n"+
			"geoip-CN? zhCN text?:enUS text?\n")
	if region, err := GameRegion(tagsOnlyGlobalExe); err != nil || region != "US" {
		t.Fatalf("GameRegion(tags-only global geoip-CN?) = (%q, %v), want (\"US\", nil)", region, err)
	}

	// UTF-8 BOM on column 0 (Branch) must not break CN classification.
	bomCNExe := makeBuildInfoInstall(t,
		"\uFEFFBranch!STRING:0|Active!DEC:1|Tags!STRING:0|Product!STRING:0\r\n"+
			"cn|1|CN? zhCN text?|pro\r\n")
	if region, err := GameRegion(bomCNExe); err != nil || region != "CN" {
		t.Fatalf("GameRegion(UTF-8 BOM cn) = (%q, %v), want (\"CN\", nil)", region, err)
	}

	// Multi-row .build.info picks active pro over prot regardless of row order, and skips truncated active rows.
	multiProtFirst := makeBuildInfoInstall(t,
		"Branch!STRING:0|Active!DEC:1|Tags!STRING:0|Product!STRING:0\n"+
			"cn|0|CN? zhCN text?|pro\n"+
			"cn|1|CN? zhCN text?|prot\n"+
			"us|1|enUS text?:zhCN text?|pro\n")
	if region, err := GameRegion(multiProtFirst); err != nil || region != "US" {
		t.Fatalf("GameRegion(prot before pro) = (%q, %v), want (\"US\", nil)", region, err)
	}
	multiProFirst := makeBuildInfoInstall(t,
		"Branch!STRING:0|Active!DEC:1|Tags!STRING:0|Product!STRING:0\n"+
			"us|1|enUS text?:zhCN text?|PRO\n"+
			"cn|1|CN? zhCN text?|prot\n"+
			"|1\n")
	if region, err := GameRegion(multiProFirst); err != nil || region != "US" {
		t.Fatalf("GameRegion(pro before prot) = (%q, %v), want (\"US\", nil)", region, err)
	}

	// Truncated active pro row with empty Branch/Tags must not beat a complete active row.
	truncatedPro := makeBuildInfoInstall(t,
		"Product!STRING:0|Active!DEC:1|Branch!STRING:0|Tags!STRING:0\n"+
			"pro|1\n"+
			"prot|1|cn|CN? zhCN text?\n")
	if region, err := GameRegion(truncatedPro); err != nil || region != "CN" {
		t.Fatalf("GameRegion(truncated pro before complete prot) = (%q, %v), want (\"CN\", nil)", region, err)
	}
	if locale, err := GameLocale(truncatedPro, LocaleAuto, "zhCN"); err != nil || locale != "zhCN" {
		t.Fatalf("GameLocale(truncated pro before complete prot) = (%q, %v), want (\"zhCN\", nil)", locale, err)
	}

	// Blank lines (leading, after header, trailing whitespace) are skipped cleanly.
	blankLinesCN := makeBuildInfoInstall(t,
		"\r\nBranch!STRING:0|Tags!STRING:0\r\n\r\ncn|CN? zhCN text?\r\n   \r\n")
	if region, err := GameRegion(blankLinesCN); err != nil || region != "CN" {
		t.Fatalf("GameRegion(blank lines cn) = (%q, %v), want (\"CN\", nil)", region, err)
	}

	// All-inactive Active column, truncated/empty rows, header-only, missing file, stub, or empty game path return "".
	for _, tc := range []struct {
		name string
		exe  string
	}{
		{"all inactive", makeBuildInfoInstall(t, "Branch!STRING:0|Active!DEC:1|Tags!STRING:0\ncn|0|CN? zhCN text?\n")},
		{"truncated active row only", makeBuildInfoInstall(t, "Active!DEC:1|Branch!STRING:0|Tags!STRING:0\n1\n")},
		{"empty active Branch and Tags", makeBuildInfoInstall(t, "Branch!STRING:0|Active!DEC:1|Tags!STRING:0\n|1|\n")},
		{"empty Branch and Tags without Active", makeBuildInfoInstall(t, "Branch!STRING:0|Tags!STRING:0\n|\n")},
		{"header only with trailing spaces", makeBuildInfoInstall(t, "Branch!STRING:0|Tags!STRING:0\n   \n")},
		{"missing file", filepath.Join(t.TempDir(), "_retail_", "Overwatch.exe")},
		{"stub without Branch or Tags", makeBuildInfoInstall(t, "Active!DEC:1\n1\n")},
		{"empty game path", ""},
	} {
		if region, err := GameRegion(tc.exe); err != nil || region != "" {
			t.Fatalf("GameRegion(%s) = (%q, %v), want (\"\", nil)", tc.name, region, err)
		}
	}
}

func TestGameLocaleAndParentStubFallback(t *testing.T) {
	// Parent folder has an unrelated stub .build.info; sibling folder beside Overwatch.exe has the real file.
	root := t.TempDir()
	retail := filepath.Join(root, "_retail_")
	if err := os.MkdirAll(retail, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".build.info"), []byte("Active!DEC:1\n1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(retail, ".build.info"), []byte(
		"Branch!STRING:0|Active!DEC:1|Tags!STRING:0|Product!STRING:0\n"+
			"cn|0|zhCN text?|pro\n"+
			"us|1|enUS text?:esMX text?:zhTW text?|pro\n",
	), 0o600); err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(retail, "Overwatch.exe")

	// Exact match, prefix fallback (esES -> esMX, zhCN -> zhTW), enUS fallback, explicit override, LocaleNone.
	for _, tc := range []struct {
		req, sys, want string
	}{
		{LocaleAuto, "enUS", "enUS"},
		{LocaleAuto, "esES", "esMX"},
		{LocaleAuto, "zhCN", "zhTW"},
		{LocaleAuto, "jaJP", "enUS"},
		{LocaleNone, "enUS", ""},
		{"ruRU", "enUS", "ruRU"},
	} {
		got, err := GameLocale(exe, tc.req, tc.sys)
		if err != nil || got != tc.want {
			t.Errorf("GameLocale(%q, %q) = (%q, %v), want (%q, nil)", tc.req, tc.sys, got, err, tc.want)
		}
	}
	if region, err := GameRegion(exe); err != nil || region != "US" {
		t.Fatalf("GameRegion(parent stub fallback) = (%q, %v), want (\"US\", nil)", region, err)
	}

	// Partial parent .build.info (Branch only) merges Tags from sibling _retail_\.build.info.
	partialRoot := t.TempDir()
	partialRetail := filepath.Join(partialRoot, "_retail_")
	if err := os.MkdirAll(partialRetail, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(partialRoot, ".build.info"), []byte("Branch!STRING:0|Active!DEC:1\nkr|1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(partialRetail, ".build.info"), []byte("Tags!STRING:0|Active!DEC:1\njaJP text?:enUS text?|1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	partialExe := filepath.Join(partialRetail, "Overwatch.exe")
	if got, err := GameLocale(partialExe, LocaleAuto, "jaJP"); err != nil || got != "jaJP" {
		t.Fatalf("GameLocale(partial parent fallback) = (%q, %v), want (\"jaJP\", nil)", got, err)
	}
	if got, err := GameRegion(partialExe); err != nil || got != "US" {
		t.Fatalf("GameRegion(partial parent fallback) = (%q, %v), want (\"US\", nil)", got, err)
	}
}

func TestConfigArgumentsAddsRegionAndRespectsExplicitOverride(t *testing.T) {
	globalExe := makeBuildInfoInstall(t,
		"Branch!STRING:0|Active!DEC:1|Tags!STRING:0|Product!STRING:0\n"+
			"kr|1|enUS text?:zhCN text?|pro\n")
	cnExe := makeBuildInfoInstall(t,
		"Branch!STRING:0|Active!DEC:1|Tags!STRING:0|Product!STRING:0\n"+
			"cn|1|CN? zhCN text?|pro\n")

	// Missing Bnet returns an error.
	if _, err := (Config{Game: globalExe}).Arguments(); err == nil {
		t.Fatal("Config.Arguments without Bnet succeeded")
	}

	// Chinese Windows user on global install gets both --tank_Locale=zhCN and --tank_Region=US.
	args, err := (Config{
		Game:         globalExe,
		Bnet:         "127.0.0.1:1120",
		Locale:       LocaleAuto,
		SystemLocale: "zhCN",
	}).Arguments()
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"--BNetServer=127.0.0.1:1120", "--tank_Locale=zhCN", "--tank_Region=US"}
	if !reflect.DeepEqual(args, want) {
		t.Fatalf("args = %q, want %q", args, want)
	}

	// CN install gets --tank_Region=CN, and Second adds SecondGameArgument.
	args, err = (Config{
		Game:         cnExe,
		Bnet:         "127.0.0.1:1120",
		Locale:       LocaleAuto,
		SystemLocale: "zhCN",
		Second:       true,
	}).Arguments()
	if err != nil {
		t.Fatal(err)
	}
	want = []string{"--BNetServer=127.0.0.1:1120", SecondGameArgument, "--tank_Locale=zhCN", "--tank_Region=CN"}
	if !reflect.DeepEqual(args, want) {
		t.Fatalf("CN args = %q, want %q", args, want)
	}

	// LocaleNone omits --tank_Locale while still emitting --tank_Region.
	args, err = (Config{
		Game:   globalExe,
		Bnet:   "127.0.0.1:1120",
		Locale: LocaleNone,
	}).Arguments()
	if err != nil {
		t.Fatal(err)
	}
	want = []string{"--BNetServer=127.0.0.1:1120", "--tank_Region=US"}
	if !reflect.DeepEqual(args, want) {
		t.Fatalf("LocaleNone args = %q, want %q", args, want)
	}

	// Explicit --tank_Region in Extra (including after a boolean flag) suppresses automatic --tank_Region=US.
	for _, extra := range [][]string{
		{"--tank_Region=EU"},
		{"--tank_region", "KR"},
		{"--windowed", "--tank_Region=TW"},
	} {
		args, err := (Config{
			Game:         globalExe,
			Bnet:         "127.0.0.1:1120",
			Locale:       LocaleAuto,
			SystemLocale: "zhCN",
			Extra:        extra,
		}).Arguments()
		if err != nil {
			t.Fatal(err)
		}
		want := append([]string{"--BNetServer=127.0.0.1:1120", "--tank_Locale=zhCN"}, extra...)
		if !reflect.DeepEqual(args, want) {
			t.Fatalf("extra=%q -> args=%q, want %q", extra, args, want)
		}
	}

	// Explicit --tank_Locale in Extra suppresses automatic --tank_Locale (no CLI duplicate) while keeping --tank_Region.
	args, err = (Config{
		Game:         globalExe,
		Bnet:         "127.0.0.1:1120",
		Locale:       LocaleAuto,
		SystemLocale: "zhCN",
		Extra:        []string{"--tank_Locale=enUS"},
	}).Arguments()
	if err != nil {
		t.Fatal(err)
	}
	want = []string{"--BNetServer=127.0.0.1:1120", "--tank_Region=US", "--tank_Locale=enUS"}
	if !reflect.DeepEqual(args, want) {
		t.Fatalf("CLI --tank_Locale args = %q, want %q", args, want)
	}

	// Single-dash or valueless --tank_Region in Extra must NOT suppress automatic --tank_Region=US.
	for _, extra := range [][]string{
		{"-tank_Region=TW"},
		{"--tank_Region="},
		{"--tank_Region"},
		{"--tank_Region", "="},
		{"--tank_Region", "=US"},
		{"--tank_Region", "--windowed"},
		{"--name", "--tank_Region"},
	} {
		args, err := (Config{
			Game:         globalExe,
			Bnet:         "127.0.0.1:1120",
			Locale:       LocaleNone,
			SystemLocale: "zhCN",
			Extra:        extra,
		}).Arguments()
		if err != nil {
			t.Fatal(err)
		}
		want := append([]string{"--BNetServer=127.0.0.1:1120", "--tank_Region=US"}, extra...)
		if !reflect.DeepEqual(args, want) {
			t.Fatalf("invalid extra=%q suppressed auto region: args=%q, want %q", extra, args, want)
		}
	}
}

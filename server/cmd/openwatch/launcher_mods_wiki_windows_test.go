// SPDX-FileCopyrightText: Copyright (C) 2026 OpenWatch Team
// SPDX-License-Identifier: LicenseRef-OpenWatch-Snapshot-1.0

//go:build owclient

package main

import (
	"context"
	"errors"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gioui.org/gpu/headless"
	"gioui.org/io/input"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"
	"openwatch/internal/testutil"
)

func TestParseCascInspectAndStatus(t *testing.T) {
	const pkgID = "bdff912d4bbdb0359e0aad20155d38d8cac79ca57e8c62a21b0373443710a209"
	const buildKey = "786a31729ba1c684a5c80fbaf7cb92b8"

	sampleInspect := "sha256 " + pkgID + "\r\n" +
		"original build " + buildKey + "\r\n" +
		"139 assets, 5 screen packages, 49 editions\r\n" +
		"lunar_2019: celebration 200, splash 6C2, logo 4B, scenes [715]\r\n"
	info, err := parseCascInspect(sampleInspect)
	if err != nil {
		t.Fatalf("parseCascInspect failed: %v", err)
	}
	if info.PackageID != pkgID || info.OriginalBuild != buildKey || info.Summary != "139 assets, 5 screen packages, 49 editions" || len(info.Editions) != 1 {
		t.Fatalf("unexpected inspect result: %+v", info)
	}
	if _, err := parseCascInspect("sha256 nothex\noriginal build " + buildKey); err == nil {
		t.Fatal("expected invalid sha256 to fail")
	}

	st, err := parseCascStatus("patched=true package=" + pkgID + "\n")
	if err != nil || !st.Patched || st.PackageID != pkgID {
		t.Fatalf("unexpected status(true): %+v, err=%v", st, err)
	}
	st2, err := parseCascStatus("patched=false package=" + pkgID + "\n")
	if err != nil || st2.Patched || st2.PackageID != pkgID {
		t.Fatalf("unexpected status(false): %+v, err=%v", st2, err)
	}
	if _, err := parseCascStatus("garbage output"); err == nil {
		t.Fatal("expected garbage status output to fail")
	}
}

func TestValidateExternalHTTPSURLAndBackupDir(t *testing.T) {
	if _, err := validateExternalHTTPSURL("https://seed.radicle.at/test"); err != nil {
		t.Fatalf("valid https URL rejected: %v", err)
	}
	for _, bad := range []string{"", "http://example.org", "file:///C:/Windows/cmd.exe", "javascript:alert(1)", "calc.exe"} {
		if _, err := validateExternalHTTPSURL(bad); err == nil {
			t.Errorf("expected %q to be rejected", bad)
		}
	}

	base := t.TempDir()
	gameRoot := filepath.Join(t.TempDir(), "GameRoot")
	if err := os.MkdirAll(filepath.Join(gameRoot, "data", "casc", "data"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(gameRoot, ".build.info"), []byte("Active!DEC:1\n1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	dir, err := cascBackupDir(base, gameRoot)
	if err != nil {
		t.Fatalf("cascBackupDir failed: %v", err)
	}
	if !strings.HasPrefix(dir, filepath.Join(base, "casc-backups")) {
		t.Fatalf("unexpected backup dir: %q", dir)
	}
	// Refuses if base sits inside the game folder.
	if _, err := cascBackupDir(filepath.Join(gameRoot, "inside"), gameRoot); err == nil {
		t.Fatal("expected backup dir inside game root to be rejected")
	}
}

func TestCascApplyKeyringRetryAndRestoreFlow(t *testing.T) {
	const pkgID = "bdff912d4bbdb0359e0aad20155d38d8cac79ca57e8c62a21b0373443710a209"
	const buildKey = "786a31729ba1c684a5c80fbaf7cb92b8"

	base := t.TempDir()
	gameRoot := filepath.Join(t.TempDir(), "OW174")
	if err := os.MkdirAll(filepath.Join(gameRoot, "_retail_"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(gameRoot, "data", "casc", "data"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(gameRoot, ".build.info"), []byte("Active!DEC:1\n1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gameExe := filepath.Join(gameRoot, "_retail_", "Overwatch.exe")
	if err := os.WriteFile(gameExe, []byte("MZ"), 0o644); err != nil {
		t.Fatal(err)
	}
	engineExe := filepath.Join(t.TempDir(), "cascpack.exe")
	if err := os.WriteFile(engineExe, []byte("MZ"), 0o644); err != nil {
		t.Fatal(err)
	}
	pkgFile := filepath.Join(t.TempDir(), "events.res")
	if err := os.WriteFile(pkgFile, []byte("OWCP"), 0o644); err != nil {
		t.Fatal(err)
	}

	patched := false
	needKeyringOnce := true
	oldExec := execCascPackCmd
	t.Cleanup(func() { execCascPackCmd = oldExec })
	execCascPackCmd = func(_ context.Context, _ string, args ...string) (string, string, error) {
		switch args[0] {
		case "inspect":
			return "sha256 " + pkgID + "\noriginal build " + buildKey + "\n10 assets, 1 screen packages, 2 editions\nlunar_2019: ok\n", "", nil
		case "status":
			if patched {
				return "patched=true package=" + pkgID + "\n", "", nil
			}
			return "patched=false package=" + pkgID + "\n", "", nil
		case "apply":
			hasKeyring := false
			var stateDir string
			for i := 0; i < len(args); i++ {
				if args[i] == "-keyring" {
					hasKeyring = true
				}
				if args[i] == "-state" && i+1 < len(args) {
					stateDir = args[i+1]
				}
			}
			if needKeyringOnce && !hasKeyring {
				needKeyringOnce = false
				return "", "asset key is unavailable\n", errors.New("exit status 1")
			}
			if stateDir != "" {
				_ = os.WriteFile(filepath.Join(stateDir, "casc_state.json"), []byte(`{"active":true}`), 0o600)
			}
			patched = true
			return "applied ok\n", "", nil
		case "revert":
			patched = false
			return "restored ok\n", "", nil
		default:
			return "", "unknown subcommand", errors.New("exit status 2")
		}
	}

	drain := func(u *launcherUI) {
		testutil.WaitFor(t, "mods task finishes", func() bool {
			u.mu.Lock()
			posted := u.posted
			u.posted = nil
			u.mu.Unlock()
			for _, fn := range posted {
				fn()
			}
			return !u.busy
		})
	}

	u := newLauncherUI(base, "unused.exe")
	u.savedGame = gameExe
	u.game.SetText(gameExe)
	u.cascPackInput.SetText(engineExe)
	u.resPackageInput.SetText(pkgFile)

	// 1. Inspect + status check
	u.inspectCascPackage()
	drain(u)
	if u.cascInspected == nil || u.cascInspected.PackageID != pkgID || u.cascStatus == nil || u.cascStatus.Patched {
		t.Fatalf("unexpected inspect state: inspected=%+v status=%+v", u.cascInspected, u.cascStatus)
	}

	// 2. First apply hits missing asset key -> reveals keyring input cleanly
	u.applyCascPackage()
	drain(u)
	if !u.cascNeedsKeyring || !u.statusIsError {
		t.Fatalf("expected keyring retry prompt: needsKeyring=%v statusErr=%v status=%q", u.cascNeedsKeyring, u.statusIsError, u.status)
	}

	// 3. Second apply with keyring succeeds, verifies status=patched, and clears keyring editor
	u.cascKeyringInput.SetText(filepath.Join(t.TempDir(), "custom.keys"))
	u.applyCascPackage()
	drain(u)
	if u.statusIsError || u.cascStatus == nil || !u.cascStatus.Patched || u.cascKeyringInput.Text() != "" {
		t.Fatalf("apply with keyring did not complete cleanly: status=%q err=%v st=%+v keyring=%q", u.status, u.statusIsError, u.cascStatus, u.cascKeyringInput.Text())
	}

	// 4. Delete the .res file and confirm Restore still works from the backup journal alone
	if err := os.Remove(pkgFile); err != nil {
		t.Fatal(err)
	}
	u.resPackageInput.SetText("")
	u.restoreCascPackage()
	drain(u)
	if u.statusIsError || patched {
		t.Fatalf("restore failed after .res removal: status=%q err=%v patched=%v", u.status, u.statusIsError, patched)
	}
}

func TestWikiAndModsPagesRenderCleanly(t *testing.T) {
	u := newLauncherUI(t.TempDir(), "unused.exe")
	drawAt := func(size image.Point) {
		var router input.Router
		gtx := layout.Context{
			Ops:         new(op.Ops),
			Source:      router.Source(),
			Metric:      unit.Metric{PxPerDp: 1, PxPerSp: 1},
			Constraints: layout.Exact(size),
		}
		u.draw(gtx)
		router.Frame(gtx.Ops)
	}

	// Render Mods tab (empty and confirm states) at wide and compact sizes.
	u.openPage("Mods")
	for _, sz := range []image.Point{{X: 960, Y: 660}, {X: 640, Y: 580}} {
		drawAt(sz)
	}
	u.cascConfirmApply = true
	drawAt(image.Pt(960, 660))

	// Render every Wiki topic at wide and compact sizes.
	u.openPage("Wiki")
	for _, topic := range wikiTopics {
		u.wikiTopic = topic.id
		for _, sz := range []image.Point{{X: 960, Y: 660}, {X: 640, Y: 580}} {
			drawAt(sz)
		}
	}
	if len(officialProjectLinks) == 0 {
		t.Fatal("expected official Radicle links in Wiki")
	}
	for _, link := range officialProjectLinks {
		if strings.Contains(strings.ToLower(link.value), "ayakamods") {
			t.Fatalf("unexpected non-Radicle link: %+v", link)
		}
		if link.canOpen {
			if _, err := validateExternalHTTPSURL(link.value); err != nil {
				t.Fatalf("openable wiki link %q failed validation: %v", link.value, err)
			}
		}
	}

	if shotDir := strings.TrimSpace(os.Getenv("OPENWATCH_SCREENSHOT_DIR")); shotDir != "" {
		if err := os.MkdirAll(shotDir, 0o755); err != nil {
			t.Fatal(err)
		}
		renderShot := func(name string, sz image.Point, setup func(*launcherUI)) {
			ui := newLauncherUI(t.TempDir(), "unused.exe")
			ui.savedGame = `C:\Games\Overwatch\_retail_\Overwatch.exe`
			ui.game.SetText(ui.savedGame)
			setup(ui)
			w, err := headless.NewWindow(sz.X, sz.Y)
			if err != nil {
				t.Fatalf("headless.NewWindow(%s): %v", name, err)
			}
			defer w.Release()
			var ops op.Ops
			gtx := layout.Context{
				Ops:         &ops,
				Metric:      unit.Metric{PxPerDp: 1, PxPerSp: 1},
				Constraints: layout.Exact(sz),
			}
			ui.draw(gtx)
			if err := w.Frame(gtx.Ops); err != nil {
				t.Fatalf("w.Frame(%s): %v", name, err)
			}
			img := image.NewRGBA(image.Rect(0, 0, sz.X, sz.Y))
			if err := w.Screenshot(img); err != nil {
				t.Fatalf("w.Screenshot(%s): %v", name, err)
			}
			f, err := os.Create(filepath.Join(shotDir, name+".png"))
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			if err := png.Encode(f, img); err != nil {
				t.Fatal(err)
			}
		}
		renderShot("mods-tab", image.Pt(960, 660), func(ui *launcherUI) {
			ui.openPage("Mods")
			ui.cascPackInput.SetText(`C:\Tools\cascpack\cascpack.exe`)
			ui.resPackageInput.SetText(`C:\Mods\events.res`)
			ui.cascInspected = &cascInspectResult{
				PackageID:     "bdff912d4bbdb0359e0aad20155d38d8cac79ca57e8c62a21b0373443710a209",
				OriginalBuild: "786a31729ba1c684a5c80fbaf7cb92b8",
				Summary:       "139 assets, 5 screen packages, 49 editions",
				Editions:      []string{"lunar_2019: celebration 200, splash 6C2, logo 4B"},
			}
			ui.cascStatus = &cascStatusResult{Patched: false, PackageID: ui.cascInspected.PackageID}
		})
		renderShot("wiki-start", image.Pt(960, 660), func(ui *launcherUI) {
			ui.openPage("Wiki")
			ui.wikiTopic = "start"
		})
		renderShot("wiki-links", image.Pt(960, 660), func(ui *launcherUI) {
			ui.openPage("Wiki")
			ui.wikiTopic = "links"
		})
		renderShot("compact-wiki-links", image.Pt(640, 580), func(ui *launcherUI) {
			ui.openPage("Wiki")
			ui.wikiTopic = "links"
		})
	}
}

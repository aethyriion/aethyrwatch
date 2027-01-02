// SPDX-FileCopyrightText: Copyright (C) 2026 OpenWatch Team
// SPDX-License-Identifier: LicenseRef-OpenWatch-Snapshot-1.0

//go:build owclient

package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"gioui.org/layout"
	"gioui.org/widget"

	"openwatch/internal/casc"
	"openwatch/internal/launcher"
)

const (
	cascPackRadicleURL = "https://radicle.network/nodes/seed.radicle.at/rad:z2qFC4knjmDMusVzXNx6GdFFrAhMb"
	cascLoaderGuideURL = "https://seed.radicle.at/raw/rad:z2qFC4knjmDMusVzXNx6GdFFrAhMb/5f11a7ddfe413cc8f7cc3dd8ead6bb9ad0403544/How-to-Build-Your-Own-CascLoader.md"
)

type cascInspectResult struct {
	PackageID     string
	OriginalBuild string
	Summary       string
	Editions      []string
	Raw           string
}

type cascStatusResult struct {
	Patched   bool
	PackageID string
	Raw       string
}

var (
	execCascPackCmd = runCascPackCmd
	openExternalURL = launcherOpenExternalURL
)

func validateExternalHTTPSURL(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", errors.New("empty URL")
	}
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return "", err
	}
	if !strings.EqualFold(parsed.Scheme, "https") || parsed.Host == "" {
		return "", fmt.Errorf("only https URLs may be opened (got %q)", parsed.Scheme)
	}
	return trimmed, nil
}

// launcherOpenExternalURL opens an https:// URL in the default browser via ShellExecuteW without invoking a shell.
func launcherOpenExternalURL(raw string) error {
	clean, err := validateExternalHTTPSURL(raw)
	if err != nil {
		return err
	}
	verb, err := syscall.UTF16PtrFromString("open")
	if err != nil {
		return err
	}
	target, err := syscall.UTF16PtrFromString(clean)
	if err != nil {
		return err
	}
	proc := syscall.NewLazyDLL("shell32.dll").NewProc("ShellExecuteW")
	ret, _, callErr := proc.Call(0, uintptr(unsafe.Pointer(verb)), uintptr(unsafe.Pointer(target)), 0, 0, 5)
	if ret <= 32 {
		if callErr != nil && callErr != syscall.Errno(0) {
			return fmt.Errorf("could not open link: %w", callErr)
		}
		return fmt.Errorf("could not open link (ShellExecuteW returned %d)", ret)
	}
	return nil
}

func isLowerHexLen(s string, want int) bool {
	if len(s) != want {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

// parseCascInspect parses the documented cascpack.exe inspect stdout summary.
func parseCascInspect(stdout string) (cascInspectResult, error) {
	var out cascInspectResult
	out.Raw = strings.TrimSpace(stdout)
	lines := strings.Split(strings.ReplaceAll(stdout, "\r\n", "\n"), "\n")
	var clean []string
	for _, line := range lines {
		if t := strings.TrimSpace(line); t != "" {
			clean = append(clean, t)
		}
	}
	for _, line := range clean {
		switch {
		case strings.HasPrefix(line, "sha256 "):
			id := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(line, "sha256 ")))
			if !isLowerHexLen(id, 64) {
				return out, fmt.Errorf("unexpected package sha256 %q", id)
			}
			out.PackageID = id
		case strings.HasPrefix(line, "original build "):
			build := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(line, "original build ")))
			if !isLowerHexLen(build, 32) {
				return out, fmt.Errorf("unexpected original build %q", build)
			}
			out.OriginalBuild = build
		case out.Summary == "" && out.PackageID != "" && out.OriginalBuild != "":
			out.Summary = line
		case out.Summary != "":
			out.Editions = append(out.Editions, line)
		}
	}
	if out.PackageID == "" || out.OriginalBuild == "" {
		return out, errors.New("could not parse cascpack inspect output (missing sha256 or original build)")
	}
	return out, nil
}

// parseCascStatus parses cascpack.exe status stdout ("patched=true|false package=<64-hex>").
func parseCascStatus(stdout string) (cascStatusResult, error) {
	var out cascStatusResult
	out.Raw = strings.TrimSpace(stdout)
	for _, line := range strings.Split(strings.ReplaceAll(stdout, "\r\n", "\n"), "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "patched=") {
			continue
		}
		fields := strings.Fields(line)
		var sawPatched bool
		for _, f := range fields {
			k, v, ok := strings.Cut(f, "=")
			if !ok {
				continue
			}
			switch k {
			case "patched":
				if v == "true" {
					out.Patched = true
					sawPatched = true
				} else if v == "false" {
					out.Patched = false
					sawPatched = true
				} else {
					return out, fmt.Errorf("unexpected patched value %q", v)
				}
			case "package":
				id := strings.ToLower(strings.TrimSpace(v))
				if !isLowerHexLen(id, 64) {
					return out, fmt.Errorf("unexpected status package id %q", id)
				}
				out.PackageID = id
			}
		}
		if sawPatched && out.PackageID != "" {
			return out, nil
		}
	}
	return out, errors.New("could not parse cascpack status output")
}

func validateCascPackExe(raw string) (string, error) {
	p := normalizeLauncherGamePath(raw, runningUnderWine(), os.Stat)
	if p == "" {
		return "", errors.New("select cascpack.exe first")
	}
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(abs)
	if err != nil {
		return "", fmt.Errorf("cascpack.exe not found: %w", err)
	}
	if !info.Mode().IsRegular() {
		return "", errors.New("cascpack path must be a regular executable file")
	}
	if !strings.EqualFold(filepath.Ext(abs), ".exe") {
		return "", errors.New("cascpack engine must be a .exe file")
	}
	return abs, nil
}

func validateResPackageFile(raw string) (string, error) {
	p := normalizeLauncherGamePath(raw, runningUnderWine(), os.Stat)
	if p == "" {
		return "", errors.New("select a .res package file first")
	}
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(abs)
	if err != nil {
		return "", fmt.Errorf("package file not found: %w", err)
	}
	if !info.Mode().IsRegular() {
		return "", errors.New("package path must be a regular file")
	}
	return abs, nil
}

func resolveCascGameRoot(gamePath string) (string, error) {
	trimmed := normalizeLauncherGamePath(gamePath, runningUnderWine(), os.Stat)
	if trimmed == "" {
		return "", errors.New("select your game executable in Settings first")
	}
	exe, err := launcher.FindExecutable(trimmed, "")
	if err != nil {
		return "", err
	}
	root, err := casc.GameRoot(exe)
	if err != nil {
		return "", err
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		return "", err
	}
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		abs = resolved
	}
	if _, err := os.Stat(filepath.Join(abs, ".build.info")); err != nil {
		return "", errors.New("game install is missing .build.info")
	}
	if info, err := os.Stat(filepath.Join(abs, "data", "casc", "data")); err != nil || !info.IsDir() {
		return "", errors.New("game install is missing data/casc/data")
	}
	return abs, nil
}

// cascBackupDir computes the persistent per-install backup folder outside the game directory
// (matching CascLoader's SHA-256 of lowercased canonical root without trailing separators).
func cascBackupDir(base, gameRoot string) (string, error) {
	canonical := strings.ToLower(strings.TrimRight(filepath.Clean(gameRoot), `\/`))
	if canonical == "" {
		return "", errors.New("empty game install path")
	}
	sum := sha256.Sum256([]byte(canonical))
	dir := filepath.Join(base, "casc-backups", fmt.Sprintf("%x", sum))
	if casc.InGameFolder(filepath.Join(gameRoot, ".build.info"), dir) != "" {
		return "", errors.New("backup state folder must stay outside the game installation")
	}
	return dir, nil
}

func cascJournalExists(base, gamePath string) (stateDir string, hasJournal bool) {
	root, err := resolveCascGameRoot(gamePath)
	if err != nil {
		return "", false
	}
	dir, err := cascBackupDir(base, root)
	if err != nil {
		return "", false
	}
	if info, err := os.Stat(filepath.Join(dir, "casc_state.json")); err == nil && info.Mode().IsRegular() {
		return dir, true
	}
	return dir, false
}

func runCascPackCmd(ctx context.Context, exePath string, args ...string) (string, string, error) {
	cmd := exec.CommandContext(ctx, exePath, args...)
	cmd.Dir = filepath.Dir(exePath)
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: 0x08000000} // CREATE_NO_WINDOW
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	return stdout.String(), stderr.String(), err
}

func (u *launcherUI) cascPackPath() string {
	return normalizeLauncherGamePath(u.cascPackInput.Text(), runningUnderWine(), os.Stat)
}

func (u *launcherUI) resPackagePath() string {
	return normalizeLauncherGamePath(u.resPackageInput.Text(), runningUnderWine(), os.Stat)
}

func (u *launcherUI) saveCascPaths(enginePath, pkgPath string) {
	cfg := u.settings()
	cfg.CascPackPath = enginePath
	cfg.ResPackagePath = pkgPath
	if err := u.save(cfg); err == nil {
		u.savedCascPack = enginePath
		u.savedResPackage = pkgPath
	}
}

func (u *launcherUI) browseCascPack() {
	if u.busy {
		return
	}
	owner := u.hwnd
	startDir := initialBrowseDir(u.cascPackInput.Text(), runningUnderWine(), os.Stat)
	u.runTask("mods", "Choose cascpack.exe…", true, func(io.Writer) (string, error) {
		path := launcherPickFile(owner, "Select cascpack.exe", "Executable files", "*.exe", startDir)
		if path == "" {
			return "Engine selection cancelled.", nil
		}
		valid, err := validateCascPackExe(path)
		if err != nil {
			return "", err
		}
		u.post(func() {
			u.cascPackInput.SetText(valid)
			u.cascConfirmApply = false
			u.saveCascPaths(valid, u.resPackagePath())
		})
		return "Selected cascpack engine.", nil
	})
}

func (u *launcherUI) browseResPackage() {
	if u.busy {
		return
	}
	owner := u.hwnd
	startDir := initialBrowseDir(u.resPackageInput.Text(), runningUnderWine(), os.Stat)
	u.runTask("mods", "Choose .res package…", true, func(io.Writer) (string, error) {
		path := launcherPickFile(owner, "Select .res package", "OpenWatch resource packages", "*.res", startDir)
		if path == "" {
			return "Package selection cancelled.", nil
		}
		valid, err := validateResPackageFile(path)
		if err != nil {
			return "", err
		}
		u.post(func() {
			u.resPackageInput.SetText(valid)
			u.cascConfirmApply = false
			u.cascInspected = nil
			u.cascStatus = nil
			u.saveCascPaths(u.cascPackPath(), valid)
		})
		return "Selected .res package. Click Inspect & check status to preview it.", nil
	})
}

func (u *launcherUI) inspectCascPackage() {
	if u.busy || u.gameRunning {
		return
	}
	engineRaw := u.cascPackPath()
	pkgRaw := u.resPackagePath()
	gameRaw := u.savedGame
	if gameRaw == "" {
		gameRaw = u.gamePath()
	}
	u.cascConfirmApply = false
	u.runTask("mods", "Inspecting .res package…", false, func(log io.Writer) (string, error) {
		engineExe, err := validateCascPackExe(engineRaw)
		if err != nil {
			return "", err
		}
		pkgFile, err := validateResPackageFile(pkgRaw)
		if err != nil {
			return "", err
		}
		u.post(func() { u.saveCascPaths(engineExe, pkgFile) })
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		fmt.Fprintf(log, "[mods] Running %s inspect %s\n", filepath.Base(engineExe), filepath.Base(pkgFile))
		stdout, stderr, err := execCascPackCmd(ctx, engineExe, "inspect", pkgFile)
		if strings.TrimSpace(stdout) != "" {
			fmt.Fprintln(log, strings.TrimSpace(stdout))
		}
		if strings.TrimSpace(stderr) != "" {
			fmt.Fprintln(log, strings.TrimSpace(stderr))
		}
		if err != nil {
			return "", fmt.Errorf("cascpack inspect failed: %s", firstCascError(stderr, stdout, err))
		}
		info, err := parseCascInspect(stdout)
		if err != nil {
			return "", err
		}
		var st *cascStatusResult
		if root, rErr := resolveCascGameRoot(gameRaw); rErr == nil {
			if stateDir, sErr := cascBackupDir(u.base, root); sErr == nil {
				stOut, stErrText, stErr := execCascPackCmd(ctx, engineExe, "status", "-game", root, "-state", stateDir, "-package", pkgFile)
				if strings.TrimSpace(stOut) != "" {
					fmt.Fprintf(log, "[mods] Status: %s\n", strings.TrimSpace(stOut))
				}
				if strings.TrimSpace(stErrText) != "" {
					fmt.Fprintln(log, strings.TrimSpace(stErrText))
				}
				if stErr == nil {
					if parsed, pErr := parseCascStatus(stOut); pErr == nil {
						st = &parsed
					}
				}
			}
		}
		u.post(func() {
			u.cascInspected = &info
			u.cascStatus = st
			u.cascNeedsKeyring = false
		})
		if st != nil && st.Patched {
			return "Package inspected: currently active on this game installation.", nil
		}
		return "Package inspected and ready.", nil
	})
}

func (u *launcherUI) applyCascPackage() {
	if u.busy || u.gameRunning {
		return
	}
	engineRaw := u.cascPackPath()
	pkgRaw := u.resPackagePath()
	keyringRaw := normalizeLauncherGamePath(u.cascKeyringInput.Text(), runningUnderWine(), os.Stat)
	gameRaw := u.savedGame
	if gameRaw == "" {
		gameRaw = u.gamePath()
	}
	u.cascConfirmApply = false
	u.runTask("mods", "Applying .res package (do not close)…", false, func(log io.Writer) (string, error) {
		engineExe, err := validateCascPackExe(engineRaw)
		if err != nil {
			return "", err
		}
		pkgFile, err := validateResPackageFile(pkgRaw)
		if err != nil {
			return "", err
		}
		root, err := resolveCascGameRoot(gameRaw)
		if err != nil {
			return "", err
		}
		stateDir, err := cascBackupDir(u.base, root)
		if err != nil {
			return "", err
		}
		if err := os.MkdirAll(stateDir, 0o700); err != nil {
			return "", err
		}
		u.post(func() { u.saveCascPaths(engineExe, pkgFile) })

		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
		defer cancel()
		inspOut, inspErrText, err := execCascPackCmd(ctx, engineExe, "inspect", pkgFile)
		if err != nil {
			return "", fmt.Errorf("cascpack inspect failed: %s", firstCascError(inspErrText, inspOut, err))
		}
		info, err := parseCascInspect(inspOut)
		if err != nil {
			return "", err
		}
		args := []string{"apply", "-game", root, "-state", stateDir, "-package", pkgFile}
		if keyringRaw != "" {
			args = append(args, "-keyring", keyringRaw)
		}
		fmt.Fprintf(log, "[mods] Applying %s (%s) to %s...\n", filepath.Base(pkgFile), shortDigest(info.PackageID), root)
		stdout, stderr, err := execCascPackCmd(ctx, engineExe, args...)
		if strings.TrimSpace(stdout) != "" {
			fmt.Fprintln(log, strings.TrimSpace(stdout))
		}
		if strings.TrimSpace(stderr) != "" {
			fmt.Fprintln(log, strings.TrimSpace(stderr))
		}
		if err != nil {
			combined := strings.ToLower(stdout + "\n" + stderr)
			if strings.Contains(combined, "asset key is unavailable") {
				u.post(func() { u.cascNeedsKeyring = true })
				return "", errors.New("asset key is unavailable; supply an optional keyring file and try Apply again")
			}
			return "", fmt.Errorf("cascpack apply failed: %s", firstCascError(stderr, stdout, err))
		}

		// Verify post-apply status confirms the exact 64-hex package ID is active.
		stOut, stErrText, stErr := execCascPackCmd(ctx, engineExe, "status", "-game", root, "-state", stateDir, "-package", pkgFile)
		if strings.TrimSpace(stOut) != "" {
			fmt.Fprintf(log, "[mods] Post-apply status: %s\n", strings.TrimSpace(stOut))
		}
		if stErr != nil {
			return "", fmt.Errorf("post-apply verification failed: %s", firstCascError(stErrText, stOut, stErr))
		}
		st, err := parseCascStatus(stOut)
		if err != nil {
			return "", err
		}
		if !st.Patched || st.PackageID != info.PackageID {
			return "", errors.New("apply exited cleanly, but status did not confirm the package as active")
		}
		u.post(func() {
			u.cascInspected = &info
			u.cascStatus = &st
			u.cascNeedsKeyring = false
			u.cascKeyringInput.SetText("")
		})
		return "Package applied and verified active (" + shortDigest(info.PackageID) + ").", nil
	})
}

func (u *launcherUI) restoreCascPackage() {
	if u.busy || u.gameRunning {
		return
	}
	engineRaw := u.cascPackPath()
	gameRaw := u.savedGame
	if gameRaw == "" {
		gameRaw = u.gamePath()
	}
	u.cascConfirmApply = false
	u.runTask("mods", "Restoring original game files…", false, func(log io.Writer) (string, error) {
		engineExe, err := validateCascPackExe(engineRaw)
		if err != nil {
			return "", err
		}
		root, err := resolveCascGameRoot(gameRaw)
		if err != nil {
			return "", err
		}
		stateDir, err := cascBackupDir(u.base, root)
		if err != nil {
			return "", err
		}
		if _, err := os.Stat(filepath.Join(stateDir, "casc_state.json")); err != nil {
			return "", errors.New("no backup journal found for this game installation")
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
		defer cancel()
		fmt.Fprintf(log, "[mods] Restoring %s from backup state %s...\n", root, stateDir)
		stdout, stderr, err := execCascPackCmd(ctx, engineExe, "revert", "-game", root, "-state", stateDir)
		if strings.TrimSpace(stdout) != "" {
			fmt.Fprintln(log, strings.TrimSpace(stdout))
		}
		if strings.TrimSpace(stderr) != "" {
			fmt.Fprintln(log, strings.TrimSpace(stderr))
		}
		if err != nil {
			return "", fmt.Errorf("cascpack revert failed: %s", firstCascError(stderr, stdout, err))
		}
		u.post(func() {
			u.cascStatus = nil
			u.cascNeedsKeyring = false
		})
		return "Original game files restored.", nil
	})
}

func firstCascError(stderr, stdout string, err error) string {
	for _, block := range []string{stderr, stdout} {
		for _, line := range strings.Split(strings.ReplaceAll(block, "\r\n", "\n"), "\n") {
			if t := strings.TrimSpace(line); t != "" {
				return t
			}
		}
	}
	return err.Error()
}

func (u *launcherUI) modsPathRow(editor *widget.Editor, label, hint string, btn *widget.Clickable, onBrowse func()) layout.Widget {
	return func(gtx layout.Context) layout.Dimensions {
		return layout.Flex{Alignment: layout.End}.Layout(gtx,
			layout.Flexed(1, u.input(editor, label, hint)),
			layout.Rigid(layout.Spacer{Width: 8}.Layout),
			layout.Rigid(u.secondary(btn, "Browse…", true, onBrowse)),
		)
	}
}

func (u *launcherUI) modsRows() []layout.Widget {
	gamePath := u.savedGame
	if gamePath == "" {
		gamePath = u.gamePath()
	}
	_, hasJournal := cascJournalExists(u.base, gamePath)
	canOperate := !u.busy && !u.gameRunning

	introRows := []layout.Widget{
		u.headline(18, "External cascpack Engine"),
		u.label(13, "Apply or restore OWCP v1 .res packages using your own copy of cascpack.exe (separate AGPL-3.0 tool from Radicle; not bundled in OpenWatch).", launcherMuted),
		u.modsPathRow(&u.cascPackInput, "cascpack.exe path", "Point to cascpack.exe", &u.cascBrowseEngine, u.browseCascPack),
		u.modsPathRow(&u.resPackageInput, ".res package file", "Optional when restoring", &u.cascBrowsePackage, u.browseResPackage),
	}
	if u.cascNeedsKeyring {
		introRows = append(introRows, u.input(&u.cascKeyringInput, "Optional keyring file (not saved)", "Only needed if asset key is unavailable"))
	}
	introRows = append(introRows, u.actionPair(
		u.secondary(&u.cascOpenRadicle, "Get cascpack on Radicle", true, func() {
			if err := openExternalURL(cascPackRadicleURL); err != nil {
				u.failStatus(err.Error())
			}
		}),
		u.secondary(&u.cascOpenGuide, "CascLoader guide", true, func() {
			if err := openExternalURL(cascLoaderGuideURL); err != nil {
				u.failStatus(err.Error())
			}
		}),
	))

	statusRows := []layout.Widget{
		u.headline(18, "Installation & Package Status"),
	}
	if gamePath == "" {
		statusRows = append(statusRows,
			u.label(13, "No game executable selected yet. Choose Overwatch.exe in Settings first.", launcherAccent),
			u.secondary(&u.cascGoSettings, "Open Settings", true, func() { u.openPage("Settings") }),
		)
	} else {
		statusRows = append(statusRows, u.label(13, "Game: "+gamePath, launcherMuted))
		if hasJournal {
			statusRows = append(statusRows, u.label(13, "Backup journal found: you can restore original files even if the .res file is removed.", 0x9aca9e))
		} else {
			statusRows = append(statusRows, u.label(13, "Backup journal: none yet (created automatically outside the game folder on first Apply).", launcherMuted))
		}
	}

	if u.cascInspected != nil {
		var details []layout.Widget
		details = append(details,
			u.label(13, "Package ID: "+shortDigest(u.cascInspected.PackageID), launcherInk),
			u.label(12, "Base build key: "+u.cascInspected.OriginalBuild, launcherMuted),
		)
		if u.cascInspected.Summary != "" {
			details = append(details, u.label(12, u.cascInspected.Summary, launcherMuted))
		}
		shown := min(len(u.cascInspected.Editions), 5)
		for _, ed := range u.cascInspected.Editions[:shown] {
			details = append(details, u.label(12, "  - "+ed, launcherMuted))
		}
		if len(u.cascInspected.Editions) > shown {
			details = append(details, u.label(12, fmt.Sprintf("  ... and %d more editions", len(u.cascInspected.Editions)-shown), launcherMuted))
		}
		if u.cascStatus != nil {
			if u.cascStatus.Patched {
				details = append(details, u.label(13, "Status: Active on this game installation.", 0x9aca9e))
			} else {
				details = append(details, u.label(13, "Status: Not active on this game installation.", launcherMuted))
			}
		}
		statusRows = append(statusRows, func(gtx layout.Context) layout.Dimensions {
			return launcherBorderedCard(gtx, 12, launcherSurface, launcherCardBorder, false, func(gtx layout.Context) layout.Dimensions {
				return launcherStack(gtx, details...)
			})
		})
	}

	if u.cascConfirmApply {
		statusRows = append(statusRows, func(gtx layout.Context) layout.Dimensions {
			return launcherBorderedCard(gtx, 12, 0x241d15, launcherAccent, false, func(gtx layout.Context) layout.Dimensions {
				return launcherStack(gtx,
					u.label(13, "Confirm patching your Overwatch CASC data files?", launcherAccent),
					u.label(12, "Make sure Overwatch is closed and keep an independent backup. Servers with strict clean-install policies require restoring stock files before joining.", launcherInk),
					u.actionPair(
						u.secondary(&u.cascCancelApply, "Cancel", canOperate, func() { u.cascConfirmApply = false }),
						u.button(&u.cascDoApply, "Confirm & Apply", canOperate, u.applyCascPackage),
					),
				)
			})
		})
	} else {
		applyEnabled := canOperate && gamePath != "" && u.cascPackPath() != "" && u.resPackagePath() != ""
		restoreEnabled := canOperate && gamePath != "" && u.cascPackPath() != "" && hasJournal
		inspectEnabled := canOperate && u.cascPackPath() != "" && u.resPackagePath() != ""
		statusRows = append(statusRows,
			u.secondary(&u.cascInspectBtn, "Inspect & check status", inspectEnabled, u.inspectCascPackage),
			u.actionPair(
				u.button(&u.cascApplyBtn, "Apply .res package", applyEnabled, func() { u.cascConfirmApply = true }),
				u.secondary(&u.cascRestoreBtn, "Restore original files", restoreEnabled, u.restoreCascPackage),
			),
		)
	}

	return []layout.Widget{
		u.headline(28, "Mods"),
		u.panel(introRows...),
		u.panel(statusRows...),
	}
}

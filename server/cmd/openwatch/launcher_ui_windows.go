// SPDX-FileCopyrightText: Copyright (C) 2026 OpenWatch Team
// SPDX-License-Identifier: LicenseRef-OpenWatch-Snapshot-1.0

//go:build owclient

package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"image/color"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"gioui.org/app"
	"gioui.org/io/event"
	"gioui.org/io/system"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/widget"
	"gioui.org/widget/material"
	"openwatch/data"

	"openwatch/internal/casc"
	"openwatch/internal/cleanpolicy"
	"openwatch/internal/clientprofile"
	"openwatch/internal/fileutil"
	"openwatch/internal/launcher"
	"openwatch/internal/logx"
	"openwatch/internal/selfupdate"
	"openwatch/internal/signon"
	"openwatch/internal/srp"
	"openwatch/internal/sshtunnel"
	"openwatch/internal/version"
)

func main() {
	var startedFromUpdate bool
	var skipUpdateVersion string
	if len(os.Args) > 1 {
		arg := os.Args[1]
		switch {
		case arg == "version":
			fmt.Fprintln(os.Stdout, "OpenWatch", version.Full())
			return
		case arg == "--license":
			fmt.Fprintln(os.Stdout, launcherLegalNotice)
			fmt.Fprintln(os.Stdout)
			fmt.Fprint(os.Stdout, data.LauncherLicense)
			return
		case arg == "--smoke-ui":
			// Render one frame to validate the packaged window without starting a game.
		case arg == launcherUpdated:
			// An older launcher that updated itself started this one.
			startedFromUpdate = true
		case strings.HasPrefix(arg, launcherUpdated+"="):
			// The launcher that updated itself started this one for a specific target version.
			startedFromUpdate = true
			skipUpdateVersion = strings.TrimSpace(strings.TrimPrefix(arg, launcherUpdated+"="))
		default:
			os.Exit(2)
		}
	}
	mutex, err := launcherMutex()
	if err != nil {
		launcherMessage(err.Error())
		return
	}
	base, err := os.UserCacheDir()
	if err != nil {
		launcherMessage(err.Error())
		return
	}
	base = filepath.Join(base, "OpenWatch", "PlayerClient")
	if err := os.MkdirAll(base, 0o700); err == nil {
		_ = fileutil.MakePrivate(base)
	}
	self, err := os.Executable()
	if err != nil {
		launcherMessage(err.Error())
		return
	}
	selfupdate.CleanUp(filepath.Dir(self))
	u := newLauncherUI(base, self)
	u.startedFromUpdate = startedFromUpdate
	u.skipUpdateVersion = skipUpdateVersion
	u.restart = func(path, ver string) error {
		syscall.CloseHandle(mutex) // the new launcher starts only without another one open
		if err := startUpdated(path, ver); err != nil {
			return err
		}
		os.Exit(0)
		return nil
	}
	go func() { u.loop(); syscall.CloseHandle(mutex); os.Exit(0) }()
	app.Main()
}

func launcherMutex() (syscall.Handle, error) {
	name, _ := syscall.UTF16PtrFromString(`Local\OpenWatchPlayerClient`)
	proc := syscall.NewLazyDLL("kernel32.dll").NewProc("CreateMutexW")
	h, _, err := proc.Call(0, 0, uintptr(unsafe.Pointer(name)))
	if h == 0 {
		return 0, err
	}
	if err == syscall.Errno(183) {
		syscall.CloseHandle(syscall.Handle(h))
		return 0, errors.New("OpenWatch is already open")
	}
	return syscall.Handle(h), nil
}

func launcherMessage(message string) {
	text, _ := syscall.UTF16PtrFromString(message)
	title, _ := syscall.UTF16PtrFromString("OpenWatch")
	syscall.NewLazyDLL("user32.dll").NewProc("MessageBoxW").Call(0, uintptr(unsafe.Pointer(text)), uintptr(unsafe.Pointer(title)), 0x30)
}

type launcherSettings struct {
	Server       string   `json:"server"`
	Account      string   `json:"account"`
	Game         string   `json:"game"`
	Servers      []string `json:"servers,omitempty"`
	SavedPresets []string `json:"savedPresets,omitempty"`
	// Labels are the names the player gave servers, by address; HiddenPresets/HiddenServers track removed presets or external servers.
	Labels                  map[string]string `json:"labels,omitempty"`
	HiddenPresets           []string          `json:"hiddenPresets,omitempty"`
	HiddenServers           []string          `json:"hiddenServers,omitempty"`
	AcknowledgedNoIntegrity []string          `json:"acknowledgedNoIntegrity,omitempty"`
	AcknowledgedNoUpdater   bool              `json:"acknowledgedNoUpdater,omitempty"`
	CascPackPath            string            `json:"cascPackPath,omitempty"`
	ResPackagePath          string            `json:"resPackagePath,omitempty"`
	LaunchArgs              string            `json:"launchArgs,omitempty"`
}

type launcherUI struct {
	report                                                                        string
	copyReport                                                                    widget.Clickable
	reportCopied                                                                  bool
	authModalOpen                                                                 bool
	authError, authNotice, consentError                                           string
	authReturnFocus                                                               event.Tag
	closeAuthModal, openSignIn, openCreateAccount                                 widget.Clickable
	copyActivity                                                                  widget.Clickable
	authDismiss, authModalSink                                                    uint8
	wide, rosterVisible, playSplitFits                                            bool
	deleteKeyHeld                                                                 bool
	activityStickEnd                                                              bool
	launchCancel                                                                  context.CancelFunc
	launchCanceled, closeAfterCancel                                              bool
	settingsTab, settingsShortcut                                                 widget.Clickable
	windowMode                                                                    app.WindowMode
	decorated                                                                     bool
	minimizeWindow, maximizeWindow, closeWindow                                   widget.Clickable
	manualLogin                                                                   bool
	w                                                                             *app.Window
	theme                                                                         *material.Theme
	base, self                                                                    string
	hwnd                                                                          uintptr
	mu                                                                            sync.Mutex
	posted                                                                        []func()
	account, game, password, confirm, invite, serverInput, serverName, launchArgs widget.Editor
	cascPackInput, resPackageInput, cascKeyringInput                              widget.Editor
	connectionTab, modsTab, aboutTab, browse, play, register, back                widget.Clickable
	cascBrowseEngine, cascBrowsePackage, cascInspectBtn                           widget.Clickable
	cascApplyBtn, cascRestoreBtn, cascDoApply, cascCancelApply                    widget.Clickable
	cascOpenRadicle, cascOpenGuide, cascGoSettings                                widget.Clickable
	cascConfirmApply, cascNeedsKeyring                                            bool
	savedCascPack, savedResPackage                                                string
	cascInspected                                                                 *cascInspectResult
	cascStatus                                                                    *cascStatusResult
	wikiTopic                                                                     string
	wikiTabs, wikiOpenBtns, wikiCopyBtns                                          []widget.Clickable
	signInButton, signOut, forget                                                 widget.Clickable
	serverAdd, serverSave, serverCancel, serverRefresh, saveArgs                  widget.Clickable
	serverEdit, serverDelete, confirmRemoveBtn, cancelRemoveBtn                   widget.Clickable
	server                                                                        string
	servers                                                                       []*launcherServer
	editingServer                                                                 *launcherServer
	hiddenPresets                                                                 []string
	hiddenServers                                                                 []string
	confirmRemove                                                                 string
	addingServer                                                                  bool
	serverMenuList                                                                widget.List
	pendingFocus                                                                  event.Tag
	serverError                                                                   string
	savedGame, savedArgs                                                          string
	remember                                                                      widget.Bool
	saved                                                                         map[string]rememberedLogin
	consents                                                                      *integrityConsentStore
	consentOpen, consentLaunch                                                    bool
	consentDismiss, consentSink                                                   uint8
	consentAccept, consentDecline, reviewPolicy                                   widget.Clickable
	consentRevokeButtons                                                          map[string]*widget.Clickable
	noIntegrityOpen                                                               bool
	noIntegrityRemember                                                           widget.Bool
	noIntegrityCancel, noIntegrityLaunch                                          widget.Clickable
	noIntegrityDismiss, noIntegritySink                                           uint8
	noIntegrityList                                                               widget.List
	acknowledgedNoIntegrity                                                       []string
	noUpdaterOpen, acknowledgedNoUpdater                                          bool
	noUpdaterAck                                                                  widget.Clickable
	noUpdaterDismiss, noUpdaterSink                                               uint8
	noUpdaterList                                                                 widget.List
	launchAfterSignIn                                                             bool
	statusIsError                                                                 bool
	openLogs, settingsOpenLogs, exportBundle                                      widget.Clickable
	includeCrashDump                                                              widget.Bool
	lastLogsDir                                                                   string
	session                                                                       *signon.Session
	sessionTunnel                                                                 *sshtunnel.Tunnel
	signedInAt                                                                    time.Time
	identity                                                                      launcherSettings
	list                                                                          widget.List
	playScrollList                                                                widget.List
	authList                                                                      widget.List
	activityList                                                                  widget.List
	page, status, activity, busyKind                                              string
	registering, manualInvite, busy, gameRunning                                  bool
	progress                                                                      float32
	showProgress                                                                  bool
	// update is a newer release to install (updateWhenIdle), nil for none; restart replaces this launcher with the one at path.
	update            *selfupdate.Release
	applyUpdateBtn    widget.Clickable
	startedFromUpdate bool
	skipUpdateVersion string
	failedUpdateSHA   string
	minServerVersion  string
	feedSyncing       bool
	lastFeedSync      time.Time
	restart           func(path, ver string) error
	// tunnel is the SSH tunnel to the server at tunnelOf, an ssh:// server or one whose connection froze (reach,
	// throughFallback), kept from the sign-in through the game's run.
	tunnelMu sync.Mutex
	tunnel   *sshtunnel.Tunnel
	tunnelOf string
	fonts    launcherFontState
}

func newLauncherUI(base, self string) *launcherUI {
	u := &launcherUI{w: new(app.Window), theme: newLauncherTheme(), base: base, self: self, page: "Connection", activityStickEnd: true}
	u.list.Axis = layout.Vertical
	u.playScrollList.Axis = layout.Vertical
	u.authList.Axis = layout.Vertical
	u.noIntegrityList.Axis = layout.Vertical
	u.noUpdaterList.Axis = layout.Vertical
	u.activityList.Axis = layout.Vertical
	u.serverMenuList.Axis = layout.Vertical
	u.wikiTopic = wikiTopics[0].id
	u.wikiTabs = make([]widget.Clickable, len(wikiTopics))
	u.wikiOpenBtns = make([]widget.Clickable, len(officialProjectLinks))
	u.wikiCopyBtns = make([]widget.Clickable, len(officialProjectLinks))
	for _, e := range []*widget.Editor{&u.serverInput, &u.serverName, &u.launchArgs, &u.account, &u.game, &u.password, &u.confirm, &u.invite, &u.cascPackInput, &u.resPackageInput, &u.cascKeyringInput} {
		e.SingleLine = true
	}
	for _, e := range []*widget.Editor{&u.serverInput, &u.serverName, &u.account, &u.password, &u.confirm, &u.invite} {
		e.Submit = true
	}
	u.password.Mask, u.confirm.Mask, u.invite.Mask = '•', '•', '•'
	var cfg launcherSettings
	hadSettingsFile := false
	if raw, err := os.ReadFile(filepath.Join(base, "settings.json")); err == nil {
		hadSettingsFile = true
		_ = json.Unmarshal(raw, &cfg)
	}
	movePresets(&cfg)
	for _, value := range cfg.HiddenServers {
		if addr, err := launcherAddress(strings.TrimSpace(value)); err == nil && !slices.Contains(u.hiddenServers, addr) {
			u.hiddenServers = append(u.hiddenServers, addr)
		}
	}
	u.server, _ = launcherAddress(strings.TrimSpace(cfg.Server))
	customServers := make(map[string]bool)
	explicitSaved := make(map[string]bool)
	savedPresets := make(map[string]bool)
	for _, value := range cfg.Servers {
		if addr, err := launcherAddress(strings.TrimSpace(value)); err == nil {
			customServers[addr] = true
			explicitSaved[addr] = true
		}
	}
	for _, value := range cfg.SavedPresets {
		if addr, err := launcherAddress(strings.TrimSpace(value)); err == nil {
			savedPresets[addr] = true
			explicitSaved[addr] = true
		}
	}
	u.hiddenPresets = slices.Clone(cfg.HiddenPresets)
	retiredSet := make(map[string]bool)
	for _, raw := range selfupdate.LoadCachedRetiredServers(base) {
		if addr, err := launcherAddress(strings.TrimSpace(raw)); err == nil {
			retiredSet[addr] = true
		}
	}
	for _, preset := range launcherPresets {
		if slices.Contains(u.hiddenPresets, preset.address) || slices.Contains(u.hiddenServers, preset.address) {
			continue // deleted by the player; an address of it they added again stays theirs
		}
		server := u.findServer(preset.address)
		if server == nil {
			server = &launcherServer{address: preset.address}
			u.servers = append(u.servers, server)
		}
		server.preset, server.label = true, preset.label
		// Older launchers put every preset in Servers without an explicit save.
		server.savedAddress = slices.Contains(cfg.SavedPresets, preset.address)
	}
	for _, ext := range loadExternalServers(base, self) {
		if slices.Contains(u.hiddenServers, ext.Address) {
			continue
		}
		server := u.findServer(ext.Address)
		if server == nil {
			server = &launcherServer{
				address:      ext.Address,
				label:        ext.Label,
				given:        ext.Label,
				host:         ext.Host,
				signupCode:   ext.SignupCode,
				external:     true,
				savedAddress: explicitSaved[ext.Address],
			}
			u.servers = append(u.servers, server)
			continue
		}
		server.external = true
		if ext.Label != "" {
			server.label, server.given = ext.Label, ext.Label
		}
		if ext.Host != "" {
			server.host = ext.Host
		}
		if ext.SignupCode != "" {
			server.signupCode = ext.SignupCode
		}
		if !explicitSaved[ext.Address] {
			server.savedAddress = false
		}
	}
	hasSyncedFeed := false
	if cached, ok := selfupdate.LoadCachedServers(base); ok {
		hasSyncedFeed = true
		for _, entry := range cached {
			addr, err := launcherAddress(strings.TrimSpace(entry.Address))
			if err != nil {
				continue
			}
			delete(retiredSet, addr) // a live feed entry overrides retired_servers
			if slices.Contains(u.hiddenServers, addr) {
				continue
			}
			label := sanitizeServerLabel(entry.Label)
			host := sanitizeServerHost(entry.Host)
			code := sanitizeSignupCode(entry.SignupCode)
			server := u.findServer(addr)
			if server == nil {
				u.servers = append(u.servers, &launcherServer{
					address:      addr,
					label:        label,
					given:        label,
					host:         host,
					signupCode:   code,
					external:     true,
					synced:       true,
					savedAddress: explicitSaved[addr],
				})
				continue
			}
			server.external, server.synced = true, true
			if label != "" && server.given == "" {
				server.label, server.given = label, label
			}
			if host != "" {
				server.host = host
			}
			if code != "" {
				server.signupCode = code
			}
		}
	}
	retiredOnStartup := false
	// Load custom user-added servers below official/feed servers, skipping explicitly retired official IPs.
	for _, value := range cfg.Servers {
		addr, err := launcherAddress(strings.TrimSpace(value))
		if err != nil || u.findServer(addr) != nil {
			continue
		}
		if retiredSet[addr] {
			retiredOnStartup = true
			continue
		}
		u.servers = append(u.servers, &launcherServer{address: addr, savedAddress: true})
	}
	if u.server != "" && u.findServer(u.server) == nil {
		if retiredSet[u.server] || (hasSyncedFeed && savedPresets[u.server] && !customServers[u.server]) {
			u.server = ""
			retiredOnStartup = true
		} else {
			u.servers = append(u.servers, &launcherServer{address: u.server, savedAddress: true})
		}
	}
	if hasSyncedFeed {
		for addr := range savedPresets {
			if u.findServer(addr) == nil {
				retiredOnStartup = true
			}
		}
	} else {
		for _, value := range cfg.SavedPresets {
			if addr, err := launcherAddress(strings.TrimSpace(value)); err == nil && !retiredSet[addr] && !slices.Contains(u.hiddenServers, addr) && !slices.Contains(u.hiddenPresets, addr) && u.findServer(addr) == nil {
				u.servers = append(u.servers, &launcherServer{address: addr, savedAddress: true})
			}
		}
	}
	for _, server := range u.servers {
		if name, ok := cfg.Labels[server.address]; ok {
			server.label = name
		}
	}
	if retiredOnStartup && u.server == "" && len(u.servers) > 0 {
		u.server = u.servers[0].address
	}
	u.saved = readRememberedLogins(base)
	u.minServerVersion = selfupdate.LoadCachedMinServerVersion(base)
	u.consents, _ = loadIntegrityConsents(integrityConsentPath(base))
	if u.consents == nil {
		u.consents = newIntegrityConsentStore()
	}
	u.consentRevokeButtons = make(map[string]*widget.Clickable)
	for _, value := range cfg.AcknowledgedNoIntegrity {
		if addr, err := launcherAddress(strings.TrimSpace(value)); err == nil && !slices.Contains(u.acknowledgedNoIntegrity, addr) {
			u.acknowledgedNoIntegrity = append(u.acknowledgedNoIntegrity, addr)
		}
	}
	u.acknowledgedNoUpdater = cfg.AcknowledgedNoUpdater
	if u.server != "" {
		u.account.SetText(cfg.Account)
	}
	if retiredOnStartup && hadSettingsFile && base != "" {
		_ = u.save(u.settings())
	}
	u.game.SetText(cfg.Game)
	u.savedGame = cfg.Game
	u.launchArgs.SetText(cfg.LaunchArgs)
	u.savedArgs = cfg.LaunchArgs
	u.cascPackInput.SetText(cfg.CascPackPath)
	u.savedCascPack = cfg.CascPackPath
	u.resPackageInput.SetText(cfg.ResPackagePath)
	u.savedResPackage = cfg.ResPackagePath
	u.remember.Value = u.canContinueSaved()
	return u
}

func launcherColor(hex uint32) color.NRGBA {
	return color.NRGBA{R: byte(hex >> 16), G: byte(hex >> 8), B: byte(hex), A: 255}
}

func (u *launcherUI) loop() {
	u.decorated = strings.TrimSpace(os.Getenv("OPENWATCH_DECORATED")) == "1"
	u.w.Option(app.Title("OpenWatch"), app.Size(960, 660), app.MinSize(640, 580), app.Decorated(u.decorated))
	smoke := len(os.Args) == 2 && os.Args[1] == "--smoke-ui"
	feedCtx, stopFeed := context.WithCancel(context.Background())
	defer stopFeed()
	if !smoke {
		u.refreshServers(false)
		u.syncFeed(!u.startedFromUpdate || u.skipUpdateVersion != "", false)
		if selfupdate.Configured() {
			go u.pollFeedLoop(feedCtx)
		} else {
			u.maybeOpenNoUpdaterNotice()
		}
	}
	defer func() {
		for _, server := range u.servers {
			server.stopProbe()
		}
	}()
	var ops op.Ops
	for {
		switch event := u.w.Event().(type) {
		case app.DestroyEvent:
			return
		case *app.ClosingEvent:
			if u.busy {
				event.Abort()
				if u.busyKind == "launch" && !u.gameRunning && u.launchCancel != nil {
					u.launchCanceled = true
					u.closeAfterCancel = true
					u.launchCancel()
					u.status = "Cancelling launch…"
					u.statusIsError = false
				} else {
					u.status = "Wait for the current operation or close the game first."
				}
				u.w.Invalidate()
			}
		case app.Win32ViewEvent:
			u.hwnd = event.HWND
			applyLauncherWindowIcon(u.hwnd)
		case app.ConfigEvent:
			wasMinimized := u.windowMode == app.Minimized
			u.windowMode = event.Config.Mode
			if u.windowMode == app.Minimized {
				u.stopUnsavedServerProbes()
			} else if wasMinimized && !smoke && selfupdate.Configured() && !u.feedSyncing && time.Since(u.lastFeedSync) >= feedSyncInterval {
				u.syncFeed(true, false)
			}
		case app.FrameEvent:
			u.mu.Lock()
			posted := u.posted
			u.posted = nil
			u.mu.Unlock()
			for _, f := range posted {
				f()
			}
			u.updateWhenIdle()
			u.syncFallbackFonts()
			gtx := app.NewContext(&ops, event)
			u.draw(gtx)
			if !smoke {
				u.refreshVisibleServerStatus(gtx)
			}
			event.Frame(gtx.Ops)
			if smoke {
				return
			}
		}
	}
}

func (u *launcherUI) post(f func()) {
	u.mu.Lock()
	u.posted = append(u.posted, f)
	u.mu.Unlock()
	u.w.Invalidate()
}

type launcherActivity struct{ ui *launcherUI }

func (a launcherActivity) Write(raw []byte) (int, error) {
	line := string(raw)
	a.ui.post(func() {
		u := a.ui
		u.appendActivity(line)
		if strings.Contains(line, "The game runs.") {
			u.gameRunning = true
			u.invalidateSelectedServerStatus()
			u.status = "Game running."
		}
	})
	return len(raw), nil
}

func (u *launcherUI) clearActivity() {
	u.activity = ""
	u.activityStickEnd = true
	u.activityList.ScrollToEnd = false
	u.activityList.Position = layout.Position{}
}

func (u *launcherUI) appendActivity(line string) {
	const limit = 6500
	u.activity += line
	if len(u.activity) > limit {
		cut := len(u.activity) - limit
		if nl := strings.IndexByte(u.activity[cut:], '\n'); nl >= 0 {
			cut += nl + 1
		}
		dropped := strings.Count(u.activity[:cut], "\n")
		u.activity = strings.ToValidUTF8(u.activity[cut:], "")
		if !u.activityStickEnd && dropped > 0 {
			u.activityList.Position.First = max(0, u.activityList.Position.First-dropped)
		}
	}
}

func (u *launcherUI) failStatus(message string) {
	u.status = message
	u.statusIsError = message != ""
	if message == "" {
		return
	}
	if u.activity != "" && !strings.HasSuffix(u.activity, "\n") {
		u.appendActivity("\n")
	}
	u.appendActivity(message + "\n")
}

func (u *launcherUI) failAuth(message string) {
	u.authError = message
	u.authNotice = ""
	if message == "" {
		return
	}
	if !u.authModalOpen {
		u.status = message
	}
	if u.activity != "" && !strings.HasSuffix(u.activity, "\n") {
		u.appendActivity("\n")
	}
	u.appendActivity(message + "\n")
}

func (u *launcherUI) gamePath() string {
	return normalizeLauncherGamePath(u.game.Text(), runningUnderWine(), os.Stat)
}

func (u *launcherUI) hasUnsavedSettings() bool {
	return u.gamePath() != u.savedGame || u.launchArgs.Text() != u.savedArgs
}

func (u *launcherUI) task(status string, work func(io.Writer) (string, error)) {
	u.runTask("", status, false, work)
}

func (u *launcherUI) runTask(kind, status string, preserveDiag bool, work func(io.Writer) (string, error)) {
	if u.busy {
		return
	}
	if !preserveDiag {
		u.report, u.reportCopied = "", false
		u.clearActivity()
	}
	u.showProgress, u.progress = false, 0
	u.busy, u.busyKind = true, kind
	if kind == "signin" || kind == "register" {
		u.authError, u.authNotice = "", ""
	}
	if !u.authModalOpen || (kind != "signin" && kind != "register") {
		u.status = status
		u.statusIsError = false
	}
	go func() {
		result, err := work(launcherActivity{u})
		u.post(func() {
			u.busy = false
			u.busyKind = ""
			u.showProgress, u.progress = false, 0
			if u.launchCancel != nil {
				u.launchCancel()
				u.launchCancel = nil
			}
			u.launchCanceled = false
			if u.closeAfterCancel {
				u.closeAfterCancel = false
				u.w.Perform(system.ActionClose)
				return
			}
			if err != nil {
				if kind == "signin" {
					u.launchAfterSignIn = false
				}
				if u.authModalOpen && (kind == "signin" || kind == "register") {
					u.failAuth(err.Error())
				} else {
					u.failStatus(err.Error())
				}
				return
			}
			if result != "" {
				if u.authModalOpen && (kind == "signin" || kind == "register") {
					u.authNotice = result
					u.authError = ""
				} else {
					u.status = result
					u.statusIsError = false
				}
			}
			if kind == "signin" && u.launchAfterSignIn && u.session != nil && u.savedGame != "" {
				u.launchAfterSignIn = false
				u.playGame()
			}
		})
	}()
}

func (u *launcherUI) settings() launcherSettings {
	cfg := launcherSettings{
		Server: u.server, Account: strings.TrimSpace(u.account.Text()),
		Game: u.savedGame, LaunchArgs: u.savedArgs,
	}
	if u.session != nil {
		cfg.Server, cfg.Account = u.identity.Server, u.identity.Account
	}
	for _, server := range u.servers {
		if name := server.label; name != "" && name != server.given && name != presetLabel(server) {
			if cfg.Labels == nil {
				cfg.Labels = map[string]string{}
			}
			cfg.Labels[server.address] = name
		}
		if !server.savedAddress {
			continue
		}
		if server.preset || server.external {
			if !slices.Contains(cfg.SavedPresets, server.address) {
				cfg.SavedPresets = append(cfg.SavedPresets, server.address)
			}
		} else {
			if !slices.Contains(cfg.Servers, server.address) {
				cfg.Servers = append(cfg.Servers, server.address)
			}
		}
	}
	cfg.HiddenPresets = slices.Clone(u.hiddenPresets)
	if len(u.hiddenServers) > 0 {
		cfg.HiddenServers = slices.Clone(u.hiddenServers)
	}
	if len(u.acknowledgedNoIntegrity) > 0 {
		cfg.AcknowledgedNoIntegrity = slices.Clone(u.acknowledgedNoIntegrity)
	}
	cfg.AcknowledgedNoUpdater = u.acknowledgedNoUpdater
	cfg.CascPackPath = u.savedCascPack
	cfg.ResPackagePath = u.savedResPackage
	return cfg
}

func (u *launcherUI) save(cfg launcherSettings) error {
	if err := os.MkdirAll(u.base, 0700); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	return fileutil.WriteAtomic(filepath.Join(u.base, "settings.json"), raw, 0600)
}

func launcherAddress(value string) (string, error) {
	if s, ok, err := sshtunnel.Parse(value); ok {
		if err != nil {
			return "", err
		}
		return s.String(), nil
	}
	if value == "" {
		return "", errors.New("enter a hostname or IPv4 address")
	}
	if strings.Count(value, ":") > 1 {
		return "", errors.New("IPv6 addresses are not supported")
	}
	if !strings.Contains(value, ":") {
		value = net.JoinHostPort(value, strconv.Itoa(signon.DefaultPort))
	}
	host, port, err := net.SplitHostPort(value)
	n, portErr := strconv.Atoi(port)
	if err != nil || len(host) == 0 || len(host) > 253 || host[0] == '-' || portErr != nil || n < 1 || n > 65535 {
		return "", errors.New("invalid server address or port")
	}
	for _, c := range host {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '.' || c == '-' || c == '_') {
			return "", errors.New("enter a hostname or IPv4 address")
		}
	}
	return net.JoinHostPort(strings.ToLower(host), strconv.Itoa(n)), nil
}

// reach is where the server at addr signs in: through an SSH tunnel for an ssh:// server, which it starts, or keeps
// while its client runs; the SSH client asks for its password in a console window of its own.
func (u *launcherUI) reach(addr string, log io.Writer) (string, *sshtunnel.Tunnel, error) {
	u.tunnelMu.Lock()
	defer u.tunnelMu.Unlock()
	if t := u.tunnel; t != nil && t.Alive() && u.tunnelOf == addr {
		return t.SignOn(), t, nil
	}
	s, ok, err := sshtunnel.Parse(addr)
	if !ok || err != nil {
		return addr, nil, err
	}
	u.dropTunnel()
	t, err := sshtunnel.Start(s, sshtunnel.Options{KnownHostsFile: filepath.Join(u.base, "ssh_known_hosts")}, log, logx.New(log))
	if err != nil {
		return "", nil, err
	}
	u.tunnel, u.tunnelOf = t, addr
	return t.SignOn(), t, nil
}

// keepTunnel keeps a fallback's tunnel (throughFallback) for the server at addr. dropTunnel ends the one kept; both run
// under tunnelMu.
func (u *launcherUI) keepTunnel(addr string, t *sshtunnel.Tunnel) {
	u.tunnelMu.Lock()
	defer u.tunnelMu.Unlock()
	u.dropTunnel()
	u.tunnel, u.tunnelOf = t, addr
}

func (u *launcherUI) dropTunnel() {
	if u.tunnel != nil {
		u.tunnel.Close()
		u.tunnel, u.tunnelOf = nil, ""
	}
}

func launcherSecret(value string) bool {
	return len(value) > 0 && len(value) <= 1024 && !strings.ContainsAny(value, "\x00\r\n")
}

type launcherAuthAction int

const (
	launcherSignIn launcherAuthAction = iota
	launcherRegister
	launcherContinue
)

func (u *launcherUI) canContinueSaved() bool {
	cfg := u.settings()
	addr, err := launcherAddress(cfg.Server)
	return err == nil && u.saved[addr].matches(addr, cfg.Account)
}

func (u *launcherUI) noIntegrityAcknowledged(server string) bool {
	addr, err := launcherAddress(strings.TrimSpace(server))
	if err != nil {
		return false
	}
	return slices.Contains(u.acknowledgedNoIntegrity, addr)
}

func (u *launcherUI) clearNoIntegrityAck(server string) {
	addr, err := launcherAddress(strings.TrimSpace(server))
	if err != nil || !slices.Contains(u.acknowledgedNoIntegrity, addr) {
		return
	}
	u.acknowledgedNoIntegrity = slices.DeleteFunc(u.acknowledgedNoIntegrity, func(s string) bool { return s == addr })
	_ = u.save(u.settings())
}

func (u *launcherUI) signInAndPlay() {
	if u.busy || u.server == "" {
		return
	}
	if u.canContinueSaved() && u.savedGame != "" {
		u.launchAfterSignIn = true
		u.authenticate(launcherContinue)
		return
	}
	u.openAuthModalForPlay(&u.play)
}

func (u *launcherUI) authenticate(action launcherAuthAction) {
	if u.busy {
		return
	}
	register, useSaved := action == launcherRegister, action == launcherContinue
	cfg := u.settings()
	if cfg.Server == "" {
		u.failAuth("Choose or add a server before signing in.")
		return
	}
	addr, err := launcherAddress(cfg.Server)
	if err != nil {
		u.failAuth(err.Error())
		return
	}
	pass := u.password.Text()
	saved, remember := u.saved[addr], u.remember.Value
	if useSaved && !saved.matches(addr, cfg.Account) {
		u.failAuth("The saved login is for a different account or server. Enter your password.")
		u.manualLogin = true
		u.pendingFocus = &u.password
		return
	}
	if !launcherSecret(cfg.Account) || len(cfg.Account) > 255 {
		u.failAuth("Enter an account name and password.")
		u.pendingFocus = &u.account
		return
	}
	if !launcherSecret(pass) && !useSaved {
		u.failAuth("Enter an account name and password.")
		u.pendingFocus = &u.password
		return
	}
	code := u.invite.Text()
	usedAutoCode := false
	if register {
		if !u.needsManualInvite() {
			code = u.serverSignupCode(addr)
			usedAutoCode = code != ""
		}
		if pass != u.confirm.Text() {
			if u.needsManualInvite() {
				u.failAuth("Confirm your password and enter the invite code.")
			} else {
				u.failAuth("Passwords do not match.")
			}
			u.pendingFocus = &u.confirm
			return
		}
		if !launcherSecret(code) {
			u.manualInvite = true
			u.failAuth("Enter the server's invite code.")
			u.pendingFocus = &u.invite
			return
		}
		if err := signUpName(cfg.Account); err != nil {
			u.failAuth(err.Error() + ".")
			u.pendingFocus = &u.account
			return
		}
	}
	u.password.SetText("")
	u.confirm.SetText("")
	if !register {
		u.invite.SetText("")
	}
	secret := []byte(pass)
	kind := "signin"
	if register {
		kind = "register"
	}
	u.runTask(kind, "Contacting "+addr+"…", false, func(log io.Writer) (string, error) {
		defer func() { clear(secret) }()
		signAddr, tunnel, err := u.reach(addr, log) // before the sign-in's clock: the SSH password may be typed first
		if err != nil {
			return "", err
		}
		ctx, cancel := context.WithTimeout(context.Background(), signon.DefaultSignInTimeout)
		defer cancel()
		if register {
			v, err := srp.NewVerifier(rand.Reader, cfg.Account, secret, srp.DefaultIterations)
			if err != nil {
				return "", err
			}
			switch err := signon.SignUp(ctx, signAddr, cfg.Account, v, code); {
			case errors.Is(err, signon.ErrNameTaken):
				u.post(func() { u.pendingFocus = &u.account })
				return "", errors.New("account name is already taken")
			case errors.Is(err, signon.ErrNameNotAllowed):
				u.post(func() { u.pendingFocus = &u.account })
				return "", errors.New("account name is not allowed")
			case errors.Is(err, signon.ErrSignUpRefused) && oldNameNote(cfg.Account) != "":
				return "", fmt.Errorf("registration refused: %s", oldNameNote(cfg.Account))
			case errors.Is(err, signon.ErrSignUpRefused):
				if usedAutoCode {
					u.post(func() {
						u.manualInvite = true
						u.pendingFocus = &u.invite
					})
					return "", errors.New("this server requires an invite code; enter it below")
				}
				u.post(func() { u.pendingFocus = &u.invite })
				return "", errors.New("registration refused; check your invite code")
			case err != nil:
				return "", fmt.Errorf("could not reach server: %w", err)
			}
			u.post(func() {
				u.registering = false
				u.manualInvite = false
				u.invite.SetText("")
				u.pendingFocus = &u.password
			})
			return "Account created. Sign in to continue.", nil
		}
		if useSaved {
			var err error
			secret, err = dpapi(saved.Encrypted, loginEntropy(addr, cfg.Account), false)
			if err != nil {
				u.post(func() {
					u.manualLogin = true
					u.pendingFocus = &u.password
				})
				return "", errors.New("could not unlock saved password; enter it again")
			}
		}
		session, err := signon.SignIn(ctx, signAddr, cfg.Account, secret)
		if errors.Is(err, signon.ErrSignInFailed) {
			if useSaved {
				u.post(func() {
					u.manualLogin = true
					u.pendingFocus = &u.password
				})
				return "", errors.New("saved login rejected; enter your password")
			}
			u.post(func() { u.pendingFocus = &u.password })
			return "", errors.New("sign-in failed; check your account and password")
		}
		if err != nil {
			return "", fmt.Errorf("could not reach the sign-in service: %w", err)
		}
		if tunnel != nil {
			if err := tunnel.Check(session.Welcome); err != nil {
				return "", err
			}
		} else { // the freeze check of a direct sign-in, and its SSH fallback
			again, fell, err := throughFallbackWithKnownHosts(context.Background(), session, filepath.Join(u.base, "ssh_known_hosts"), func(at string) (*signon.Session, error) {
				ctx, cancel := context.WithTimeout(context.Background(), signon.DefaultSignInTimeout)
				defer cancel()
				return signon.SignIn(ctx, at, cfg.Account, secret)
			}, log, logx.New(log))
			if err != nil {
				return "", err
			}
			if fell != nil {
				session, tunnel = again, fell
				u.keepTunnel(addr, fell)
			}
		}
		if err := u.save(cfg); err != nil {
			return "", err
		}
		status := ""
		if !useSaved && remember {
			r, err := writeRememberedLogin(u.base, addr, cfg.Account, secret)
			if err != nil {
				status = "Signed in. Windows could not save the encrypted login."
			} else {
				u.post(func() { u.saved[addr] = r })
			}
		} else if !useSaved && saved.matches(addr, cfg.Account) {
			if err := forgetRememberedLogin(u.base, addr); err != nil {
				status = "Signed in. Could not remove the previous saved login."
			} else {
				u.post(func() { delete(u.saved, addr) })
			}
		}
		cfg.Server = addr
		u.post(func() {
			u.session, u.sessionTunnel, u.identity, u.signedInAt = session, tunnel, cfg, time.Now()
			u.status = ""
			u.authError, u.authNotice = "", ""
			u.authModalOpen = false
			u.manualLogin = false
			u.page = "Connection"
			u.list.Position = layout.Position{}
			u.pendingFocus = &u.play
			if notice := classifyServerVersion(session.Welcome.ServerVersion, session.Welcome.ServerCommit, session.Welcome.ServerProtocol, true, version.Release, u.minServerVersion); notice.State != serverVersionOK {
				u.appendActivity("[server] " + notice.Summary + "\n")
			}
			u.invalidateSelectedServerStatus()
			u.refreshServers(false)
		})
		return status, nil
	})
}

func (u *launcherUI) readyToPlay(tunnelClosed bool) bool {
	if u.session == nil {
		return false
	}
	if tunnelClosed || time.Since(u.signedInAt) >= time.Hour {
		u.signOutSession()
		msg := "Sign in again before starting the game."
		if tunnelClosed {
			msg = "The SSH connection closed. " + msg
		}
		u.failStatus(msg)
		return false
	}
	return true
}

func (u *launcherUI) prepareClientProfile(gamePath string, log io.Writer) (string, error) {
	exe, err := launcher.FindExecutable(gamePath, "")
	if err != nil {
		return "", err
	}
	if err := checkLauncherGameName(exe); err != nil {
		return "", err
	}
	profilePath := clientprofile.DefaultPath(u.base)
	fmt.Fprintf(log, "Checking local client profile (%s)...\n", filepath.Base(profilePath))
	prof, err := clientprofile.LoadOrPrepare(profilePath, exe)
	if err != nil {
		return "", fmt.Errorf("preparing local client profile: %w", err)
	}
	if err := clientprofile.Apply(prof); err != nil {
		return "", fmt.Errorf("applying local client profile: %w", err)
	}
	fmt.Fprintf(log, "Local client profile ready.\n")
	return exe, nil
}

func (u *launcherUI) consentRevokeButton(server string) *widget.Clickable {
	if u.consentRevokeButtons == nil {
		u.consentRevokeButtons = make(map[string]*widget.Clickable)
	}
	btn, ok := u.consentRevokeButtons[server]
	if !ok {
		btn = new(widget.Clickable)
		u.consentRevokeButtons[server] = btn
	}
	return btn
}

func (u *launcherUI) openIntegrityConsent(launchAfter bool) {
	if u.session == nil || u.session.Welcome.Integrity == nil {
		return
	}
	u.consentOpen = true
	u.consentLaunch = launchAfter
	u.consentError = ""
	u.list.Position = layout.Position{}
	u.pendingFocus = &u.consentDecline
}

func (u *launcherUI) declineIntegrityConsent() {
	wasLaunch := u.consentLaunch
	u.consentOpen = false
	u.consentLaunch = false
	u.consentError = ""
	u.list.Position = layout.Position{}
	if wasLaunch {
		u.status = "Launch cancelled: integrity consent declined."
		u.pendingFocus = &u.play
	} else {
		u.pendingFocus = &u.reviewPolicy
	}
}

func (u *launcherUI) acceptIntegrityConsent() {
	if u.busy || u.session == nil || u.session.Welcome.Integrity == nil {
		return
	}
	disc := *u.session.Welcome.Integrity
	if err := disc.Validate(); err != nil {
		u.consentError = fmt.Sprintf("Invalid server integrity disclosure: %v", err)
		u.appendActivity(u.consentError + "\n")
		return
	}
	server := u.identity.Server
	if server == "" {
		server = u.server
	}
	if u.consents == nil {
		u.consents = newIntegrityConsentStore()
	}
	prevRec, hadPrev := u.consents.get(server)
	u.consents.accept(server, disc, time.Now().UTC())
	if err := u.consents.save(integrityConsentPath(u.base)); err != nil {
		if hadPrev {
			u.consents.putNormalized(server, prevRec)
		} else {
			u.consents.revoke(server)
		}
		u.consentError = fmt.Sprintf("Could not save integrity consent: %v", err)
		u.appendActivity(u.consentError + "\n")
		return
	}
	launchAfter := u.consentLaunch
	u.consentOpen = false
	u.consentLaunch = false
	u.consentError = ""
	u.list.Position = layout.Position{}
	if launchAfter {
		u.playGame()
	} else {
		u.status = "Integrity consent saved for " + server + "."
		u.pendingFocus = &u.reviewPolicy
	}
}

func (u *launcherUI) revokeIntegrityConsent(server string) {
	if u.busy || u.consents == nil {
		return
	}
	prevRec, hadPrev := u.consents.get(server)
	if !hadPrev {
		return
	}
	if !u.consents.revoke(server) {
		return
	}
	if err := u.consents.save(integrityConsentPath(u.base)); err != nil {
		u.consents.putNormalized(server, prevRec)
		u.failStatus(fmt.Sprintf("Could not update integrity consent: %v", err))
		return
	}
	delete(u.consentRevokeButtons, server)
	u.status = "Revoked integrity consent for " + server + "."
}

func (u *launcherUI) maybeOpenNoUpdaterNotice() {
	if selfupdate.Configured() || u.acknowledgedNoUpdater || u.noUpdaterOpen {
		return
	}
	u.noUpdaterOpen = true
	u.noUpdaterList.Position = layout.Position{}
	u.pendingFocus = &u.noUpdaterAck
}

func (u *launcherUI) dismissNoUpdaterNotice() {
	if !u.noUpdaterOpen {
		return
	}
	u.noUpdaterOpen = false
	if !u.acknowledgedNoUpdater {
		u.acknowledgedNoUpdater = true
		_ = u.save(u.settings())
	}
	u.pendingFocus = &u.play
}

func (u *launcherUI) openNoIntegrityWarning() {
	if u.busy || u.session == nil {
		return
	}
	u.dismissServerControls()
	u.noIntegrityOpen = true
	u.noIntegrityRemember.Value = false
	u.noIntegrityList.Position = layout.Position{}
	u.pendingFocus = &u.noIntegrityCancel
}

func (u *launcherUI) closeNoIntegrityWarning() {
	if u.busy {
		return
	}
	u.noIntegrityOpen = false
	u.noIntegrityRemember.Value = false
	u.status = "Launch cancelled."
	u.statusIsError = false
	u.pendingFocus = &u.play
}

func (u *launcherUI) acceptNoIntegrityWarning() {
	if u.busy || u.session == nil {
		return
	}
	server := u.identity.Server
	if server == "" {
		server = u.server
	}
	if u.noIntegrityRemember.Value {
		if addr, err := launcherAddress(strings.TrimSpace(server)); err == nil && !slices.Contains(u.acknowledgedNoIntegrity, addr) {
			u.acknowledgedNoIntegrity = append(u.acknowledgedNoIntegrity, addr)
			_ = u.save(u.settings())
		}
	}
	u.noIntegrityOpen = false
	u.noIntegrityRemember.Value = false
	u.launchGame(true)
}

func (u *launcherUI) playGame() {
	u.launchGame(false)
}

func (u *launcherUI) launchGame(skipNoIntegrityPrompt bool) {
	if u.busy {
		return
	}
	tunnel := u.sessionTunnel
	if !u.readyToPlay(tunnel != nil && !tunnel.Alive()) {
		return
	}
	cfg, session := u.settings(), u.session
	if cfg.Game == "" {
		u.openPage("Settings")
		u.failStatus("Select the game executable first.")
		u.pendingFocus = &u.game
		return
	}
	gameArgs, err := launcherGameArgs(cfg.LaunchArgs)
	if err != nil {
		u.openPage("Settings")
		u.failStatus(err.Error())
		u.pendingFocus = &u.launchArgs
		return
	}
	acceptedDigest := ""
	if session.Welcome.RequiresIntegrityConsent() {
		u.clearNoIntegrityAck(cfg.Server)
		disc := *session.Welcome.Integrity
		if err := disc.Validate(); err != nil {
			u.failStatus(fmt.Sprintf("Invalid server integrity disclosure: %v", err))
			return
		}
		if !u.consents.hasConsent(cfg.Server, disc.Digest) {
			u.openIntegrityConsent(true)
			return
		}
		acceptedDigest = disc.Digest
	} else if !skipNoIntegrityPrompt && !u.noIntegrityAcknowledged(cfg.Server) {
		u.openNoIntegrityWarning()
		return
	}
	launchCtx, launchCancel := context.WithCancel(context.Background())
	u.launchCancel = launchCancel
	u.launchCanceled = false
	u.runTask("launch", "Starting the game…", false, func(log io.Writer) (result string, failure error) {
		defer launchCancel()
		var gameLog string
		var preserveResult bool
		var failureSummary string
		var sessionInvalid bool
		report := newLoginReport(len(gameArgs) > 0, tunnel != nil, func(status, text string) {
			u.post(func() {
				u.report, u.reportCopied = text, false
				u.status = status
				u.statusIsError = false
				u.appendActivity("[login] " + status + "\n")
			})
		})
		defer func() {
			summary := report.finish(u.base, gameLog)
			if failure == nil && !preserveResult {
				result = summary + " Sign in to play again."
			}
		}()
		exe, err := u.prepareClientProfile(cfg.Game, log)
		if err != nil {
			report.fail(err.Error())
			return "", err
		}
		in, err := launcherInstallFor(u.base, exe)
		if err != nil {
			report.fail(err.Error())
			return "", err
		}
		if running, err := casc.Running(context.Background(), in.game, filepath.Base(in.exe)); err != nil {
			report.fail(err.Error())
			return "", err
		} else if running {
			msg := "The game client is already running from this installation."
			report.fail(msg)
			return "", errors.New(msg)
		}
		if err := u.save(cfg); err != nil {
			report.fail(err.Error())
			return "", err
		}
		u.post(func() {
			u.savedGame = cfg.Game
			u.savedArgs = cfg.LaunchArgs
			u.lastLogsDir = in.paths.Logs
		})
		dll, err := launcherDLL(u.base, u.self)
		if err != nil {
			report.fail(err.Error())
			return "", err
		}
		server := cfg.Server
		if tunnel != nil {
			server = tunnel.SignOn()
		}
		args := []string{server, "--account", cfg.Account, "--game", in.exe, "--dll", dll}
		args = append(args, gameArgs...)
		startedAt := time.Now()
		code := runJoinWithContent(args, strings.NewReader(""), log, log, joinEnvironment{
			ctx:    launchCtx,
			notice: report.note, onGameLog: func(path string) { gameLog = path },
			onPolicyProgress: func(p cleanpolicy.VerifyProgress, done bool) {
				if done {
					u.post(func() {
						if u.busy && u.busyKind == "launch" {
							u.showProgress, u.progress = false, 0
						}
					})
					return
				}
				msg, frac := formatVerifyProgress(p)
				u.post(func() {
					if u.busy && u.busyKind == "launch" && !u.launchCanceled {
						u.status = msg
						u.statusIsError = false
						u.showProgress, u.progress = true, frac
					}
				})
			},
			onSessionInvalid: func() { sessionInvalid = true },
			onFailure: func(summary string) {
				failureSummary = summary
				report.fail(summary)
			},
			root:                    in.paths.Root,
			session:                 session,
			tunnel:                  tunnel,
			profilePrepared:         true,
			consentPath:             integrityConsentPath(u.base),
			integrityAcceptedDigest: acceptedDigest,
		})
		dumpPath, dumpKind := findRecentCrashDump(in.paths.Logs, startedAt)
		if dumpPath != "" {
			fmt.Fprintf(log, "Detected %s minidump: %s\n", dumpKind, filepath.Base(dumpPath))
		}
		// Keep the sign-in session alive when local pre-flight fails, unless the game started or the server rejected it.
		started := report.didStart()
		u.post(func() {
			u.gameRunning = false
			u.invalidateSelectedServerStatus()
			if started || sessionInvalid {
				u.session, u.sessionTunnel = nil, nil
				u.identity = launcherSettings{}
				u.signedInAt = time.Time{}
			}
			u.consentOpen, u.consentLaunch = false, false
			u.list.Position = layout.Position{}
		})
		if dumpPath != "" {
			if code != 0 {
				return "", fmt.Errorf("game exited with a %s dump (%s); open Settings → Diagnostics to export logs", dumpKind, filepath.Base(dumpPath))
			}
			preserveResult = true
			return fmt.Sprintf("Game closed (%s dump saved: %s). Open Settings → Diagnostics to export logs.", dumpKind, filepath.Base(dumpPath)), nil
		}
		if code != 0 {
			if failureSummary != "" {
				return "", errors.New(failureSummary)
			}
			return "", errors.New("Could not start the game. Check Activity.")
		}
		return "Game closed. Sign in to play again.", nil
	})
}

func (u *launcherUI) gameField() layout.Widget {
	return func(gtx layout.Context) layout.Dimensions {
		return layout.Flex{Alignment: layout.End}.Layout(gtx,
			layout.Flexed(1, u.field(&u.game, "Game executable")),
			layout.Rigid(layout.Spacer{Width: 8}.Layout),
			layout.Rigid(u.browseGame()))
	}
}

func (u *launcherUI) browseGame() layout.Widget {
	return func(gtx layout.Context) layout.Dimensions {
		if u.busy {
			gtx = gtx.Disabled()
		} else if u.browse.Clicked(gtx) {
			owner := u.hwnd
			startDir := initialBrowseDir(u.game.Text(), runningUnderWine(), os.Stat)
			u.runTask("prepare", "Choose game executable…", true, func(log io.Writer) (string, error) {
				path := launcherPickFile(owner, "Select "+launcherGameExe, launcherGameExe, launcherGameExe, startDir)
				if path == "" {
					return "Game selection cancelled.", nil
				}
				if err := checkLauncherGameName(path); err != nil { // the dialog also takes a typed name
					return "", err
				}
				u.post(func() { u.game.SetText(path) })
				if _, err := u.prepareClientProfile(path, log); err != nil {
					return "", err
				}
				cfg := u.settings()
				cfg.Game = path
				if err := u.save(cfg); err != nil {
					return "", err
				}
				u.post(func() { u.savedGame = path })
				return "Game selected. Local client profile ready.", nil
			})
			gtx.Execute(op.InvalidateCmd{})
		}
		b := material.Button(u.theme, &u.browse, "Browse…")
		b.Background, b.Color = launcherColor(launcherControl), launcherColor(launcherInk)
		if u.browse.Hovered() {
			b.Background = launcherColor(launcherHover)
		}
		b.CornerRadius, b.TextSize = 8, 14
		b.Inset = layout.Inset{Top: 12, Bottom: 12, Left: 16, Right: 16}
		borderColor := uint32(launcherLine)
		if gtx.Focused(&u.browse) {
			borderColor = launcherInk
		}
		border := widget.Border{Color: launcherColor(borderColor), Width: 1, CornerRadius: 8}
		return border.Layout(gtx, b.Layout)
	}
}

// SPDX-FileCopyrightText: Copyright (C) 2026 OpenWatch Team
// SPDX-License-Identifier: LicenseRef-OpenWatch-Snapshot-1.0

//go:build owclient

package main

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"openwatch/internal/selfupdate"
	"openwatch/internal/signon"
	"openwatch/internal/testutil"
	"openwatch/internal/version"
)

// Catches: an update that restarts the launcher under a player who is signed in, in a game, busy, editing, or typing a password.
func TestAnUpdateWaitsForThePlayer(t *testing.T) {
	for name, hold := range map[string]func(*launcherUI){
		"signed in":      func(u *launcherUI) { u.session = &signon.Session{} },
		"auth modal":     func(u *launcherUI) { u.authModalOpen = true },
		"no-integrity":   func(u *launcherUI) { u.noIntegrityOpen = true },
		"consent open":   func(u *launcherUI) { u.consentOpen = true },
		"in a game":      func(u *launcherUI) { u.gameRunning = true },
		"busy":           func(u *launcherUI) { u.busy = true },
		"registering":    func(u *launcherUI) { u.registering = true },
		"adding server":  func(u *launcherUI) { u.addingServer = true },
		"editing server": func(u *launcherUI) { u.editingServer = &launcherServer{address: "127.0.0.1:13726"} },
		"unsaved game":   func(u *launcherUI) { u.game.SetText(`C:\Games\Client.exe`) },
		"unsaved args":   func(u *launcherUI) { u.launchArgs.SetText("--unsaved=1") },
		"typing":         func(u *launcherUI) { u.password.SetText("p") },
	} {
		u := newLauncherUI(t.TempDir(), "")
		u.update = &selfupdate.Release{Version: "v0.0.14"}
		hold(u)
		u.updateWhenIdle()
		if u.update == nil {
			t.Errorf("%s: the update began", name)
		}
	}
}

func TestApplySyncedServersClearDoesNotDropOpenAuthTarget(t *testing.T) {
	u := newLauncherUI(t.TempDir(), "")
	u.applySyncedServers([]selfupdate.ServerEntry{{Address: "auth.example:13726", Label: "Auth Server"}}, false, nil)
	if u.server != "auth.example:13726" {
		t.Fatalf("expected auto-selected synced server, got %q", u.server)
	}
	u.openAuthModal(false)
	_, _, removed := u.applySyncedServers(nil, true, nil)
	if removed != 0 || u.server != "auth.example:13726" || u.findServer("auth.example:13726") == nil {
		t.Fatalf("feed clear dropped active auth modal server: removed=%d server=%q", removed, u.server)
	}
}

func TestApplySyncedServersRespectsRenamesHiddenAndRetirement(t *testing.T) {
	base := t.TempDir()
	u := newLauncherUI(base, "")

	added, updated, removed := u.applySyncedServers([]selfupdate.ServerEntry{
		{Address: "na.example:13726", Label: "NA East"},
		{Address: "eu.example:13726", Label: "EU Central"},
	}, false, nil)
	if added != 2 || updated != 0 || removed != 0 {
		t.Fatalf("first sync: got (%d,%d,%d), want (2,0,0)", added, updated, removed)
	}
	if u.server != "na.example:13726" {
		t.Fatalf("expected auto-select first synced server, got %q", u.server)
	}

	// User renames NA East and hides EU Central.
	na := u.findServer("na.example:13726")
	if err := u.editServer(na, "My Custom Name", "na.example:13726"); err != nil {
		t.Fatal(err)
	}
	if err := u.removeServer("eu.example:13726"); err != nil {
		t.Fatal(err)
	}

	// Next feed sync renames NA East upstream, keeps EU Central, and adds Asia; user custom name & hide must persist.
	added, updated, removed = u.applySyncedServers([]selfupdate.ServerEntry{
		{Address: "na.example:13726", Label: "NA East v2"},
		{Address: "eu.example:13726", Label: "EU Central"},
		{Address: "ap.example:13726", Label: "Asia"},
	}, false, nil)
	if added != 1 || updated != 1 || removed != 0 {
		t.Fatalf("second sync: got (%d,%d,%d), want (1,1,0)", added, updated, removed)
	}
	if u.findServer("na.example:13726").label != "My Custom Name" {
		t.Fatalf("user custom label overwritten: %q", u.findServer("na.example:13726").label)
	}
	if u.findServer("eu.example:13726") != nil {
		t.Fatal("hidden synced server reappeared")
	}
	if u.findServer("ap.example:13726") == nil {
		t.Fatal("newly added synced server missing")
	}

	// Retiring Asia from the feed removes it cleanly while keeping explicitly saved NA East.
	_, _, removed = u.applySyncedServers([]selfupdate.ServerEntry{
		{Address: "na.example:13726", Label: "NA East v2"},
	}, false, nil)
	if removed != 1 || u.findServer("ap.example:13726") != nil {
		t.Fatalf("retired server was not pruned: removed=%d", removed)
	}
	if u.findServer("na.example:13726") == nil {
		t.Fatal("saved server was pruned")
	}
}

func TestRetiredOfficialServerRemovedEvenWhenPreviouslySavedAndOnRestart(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	manifest, err := selfupdate.Sign(priv, selfupdate.Release{
		Servers: []selfupdate.ServerEntry{
			{Address: "na.example:13726", Label: "(NA East) Live"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		if q.URL.Path == "/"+selfupdate.ManifestName {
			w.Write(manifest)
			return
		}
		http.NotFound(w, q)
	}))
	oldURL, oldKey := selfupdate.URL, selfupdate.Key
	selfupdate.URL = srv.URL
	selfupdate.Key = base64.StdEncoding.EncodeToString(pub)
	t.Cleanup(func() { srv.Close(); selfupdate.URL, selfupdate.Key = oldURL, oldKey })

	base := t.TempDir()
	u := newLauncherUI(base, "")
	u.applySyncedServers([]selfupdate.ServerEntry{
		{Address: "na.example:13726", Label: "(NA East) Live"},
		{Address: "old-eu.example:13726", Label: "(EU) Retired"},
	}, false, nil)
	// User explicitly selects the EU server (saving it into savedPresets) and also adds a custom server.
	if err := u.selectServer("old-eu.example:13726"); err != nil {
		t.Fatal(err)
	}
	u.addingServer = true
	if err := u.selectServer("custom.example:13726"); err != nil {
		t.Fatal(err)
	}
	u.addingServer = false
	if err := u.selectServer("old-eu.example:13726"); err != nil {
		t.Fatal(err)
	}

	// Feed retires old-eu even without ClearServers: must drop old-eu, switch away, persist cleanup, and keep custom.
	_, _, removed := u.applySyncedServers([]selfupdate.ServerEntry{
		{Address: "na.example:13726", Label: "(NA East) Live"},
	}, false, nil)
	if removed != 1 || u.findServer("old-eu.example:13726") != nil {
		t.Fatalf("retired official server was not removed: removed=%d", removed)
	}
	if u.findServer("custom.example:13726") == nil {
		t.Fatal("user-added custom server was removed")
	}
	if u.server == "old-eu.example:13726" || u.server == "" {
		t.Fatalf("unexpected selected server after retirement: %q", u.server)
	}

	// Simulate an older client upgrading with old-eu still lingering in settings.json savedPresets + server,
	// while synced-servers.json only advertises na.example:13726.
	if _, err := selfupdate.SyncFrom(context.Background(), "", base); err != nil {
		t.Fatal(err)
	}
	raw := `{"server":"old-eu.example:13726","servers":["custom.example:13726"],"savedPresets":["na.example:13726","old-eu.example:13726"]}`
	if err := os.WriteFile(filepath.Join(base, "settings.json"), []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}

	u2 := newLauncherUI(base, "")
	if u2.findServer("old-eu.example:13726") != nil {
		t.Fatal("startup resurrected retired official server from savedPresets as a bare IP")
	}
	if u2.findServer("custom.example:13726") == nil {
		t.Fatal("startup dropped user-added custom server")
	}
	if u2.findServer("na.example:13726") == nil {
		t.Fatal("startup dropped live synced server")
	}
	if u2.server == "old-eu.example:13726" || u2.server == "" {
		t.Fatalf("startup kept retired server selected: %q", u2.server)
	}
	// Verify settings.json on disk was also cleaned of old-eu.
	diskRaw, err := os.ReadFile(filepath.Join(base, "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(diskRaw, []byte("old-eu.example")) {
		t.Fatalf("retired official server lingered in settings.json after startup cleanup: %s", string(diskRaw))
	}
}

func TestSyncedServerHostFieldLoadsAndUpdates(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	manifest, err := selfupdate.Sign(priv, selfupdate.Release{
		Servers: []selfupdate.ServerEntry{
			{Address: "east1.example:13726", Label: "NA East 1", Host: "Glorp"},
			{Address: "eu.example:13726", Label: "EU Frankfurt", Host: "Logo"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		if q.URL.Path == "/"+selfupdate.ManifestName {
			w.Write(manifest)
			return
		}
		http.NotFound(w, q)
	}))
	oldURL, oldKey := selfupdate.URL, selfupdate.Key
	selfupdate.URL = srv.URL
	selfupdate.Key = base64.StdEncoding.EncodeToString(pub)
	t.Cleanup(func() { srv.Close(); selfupdate.URL, selfupdate.Key = oldURL, oldKey })

	base := t.TempDir()
	if _, err := selfupdate.SyncFrom(context.Background(), "", base); err != nil {
		t.Fatal(err)
	}
	u := newLauncherUI(base, "")
	if s := u.findServer("east1.example:13726"); s == nil || s.label != "NA East 1" || s.host != "Glorp" {
		t.Fatalf("unexpected east1 after cached load: %+v", s)
	}
	if s := u.findServer("eu.example:13726"); s == nil || s.label != "EU Frankfurt" || s.host != "Logo" {
		t.Fatalf("unexpected eu after cached load: %+v", s)
	}

	_, updated, _ := u.applySyncedServers([]selfupdate.ServerEntry{
		{Address: "east1.example:13726", Label: "NA East 1", Host: "Glorp"},
		{Address: "eu.example:13726", Label: "EU Frankfurt", Host: "Logo2K"},
	}, false, nil)
	if updated != 1 || u.findServer("eu.example:13726").host != "Logo2K" {
		t.Fatalf("host update failed: updated=%d host=%q", updated, u.findServer("eu.example:13726").host)
	}
}

func TestFeedOrderPreservedAndRetiredServersPrunesMigratedEntries(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	manifest, err := selfupdate.Sign(priv, selfupdate.Release{
		Servers: []selfupdate.ServerEntry{
			{Address: "east1.example:13726", Label: "NA East 1", Host: "Glorp"},
			{Address: "east2.example:13726", Label: "NA East 2", Host: "Logo2K"},
			{Address: "eu.example:13726", Label: "EU Frankfurt", Host: "Logo2K"},
		},
		RetiredServers: []string{"old-triple.example:13726"},
	})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		if q.URL.Path == "/"+selfupdate.ManifestName {
			w.Write(manifest)
			return
		}
		http.NotFound(w, q)
	}))
	oldURL, oldKey := selfupdate.URL, selfupdate.Key
	selfupdate.URL = srv.URL
	selfupdate.Key = base64.StdEncoding.EncodeToString(pub)
	t.Cleanup(func() { srv.Close(); selfupdate.URL, selfupdate.Key = oldURL, oldKey })

	base := t.TempDir()
	if _, err := selfupdate.SyncFrom(context.Background(), "", base); err != nil {
		t.Fatal(err)
	}
	// Simulate v1.0.19 having migrated old-triple into cfg.Servers, selected NA East 2, plus a real custom server.
	raw := `{"server":"east2.example:13726","servers":["old-triple.example:13726","custom.example:13726"],"savedPresets":["east2.example:13726","east1.example:13726"]}`
	if err := os.WriteFile(filepath.Join(base, "settings.json"), []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}

	u := newLauncherUI(base, "")
	if u.findServer("old-triple.example:13726") != nil {
		t.Fatal("retired_servers entry survived startup from cfg.Servers")
	}
	if u.server != "east2.example:13726" {
		t.Fatalf("selected server changed unexpectedly: %q", u.server)
	}
	wantOrder := []string{"east1.example:13726", "east2.example:13726", "eu.example:13726", "custom.example:13726"}
	if len(u.servers) != len(wantOrder) {
		t.Fatalf("server count = %d, want %d", len(u.servers), len(wantOrder))
	}
	for i, addr := range wantOrder {
		if u.servers[i].address != addr {
			t.Fatalf("row %d = %q, want %q", i, u.servers[i].address, addr)
		}
	}
	diskRaw, err := os.ReadFile(filepath.Join(base, "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(diskRaw, []byte("old-triple.example")) {
		t.Fatalf("retired server lingered on disk: %s", string(diskRaw))
	}

	// Live applySyncedServers also prunes a retired IP migrated into cfg.Servers and snaps order to feed order.
	u.servers = append([]*launcherServer{{address: "migrated.example:13726", savedAddress: true}}, u.servers...)
	_, _, removed := u.applySyncedServers([]selfupdate.ServerEntry{
		{Address: "eu.example:13726", Label: "EU Frankfurt", Host: "Logo2K"},
		{Address: "east1.example:13726", Label: "NA East 1", Host: "Glorp"},
		{Address: "east2.example:13726", Label: "NA East 2", Host: "Logo2K"},
	}, false, []string{"migrated.example:13726"})
	if removed != 1 || u.findServer("migrated.example:13726") != nil {
		t.Fatalf("live retired_servers did not prune migrated entry: removed=%d", removed)
	}
	wantLive := []string{"eu.example:13726", "east1.example:13726", "east2.example:13726", "custom.example:13726"}
	for i, addr := range wantLive {
		if u.servers[i].address != addr {
			t.Fatalf("live row %d = %q, want %q", i, u.servers[i].address, addr)
		}
	}
}

func TestLauncherLoadsVerifiedCachedFeedServersOffline(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	manifest, err := selfupdate.Sign(priv, selfupdate.Release{
		Servers: []selfupdate.ServerEntry{
			{Address: "vps.example:13726", Label: "Community VPS"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		if q.URL.Path == "/"+selfupdate.ManifestName {
			w.Write(manifest)
			return
		}
		http.NotFound(w, q)
	}))
	oldURL, oldKey := selfupdate.URL, selfupdate.Key
	selfupdate.URL = srv.URL
	selfupdate.Key = base64.StdEncoding.EncodeToString(pub)
	t.Cleanup(func() { srv.Close(); selfupdate.URL, selfupdate.Key = oldURL, oldKey })

	base := t.TempDir()
	if _, err := selfupdate.SyncFrom(context.Background(), "", base); err != nil {
		t.Fatal(err)
	}
	srv.Close()

	// Fresh launcher startup offline must load the verified cached VPS server.
	u := newLauncherUI(base, "")
	s := u.findServer("vps.example:13726")
	if s == nil || s.label != "Community VPS" || !s.synced {
		t.Fatalf("cached VPS server not loaded on startup: %+v", s)
	}
}

func TestSyncedSignupCodeAutoFillAndFallback(t *testing.T) {
	base := t.TempDir()
	u := newLauncherUI(base, "")

	u.applySyncedServers([]selfupdate.ServerEntry{
		{Address: "public.example:13726", Label: "Public Server", SignupCode: "open-123"},
		{Address: "private.example:13726", Label: "Private Server"},
	}, false, nil)

	if u.server != "public.example:13726" {
		t.Fatalf("expected public server selected, got %q", u.server)
	}
	if got := u.serverSignupCode(u.server); got != "open-123" {
		t.Fatalf("serverSignupCode = %q, want open-123", got)
	}
	if u.needsManualInvite() {
		t.Fatal("expected synced signup code to hide manual invite field")
	}

	// Fallback when server rejects auto-filled code must reveal the manual invite field.
	u.openAuthModal(true)
	u.manualInvite = true
	if !u.needsManualInvite() {
		t.Fatal("expected manualInvite fallback to require manual invite field")
	}
	u.closeAuth()
	if u.manualInvite {
		t.Fatal("closeAuth did not reset manualInvite")
	}

	// Private server without a synced signup code still requires manual entry.
	if err := u.selectServer("private.example:13726"); err != nil {
		t.Fatal(err)
	}
	if !u.needsManualInvite() {
		t.Fatal("expected private server without synced code to require manual invite")
	}

	// Clearing signup_code upstream clears it on the live server entry immediately.
	if err := u.selectServer("public.example:13726"); err != nil {
		t.Fatal(err)
	}
	u.applySyncedServers([]selfupdate.ServerEntry{
		{Address: "public.example:13726", Label: "Public Server"},
	}, false, nil)
	if !u.needsManualInvite() || u.serverSignupCode("public.example:13726") != "" {
		t.Fatal("clearing signup_code upstream did not restore manual invite requirement")
	}
}

func TestLauncherBackgroundFeed404IsQuiet(t *testing.T) {
	pub, _, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.NotFoundHandler())
	oldURL, oldKey := selfupdate.URL, selfupdate.Key
	selfupdate.URL = srv.URL
	selfupdate.Key = base64.StdEncoding.EncodeToString(pub)
	t.Cleanup(func() { srv.Close(); selfupdate.URL, selfupdate.Key = oldURL, oldKey })

	u := newLauncherUI(t.TempDir(), "")
	drain := func() {
		u.mu.Lock()
		posted := u.posted
		u.posted = nil
		u.mu.Unlock()
		for _, fn := range posted {
			fn()
		}
	}
	// Background startup poll stays silent on 404.
	u.syncFeed(true, false)
	testutil.WaitFor(t, "background 404 sync", func() bool { drain(); return !u.feedSyncing })
	if u.status != "" {
		t.Fatalf("background 404 leaked status: %q", u.status)
	}
	// Explicit manual Refresh reports the feed error.
	u.syncFeed(false, true)
	testutil.WaitFor(t, "manual refresh 404 sync", func() bool { drain(); return !u.feedSyncing })
	if u.status == "" {
		t.Fatal("manual Refresh 404 did not report status")
	}
}

func makeTestLauncherUpdateZip(t *testing.T, body []byte) ([]byte, string) {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, err := zw.Create(launcherPackFolder + "/" + launcherProgram)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(body); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(buf.Bytes())
	return buf.Bytes(), hex.EncodeToString(sum[:])
}

func TestFeedSyncIntervalIs60Seconds(t *testing.T) {
	if feedSyncInterval != 60*time.Second {
		t.Fatalf("feedSyncInterval = %v, want 60s", feedSyncInterval)
	}
}

func TestOpenLauncherAutoUpdatesWhenIdleAndAfterGameExit(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	zipBytes, zipSHA := makeTestLauncherUpdateZip(t, []byte("new-launcher-v1.0.7"))
	manifest, err := selfupdate.Sign(priv, selfupdate.Release{
		Version: "v1.0.7",
		Zip:     "OpenWatch-v1.0.7.zip",
		Size:    int64(len(zipBytes)),
		SHA256:  zipSHA,
	})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		switch q.URL.Path {
		case "/" + selfupdate.ManifestName:
			_, _ = w.Write(manifest)
		case "/OpenWatch-v1.0.7.zip":
			_, _ = w.Write(zipBytes)
		default:
			http.NotFound(w, q)
		}
	}))
	oldURL, oldKey, oldRel := selfupdate.URL, selfupdate.Key, version.Release
	selfupdate.URL = srv.URL
	selfupdate.Key = base64.StdEncoding.EncodeToString(pub)
	version.Release = "v1.0.6"
	t.Cleanup(func() {
		srv.Close()
		selfupdate.URL, selfupdate.Key, version.Release = oldURL, oldKey, oldRel
	})

	installDir := t.TempDir()
	selfPath := filepath.Join(installDir, launcherProgram)
	if err := os.WriteFile(selfPath, []byte("old-launcher-v1.0.6"), 0o700); err != nil {
		t.Fatal(err)
	}
	u := newLauncherUI(t.TempDir(), selfPath)
	restarted := make(chan string, 1)
	u.restart = func(path, ver string) error {
		restarted <- ver
		return nil
	}
	drain := func() {
		u.mu.Lock()
		posted := u.posted
		u.posted = nil
		u.mu.Unlock()
		for _, fn := range posted {
			fn()
		}
	}

	// Simulate an update arriving while a game is running: it must wait until the game closes.
	u.gameRunning = true
	u.session = &signon.Session{}
	u.syncFeed(true, false)
	testutil.WaitFor(t, "live feed sync finds v1.0.7", func() bool { drain(); return !u.feedSyncing })
	if u.update == nil || u.update.Version != "v1.0.7" {
		t.Fatalf("expected pending update v1.0.7 while game running, got %+v", u.update)
	}
	u.updateWhenIdle()
	if u.update == nil || u.busy {
		t.Fatal("update started while game was still running")
	}

	// Game exits (session clears too): next idle check must install and restart automatically.
	u.gameRunning = false
	u.session = nil
	u.updateWhenIdle()
	testutil.WaitFor(t, "automatic post-game update finishes", func() bool { drain(); return !u.busy })
	select {
	case ver := <-restarted:
		if ver != "v1.0.7" {
			t.Fatalf("restarted version = %q, want v1.0.7", ver)
		}
	default:
		t.Fatal("expected automatic restart after idle update")
	}
	got, err := os.ReadFile(selfPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "new-launcher-v1.0.7" {
		t.Fatalf("installed binary = %q, want new-launcher-v1.0.7", got)
	}
}

func TestApplyPendingUpdateNowWorksWhileSignedInIdleAndBlocksInGame(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	zipBytes, zipSHA := makeTestLauncherUpdateZip(t, []byte("new-launcher-v1.0.8"))
	manifest, err := selfupdate.Sign(priv, selfupdate.Release{
		Version: "v1.0.8",
		Zip:     "OpenWatch-v1.0.8.zip",
		Size:    int64(len(zipBytes)),
		SHA256:  zipSHA,
	})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		switch q.URL.Path {
		case "/" + selfupdate.ManifestName:
			_, _ = w.Write(manifest)
		case "/OpenWatch-v1.0.8.zip":
			_, _ = w.Write(zipBytes)
		default:
			http.NotFound(w, q)
		}
	}))
	oldURL, oldKey, oldRel := selfupdate.URL, selfupdate.Key, version.Release
	selfupdate.URL = srv.URL
	selfupdate.Key = base64.StdEncoding.EncodeToString(pub)
	version.Release = "v1.0.6"
	t.Cleanup(func() {
		srv.Close()
		selfupdate.URL, selfupdate.Key, version.Release = oldURL, oldKey, oldRel
	})

	installDir := t.TempDir()
	selfPath := filepath.Join(installDir, launcherProgram)
	if err := os.WriteFile(selfPath, []byte("old-launcher-v1.0.6"), 0o700); err != nil {
		t.Fatal(err)
	}
	u := newLauncherUI(t.TempDir(), selfPath)
	restarted := make(chan string, 1)
	u.restart = func(path, ver string) error {
		restarted <- ver
		return nil
	}
	drain := func() {
		u.mu.Lock()
		posted := u.posted
		u.posted = nil
		u.mu.Unlock()
		for _, fn := range posted {
			fn()
		}
	}

	u.syncFeed(true, false)
	testutil.WaitFor(t, "sync finds v1.0.8", func() bool { drain(); return !u.feedSyncing })
	if u.update == nil {
		t.Fatal("expected pending update v1.0.8")
	}

	// Must refuse while a game is running.
	u.session = &signon.Session{}
	u.gameRunning = true
	u.applyPendingUpdateNow()
	if u.update == nil || u.busy {
		t.Fatal("applyPendingUpdateNow started while gameRunning=true")
	}

	// Signed in but idle (game closed): clicking Update now closes idle session and updates immediately.
	u.gameRunning = false
	u.applyPendingUpdateNow()
	if u.session != nil {
		t.Fatal("expected applyPendingUpdateNow to sign out idle session")
	}
	testutil.WaitFor(t, "manual signed-in update finishes", func() bool { drain(); return !u.busy })
	select {
	case ver := <-restarted:
		if ver != "v1.0.8" {
			t.Fatalf("restarted version = %q, want v1.0.8", ver)
		}
	default:
		t.Fatal("expected restart from applyPendingUpdateNow")
	}
}

func TestSyncFeedSkipUpdateVersionAndFailedSHAGuards(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	var currentManifest []byte
	setManifest := func(rel selfupdate.Release) {
		raw, err := selfupdate.Sign(priv, rel)
		if err != nil {
			t.Fatal(err)
		}
		currentManifest = raw
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		if q.URL.Path == "/"+selfupdate.ManifestName {
			_, _ = w.Write(currentManifest)
			return
		}
		http.NotFound(w, q)
	}))
	oldURL, oldKey, oldRel := selfupdate.URL, selfupdate.Key, version.Release
	selfupdate.URL = srv.URL
	selfupdate.Key = base64.StdEncoding.EncodeToString(pub)
	version.Release = "v1.0.6"
	t.Cleanup(func() {
		srv.Close()
		selfupdate.URL, selfupdate.Key, version.Release = oldURL, oldKey, oldRel
	})

	u := newLauncherUI(t.TempDir(), "")
	drain := func() {
		u.mu.Lock()
		posted := u.posted
		u.posted = nil
		u.mu.Unlock()
		for _, fn := range posted {
			fn()
		}
	}

	// skipUpdateVersion blocks looping on the exact same target version...
	u.skipUpdateVersion = "v1.0.7"
	setManifest(selfupdate.Release{
		Version: "v1.0.7",
		Zip:     "OpenWatch-v1.0.7.zip",
		Size:    100,
		SHA256:  "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
	})
	u.syncFeed(true, false)
	testutil.WaitFor(t, "skip same version", func() bool { drain(); return !u.feedSyncing })
	if u.update != nil {
		t.Fatalf("expected skipUpdateVersion to ignore v1.0.7, got %+v", u.update)
	}

	// ...but immediately accepts a newer release (v1.0.8) while still open.
	sha108 := "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	setManifest(selfupdate.Release{
		Version: "v1.0.8",
		Zip:     "OpenWatch-v1.0.8.zip",
		Size:    100,
		SHA256:  sha108,
	})
	u.syncFeed(true, false)
	testutil.WaitFor(t, "accept newer version v1.0.8", func() bool { drain(); return !u.feedSyncing })
	if u.update == nil || u.update.Version != "v1.0.8" {
		t.Fatalf("expected v1.0.8 while open, got %+v", u.update)
	}

	// failedUpdateSHA suppresses background retry for the exact same failed SHA, while manual Refresh clears it.
	u.update = nil
	u.failedUpdateSHA = sha108
	u.syncFeed(true, false)
	testutil.WaitFor(t, "background poll skips failed SHA", func() bool { drain(); return !u.feedSyncing })
	if u.update != nil {
		t.Fatalf("expected failedUpdateSHA to suppress automatic retry, got %+v", u.update)
	}
	u.syncFeed(true, true)
	testutil.WaitFor(t, "manual refresh clears failed SHA", func() bool { drain(); return !u.feedSyncing })
	if u.update == nil || u.update.Version != "v1.0.8" {
		t.Fatalf("expected manual Refresh to re-offer v1.0.8, got %+v", u.update)
	}

	// Rolling back the feed to server-list-only clears any previously pending update.
	setManifest(selfupdate.Release{
		Servers: []selfupdate.ServerEntry{{Address: "na.example:13726", Label: "NA"}},
	})
	u.syncFeed(true, false)
	testutil.WaitFor(t, "rolled-back feed clears pending update", func() bool { drain(); return !u.feedSyncing })
	if u.update != nil {
		t.Fatalf("expected rolled-back manifest to clear pending update, got %+v", u.update)
	}
}

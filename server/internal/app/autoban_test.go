// SPDX-FileCopyrightText: Copyright (C) 2026 OpenWatch Team
// SPDX-License-Identifier: LicenseRef-OpenWatch-Snapshot-1.0

package app

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"openwatch/internal/accounts"
	"openwatch/internal/audit"
	"openwatch/internal/game/guidname"
	"openwatch/internal/gamehost"
	"openwatch/internal/jamcodec"
	"openwatch/internal/jamgroups"
	"openwatch/internal/lobby"
	"openwatch/internal/signon"
)

func attachSignonForAutoBanTest(t *testing.T, r *adminRig) string {
	t.Helper()
	barredPath := filepath.Join(t.TempDir(), "barred.json")
	s, err := signon.NewServer(signon.Config{
		Records:    r.srv.security.passwords,
		Banned:     r.srv.security.passwords.BannedAnySpelling,
		BarredPath: barredPath,
		Welcome: func(string, string) signon.Welcome {
			return signon.Welcome{Lobby: "127.0.0.1:13724", Game: "127.0.0.1:13730"}
		},
		Channel: func(string, *signon.Channel) {},
	})
	if err != nil {
		t.Fatal(err)
	}
	r.srv.signon = s
	return barredPath
}

func readAuditEntries(t *testing.T, r *adminRig) []audit.Entry {
	t.Helper()
	var entries []audit.Entry
	raw, err := os.ReadFile(r.srv.security.auditPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		if line == "" {
			continue
		}
		var doc struct {
			Seq    uint64            `json:"seq"`
			Actor  string            `json:"actor"`
			Act    string            `json:"act"`
			Fields map[string]string `json:"fields"`
		}
		if err := json.Unmarshal([]byte(line), &doc); err != nil {
			t.Fatalf("parse audit line %q: %v", line, err)
		}
		entries = append(entries, audit.Entry{Seq: doc.Seq, Actor: doc.Actor, Act: doc.Act, Fields: doc.Fields})
	}
	if _, err := audit.Verify(r.srv.security.auditPath); err != nil {
		t.Fatalf("audit chain broken: %v", err)
	}
	return entries
}

func TestAutoBanTierAImmediateBanMatchCancelIPBarDeviceHookAndAudit(t *testing.T) {
	r := newAdminRig(t)
	r.srv.cfg.IntegrityMode = lobby.IntegrityEnforce
	r.srv.cfg.IntegrityAutoBan = AutoBanEnforce
	barredPath := attachSignonForAutoBanTest(t, r)

	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	r.srv.autoBanClock = func() time.Time { return now }

	var deviceBannedAccount, deviceBannedReason string
	r.srv.onDeviceBan = func(account, reason string) error {
		deviceBannedAccount, deviceBannedReason = account, reason
		return nil
	}

	alpha := r.online("Alpha")
	bravo := r.online("Bravo")
	r.matches(gamehost.MatchSnapshot{
		Players: []gamehost.SnapshotPlayer{
			{Account: accounts.ID("Alpha"), Name: "Alpha"},
			{Account: accounts.ID("Bravo"), Name: "Bravo"},
		},
	})
	alpha.Flush()
	bravo.Flush()

	sess := r.Server.SessionOf(accounts.ID("Alpha"))
	if sess == nil {
		t.Fatal("Alpha session missing")
	}

	r.srv.enforceIntegrity(sess, "integrity_check:memoryScan")

	// Account must be permanently banned immediately with anticheat reason.
	sanction, held := r.srv.security.passwords.Sanction("Alpha", now)
	if !held || !sanction.Banned || sanction.Reason != "anticheat: integrity_check:memoryScan" {
		t.Fatalf("sanction = (%+v, %v), want permanent ban for memoryScan", sanction, held)
	}

	// Active match must be cancelled.
	if in, err := r.srv.game.PlayerOf(context.Background(), accounts.ID("Bravo")); err != nil || in != nil {
		t.Fatalf("Bravo still in match after Tier A ban: seat=%+v err=%v", in, err)
	}

	// IP barring helper must have been invoked (persisting Alpha to barred.json).
	barredRaw, err := os.ReadFile(barredPath)
	if err != nil {
		t.Fatalf("barred.json not written: %v", err)
	}
	if !strings.Contains(string(barredRaw), `"Alpha"`) {
		t.Fatalf("barred.json missing Alpha: %s", barredRaw)
	}

	// Optional device-ban hook must have been invoked.
	if deviceBannedAccount != "Alpha" || deviceBannedReason != "integrity_check:memoryScan" {
		t.Fatalf("onDeviceBan = (%q, %q), want (Alpha, integrity_check:memoryScan)", deviceBannedAccount, deviceBannedReason)
	}

	// Kick message must carry TextKickedBanned.
	var kickCode uint64
	for _, m := range alpha.Collect(500 * time.Millisecond) {
		if m.CRC == jamgroups.InConnect && m.ID == 20503 {
			kickCode = jamcodec.UintAt(m.Value, "+0x78")
		}
	}
	if kickCode != guidname.TextKickedBanned {
		t.Fatalf("kick code = 0x%X, want TextKickedBanned (0x%X)", kickCode, guidname.TextKickedBanned)
	}

	// Audit log must hold a verified anticheat.autoban entry under actor "anticheat".
	entries := readAuditEntries(t, r)
	var found bool
	for _, e := range entries {
		if e.Actor == "anticheat" && e.Act == "anticheat.autoban" &&
			e.Fields["name"] == "Alpha" && e.Fields["reason"] == "integrity_check:memoryScan" && e.Fields["tier"] == "A" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("audit log missing anticheat.autoban entry: %+v", entries)
	}
}

func TestAutoBanTierBStrike1CooldownAndStrike2Promotion(t *testing.T) {
	r := newAdminRig(t)
	r.srv.cfg.IntegrityMode = lobby.IntegrityEnforce
	r.srv.cfg.IntegrityAutoBan = AutoBanEnforce
	barredPath := attachSignonForAutoBanTest(t, r)

	now := time.Date(2026, 12, 5, 14, 0, 0, 0, time.UTC)
	r.srv.autoBanClock = func() time.Time { return now }

	deviceBans := 0
	r.srv.onDeviceBan = func(account, reason string) error {
		deviceBans++
		return nil
	}

	alpha := r.online("Alpha")
	alpha.Flush()
	sess1 := r.Server.SessionOf(accounts.ID("Alpha"))
	if sess1 == nil {
		t.Fatal("Alpha session missing")
	}

	// Strike 1: 10-minute suspension cooldown + notice + kick (NOT permanently banned).
	r.srv.enforceIntegrity(sess1, "integrity_check:debugWatchpoint")

	sanction, held := r.srv.security.passwords.Sanction("Alpha", now)
	if !held || sanction.Banned {
		t.Fatalf("after Strike 1: sanction = (%+v, %v), want temporary suspension (not banned)", sanction, held)
	}
	wantUntil := now.Add(10 * time.Minute).UTC().Truncate(time.Second)
	if !sanction.Until.Equal(wantUntil) {
		t.Fatalf("after Strike 1: suspended until %v, want %v", sanction.Until, wantUntil)
	}
	if sanction.Reason != "integrity check: integrity_check:debugWatchpoint" {
		t.Fatalf("after Strike 1: reason = %q", sanction.Reason)
	}
	if deviceBans != 0 {
		t.Fatalf("onDeviceBan called on Strike 1 (%d times)", deviceBans)
	}

	var gotNotice string
	var kickCode uint64
	for _, m := range alpha.Collect(500 * time.Millisecond) {
		if m.CRC == 0x5F8C3ADD && m.ID == lobby.NoticeMessage {
			gotNotice = jamcodec.StringAt(m.Value, "+0x78")
		}
		if m.CRC == jamgroups.InConnect && m.ID == 20503 {
			kickCode = jamcodec.UintAt(m.Value, "+0x78")
		}
	}
	if !strings.Contains(gotNotice, "10-minute cooldown") {
		t.Fatalf("Strike 1 notice = %q, want cooldown warning", gotNotice)
	}
	if kickCode != guidname.TextKickedSuspended {
		t.Fatalf("Strike 1 kick code = 0x%X, want TextKickedSuspended (0x%X)", kickCode, guidname.TextKickedSuspended)
	}

	// Verify anticheat.strike audit entry.
	entries := readAuditEntries(t, r)
	var sawStrike bool
	for _, e := range entries {
		if e.Actor == "anticheat" && e.Act == "anticheat.strike" && e.Fields["name"] == "Alpha" && e.Fields["strikes"] == "1" {
			sawStrike = true
			break
		}
	}
	if !sawStrike {
		t.Fatalf("audit log missing anticheat.strike entry: %+v", entries)
	}

	// Strike 2 within 24h (e.g. 2 hours later, distinct Tier B reason): promotes to permanent ban + IP bar + device ban!
	now = now.Add(2 * time.Hour)
	r.srv.enforceAntiCheat("Alpha", "handle_denylist:badtool.exe", lobby.TierB, nil)

	sanction, held = r.srv.security.passwords.Sanction("Alpha", now)
	if !held || !sanction.Banned || sanction.Reason != "anticheat: handle_denylist:badtool.exe" {
		t.Fatalf("after Strike 2: sanction = (%+v, %v), want permanent ban", sanction, held)
	}
	if deviceBans != 1 {
		t.Fatalf("onDeviceBan calls = %d, want 1", deviceBans)
	}
	barredRaw, err := os.ReadFile(barredPath)
	if err != nil || !strings.Contains(string(barredRaw), `"Alpha"`) {
		t.Fatalf("after Strike 2: barred.json missing Alpha (err=%v, raw=%s)", err, barredRaw)
	}
}

func TestAutoBanTracker24HourWindowExpiry(t *testing.T) {
	var tr autoBanTracker
	t0 := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)

	ban, count := tr.RecordStrike("Alpha", "integrity_check:timingCheck", t0)
	if ban || count != 1 {
		t.Fatalf("strike 1 = (%v, %d), want (false, 1)", ban, count)
	}
	// After 24h + 1s, prior strike expires so the next strike is Strike 1 again (case-insensitive normalization).
	ban, count = tr.RecordStrike("  alpha ", "integrity_check:timingCheck", t0.Add(24*time.Hour+time.Second))
	if ban || count != 1 {
		t.Fatalf("strike after 24h = (%v, %d), want (false, 1)", ban, count)
	}
	// Second strike within 24h triggers ban.
	ban, count = tr.RecordStrike("ALPHA", "window_rule:overlay", t0.Add(25*time.Hour))
	if !ban || count != 2 {
		t.Fatalf("strike 2 within 24h = (%v, %d), want (true, 2)", ban, count)
	}
}

func TestAutoBanTierKickOnlyNeverBansAndSendsUpdateNotice(t *testing.T) {
	for _, reason := range []string{"strict_dll_mismatch", "unverified_own_dll", "module_impersonation"} {
		t.Run(reason, func(t *testing.T) {
			r := newAdminRig(t)
			r.srv.cfg.IntegrityMode = lobby.IntegrityEnforce
			r.srv.cfg.IntegrityAutoBan = AutoBanEnforce

			alpha := r.online("Alpha")
			alpha.Flush()
			sess := r.Server.SessionOf(accounts.ID("Alpha"))
			if sess == nil {
				t.Fatal("Alpha session missing")
			}

			r.srv.enforceIntegrity(sess, reason)

			if _, held := r.srv.security.passwords.Sanction("Alpha", time.Now()); held {
				t.Fatalf("%s must never ban or suspend the account", reason)
			}
			if strikes := r.srv.autoBan.ActiveStrikes(time.Now()); len(strikes) != 0 {
				t.Fatalf("%s must not add strikes: %v", reason, strikes)
			}

			var gotNotice string
			var kickCode uint64
			for _, m := range alpha.Collect(500 * time.Millisecond) {
				if m.CRC == 0x5F8C3ADD && m.ID == lobby.NoticeMessage {
					gotNotice = jamcodec.StringAt(m.Value, "+0x78")
				}
				if m.CRC == jamgroups.InConnect && m.ID == 20503 {
					kickCode = jamcodec.UintAt(m.Value, "+0x78")
				}
			}
			if !strings.Contains(strings.ToLower(gotNotice), "update") {
				t.Fatalf("%s notice = %q, want launcher update message", reason, gotNotice)
			}
			if kickCode != guidname.TextKickedByAdmin {
				t.Fatalf("%s kick code = 0x%X, want TextKickedByAdmin (0x%X)", reason, kickCode, guidname.TextKickedByAdmin)
			}
		})
	}
}

func TestAutoBanAdminAccountImmunity(t *testing.T) {
	r := newAdminRig(t)
	r.srv.cfg.IntegrityMode = lobby.IntegrityEnforce
	r.srv.cfg.IntegrityAutoBan = AutoBanEnforce

	adminClient := r.online("AdminOp")
	if err := r.srv.security.passwords.SetAdmin("AdminOp", true); err != nil {
		t.Fatal(err)
	}
	adminClient.Flush()

	deviceBanCalled := false
	r.srv.onDeviceBan = func(string, string) error {
		deviceBanCalled = true
		return nil
	}

	sess := r.Server.SessionOf(accounts.ID("AdminOp"))
	r.srv.enforceIntegrity(sess, "integrity_check:memoryScan")
	r.srv.enforceAntiCheat("adminop", "integrity_check:debugWatchpoint", lobby.TierB, nil)

	if _, held := r.srv.security.passwords.Sanction("AdminOp", time.Now()); held {
		t.Fatal("admin account was banned or suspended by auto-ban")
	}
	if deviceBanCalled {
		t.Fatal("onDeviceBan was called for an admin account")
	}
	if strikes := r.srv.autoBan.ActiveStrikes(time.Now()); len(strikes) != 0 {
		t.Fatalf("admin account accumulated strikes: %v", strikes)
	}

	var kickCode uint64
	for _, m := range adminClient.Collect(500 * time.Millisecond) {
		if m.CRC == jamgroups.InConnect && m.ID == 20503 {
			kickCode = jamcodec.UintAt(m.Value, "+0x78")
		}
	}
	if kickCode != guidname.TextKickedByAdmin {
		t.Fatalf("admin kick code = 0x%X, want TextKickedByAdmin (0x%X)", kickCode, guidname.TextKickedByAdmin)
	}
}

func TestAccountUnbanClearsStrikesAndCallsDeviceUnban(t *testing.T) {
	r := newAdminRig(t)
	r.srv.cfg.IntegrityMode = lobby.IntegrityEnforce
	r.srv.cfg.IntegrityAutoBan = AutoBanEnforce
	barredPath := attachSignonForAutoBanTest(t, r)
	r.player("Alpha")

	now := time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)
	r.srv.autoBanClock = func() time.Time { return now }

	var unbannedDevice string
	r.srv.onDeviceUnban = func(account string) error {
		unbannedDevice = account
		return nil
	}

	// Strike 1 -> Strike 2 -> permaban.
	r.srv.enforceAntiCheat("Alpha", "integrity_check:threadCheck", lobby.TierB, nil)
	now = now.Add(30 * time.Minute)
	r.srv.enforceAntiCheat("Alpha", "integrity_check:stateCheck", lobby.TierB, nil)
	if !r.srv.security.passwords.Banned("Alpha") {
		t.Fatal("Alpha was not banned after 2nd Tier B strike")
	}

	// Admin unbans Alpha -> lifts password ban, IP bar, device bar, and clears strike tracker.
	r.must(nil, "account.unban", "name", "Alpha")

	if r.srv.security.passwords.Banned("Alpha") {
		t.Fatal("Alpha still banned after account.unban")
	}
	if unbannedDevice != "Alpha" {
		t.Fatalf("onDeviceUnban = %q, want Alpha", unbannedDevice)
	}
	if strikes := r.srv.autoBan.ActiveStrikes(now); len(strikes) != 0 {
		t.Fatalf("strikes not cleared by account.unban: %v", strikes)
	}
	barredRaw, _ := os.ReadFile(barredPath)
	if strings.Contains(string(barredRaw), `"Alpha"`) {
		t.Fatalf("Alpha still present in barred.json after unban: %s", barredRaw)
	}

	// Forgiven player starts fresh: next Tier B hit must be Strike 1 (10m cooldown), NOT immediate permaban.
	now = now.Add(time.Hour)
	r.srv.enforceAntiCheat("Alpha", "integrity_check:runtimeCheck", lobby.TierB, nil)
	sanction, held := r.srv.security.passwords.Sanction("Alpha", now)
	if !held || sanction.Banned {
		t.Fatalf("after unban + 1 strike: sanction = (%+v, %v), want 10m suspension (not permaban)", sanction, held)
	}
}

func TestAutoBanOffPreservesKickOnly(t *testing.T) {
	r := newAdminRig(t)
	r.srv.cfg.IntegrityMode = lobby.IntegrityEnforce
	r.srv.cfg.IntegrityAutoBan = AutoBanOff

	alpha := r.online("Alpha")
	alpha.Flush()
	sess := r.Server.SessionOf(accounts.ID("Alpha"))

	r.srv.enforceIntegrity(sess, "integrity_check:memoryScan")
	r.srv.enforceAntiCheat("Alpha", "integrity_check:debugWatchpoint", lobby.TierB, nil)

	if _, held := r.srv.security.passwords.Sanction("Alpha", time.Now()); held {
		t.Fatal("IntegrityAutoBan=off banned or suspended an account")
	}
	var kickCode uint64
	for _, m := range alpha.Collect(500 * time.Millisecond) {
		if m.CRC == jamgroups.InConnect && m.ID == 20503 {
			kickCode = jamcodec.UintAt(m.Value, "+0x78")
		}
	}
	if kickCode != guidname.TextKickedByAdmin {
		t.Fatalf("kick code = 0x%X, want TextKickedByAdmin (0x%X)", kickCode, guidname.TextKickedByAdmin)
	}
}

func TestHandleMatchAntiCheatTierAAndTierCAndStatusAct(t *testing.T) {
	r := newAdminRig(t)
	r.srv.cfg.IntegrityMode = lobby.IntegrityEnforce
	r.srv.cfg.IntegrityAutoBan = AutoBanEnforce
	r.srv.lobby.KnownModules = []lobby.ModuleStamp{
		{Name: "openwatch.dll", Role: lobby.RoleOwnDLL, SHA256: strings.Repeat("a", 64)},
		{Name: "openwatch.dll", Role: lobby.RoleOwnDLL, SHA256: strings.Repeat("b", 64)},
	}
	r.player("Alpha", "Bravo", "Charlie")

	now := time.Date(2026, 12, 7, 9, 0, 0, 0, time.UTC)
	r.srv.autoBanClock = func() time.Time { return now }

	// Tier C logs review without banning.
	r.srv.HandleMatchAntiCheat("Bravo", "C", "suspicious_tracking", "score=0.92")
	if _, held := r.srv.security.passwords.Sanction("Bravo", now); held {
		t.Fatal("Tier C banned or suspended Bravo")
	}

	// Tier B Strike 1 on Charlie leaves an active strike visible in anticheat.status.
	r.srv.enforceAntiCheat("Charlie", "integrity_check:timingCheck", lobby.TierB, nil)

	// Tier A via HandleMatchAntiCheat permanently bans Alpha.
	r.srv.HandleMatchAntiCheat("Alpha", "A", "spinbot", "pitch=180 yaw_rate=9999")
	if !r.srv.security.passwords.Banned("Alpha") {
		t.Fatal("HandleMatchAntiCheat Tier A did not ban Alpha")
	}

	// Verify anticheat.review and anticheat.autoban audit entries.
	entries := readAuditEntries(t, r)
	var sawReview, sawBan bool
	for _, e := range entries {
		if e.Actor == "anticheat" && e.Act == "anticheat.review" && e.Fields["name"] == "Bravo" && e.Fields["reason"] == "suspicious_tracking" {
			sawReview = true
		}
		if e.Actor == "anticheat" && e.Act == "anticheat.autoban" && e.Fields["name"] == "Alpha" && e.Fields["reason"] == "spinbot" {
			sawBan = true
		}
	}
	if !sawReview || !sawBan {
		t.Fatalf("audit entries missing expected records: sawReview=%v sawBan=%v entries=%+v", sawReview, sawBan, entries)
	}

	// Query anticheat.status admin act.
	var status antiCheatStatusReply
	r.must(&status, "anticheat.status")
	if status.Mode != AutoBanEnforce || status.IntegrityMode != lobby.IntegrityEnforce || status.KnownModuleCount != 2 {
		t.Fatalf("unexpected status header: %+v", status)
	}
	if status.ActiveStrikes["charlie"] != 1 {
		t.Fatalf("ActiveStrikes = %v, want charlie=1", status.ActiveStrikes)
	}
	if len(status.RecentAutoBans) != 1 || status.RecentAutoBans[0].Account != "Alpha" || status.RecentAutoBans[0].Reason != "spinbot" {
		t.Fatalf("RecentAutoBans = %+v, want [Alpha/spinbot]", status.RecentAutoBans)
	}
}

func TestResolveIntegrityAutoBanDefaultsAndManifestValidation(t *testing.T) {
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pubB64 := base64.StdEncoding.EncodeToString(pub)

	cfg, err := resolveIntegrity(Config{Hosting: true})
	if err != nil || cfg.IntegrityMode != lobby.IntegrityEnforce || cfg.IntegrityAutoBan != AutoBanEnforce {
		t.Fatalf("hosting defaults = (%q, %q, %v)", cfg.IntegrityMode, cfg.IntegrityAutoBan, err)
	}
	cfg, err = resolveIntegrity(Config{IntegrityMode: lobby.IntegrityEnforce})
	if err != nil || cfg.IntegrityAutoBan != AutoBanEnforce {
		t.Fatalf("enforce default = (%q, %v)", cfg.IntegrityAutoBan, err)
	}
	cfg, err = resolveIntegrity(Config{Hosting: true, IntegrityAutoBan: AutoBanOff})
	if err != nil || cfg.IntegrityAutoBan != AutoBanOff {
		t.Fatalf("explicit off = (%q, %v)", cfg.IntegrityAutoBan, err)
	}
	// Hosted --integrity=log and --integrity=off must default IntegrityAutoBan to off (H1).
	cfg, err = resolveIntegrity(Config{Hosting: true, IntegrityMode: lobby.IntegrityLog})
	if err != nil || cfg.IntegrityMode != lobby.IntegrityLog || cfg.IntegrityAutoBan != AutoBanOff {
		t.Fatalf("hosted log default = (%q, %q, %v), want (log, off, nil)", cfg.IntegrityMode, cfg.IntegrityAutoBan, err)
	}
	cfg, err = resolveIntegrity(Config{Hosting: true, IntegrityMode: lobby.IntegrityOff})
	if err != nil || cfg.IntegrityMode != lobby.IntegrityOff || cfg.IntegrityAutoBan != AutoBanOff {
		t.Fatalf("hosted off default = (%q, %q, %v), want (off, off, nil)", cfg.IntegrityMode, cfg.IntegrityAutoBan, err)
	}
	cfg, err = resolveIntegrity(Config{})
	if err != nil || cfg.IntegrityMode != lobby.IntegrityOff || cfg.IntegrityAutoBan != AutoBanOff {
		t.Fatalf("local default = (%q, %q, %v)", cfg.IntegrityMode, cfg.IntegrityAutoBan, err)
	}
	if _, err := resolveIntegrity(Config{IntegrityAutoBan: "invalid"}); err == nil {
		t.Fatal("resolveIntegrity accepted invalid IntegrityAutoBan")
	}
	if _, err := resolveIntegrity(Config{IntegrityDLLManifest: "https://example.invalid/manifest.json"}); err == nil {
		t.Fatal("resolveIntegrity accepted unsigned remote manifest URL")
	}
	if _, err := resolveIntegrity(Config{IntegrityDLLManifest: "https://example.invalid/manifest.json#" + pubB64}); err != nil {
		t.Fatalf("resolveIntegrity rejected valid signed remote manifest URL: %v", err)
	}
}

func TestLoadIntegrityDLLManifestFileAndSignedHTTP(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	manifest := lobby.ModuleManifest{
		Version: lobby.ModuleManifestVersion,
		Modules: []lobby.ModuleStamp{
			{Name: "openwatch.dll", Role: lobby.RoleOwnDLL, Commit: "rel1", SHA256: strings.Repeat("1", 64)},
			{Name: "openwatch.dll", Role: lobby.RoleOwnDLL, Commit: "rel2", SHA256: strings.Repeat("2", 64)},
		},
	}

	dir := t.TempDir()
	plainPath := filepath.Join(dir, "manifest.json")
	plainRaw, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(plainPath, plainRaw, 0o600); err != nil {
		t.Fatal(err)
	}

	signedRaw, err := lobby.SignModuleManifest(priv, manifest)
	if err != nil {
		t.Fatal(err)
	}
	signedPath := filepath.Join(dir, "signed.json")
	if err := os.WriteFile(signedPath, signedRaw, 0o600); err != nil {
		t.Fatal(err)
	}

	// Plain local file
	got, err := loadIntegrityDLLManifest(context.Background(), plainPath, nil)
	if err != nil || len(got) != 2 {
		t.Fatalf("plain manifest = (len %d, %v), want 2", len(got), err)
	}

	// Signed local file with hex pubkey
	got, err = loadIntegrityDLLManifest(context.Background(), signedPath+"#"+hex.EncodeToString(pub), nil)
	if err != nil || len(got) != 2 {
		t.Fatalf("signed local manifest = (len %d, %v), want 2", len(got), err)
	}

	// Signed remote HTTP URL with base64 pubkey
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(signedRaw)
	}))
	defer ts.Close()

	got, err = loadIntegrityDLLManifest(context.Background(), ts.URL+"/dll-manifest.json#"+base64.StdEncoding.EncodeToString(pub), nil)
	if err != nil || len(got) != 2 {
		t.Fatalf("signed HTTP manifest = (len %d, %v), want 2", len(got), err)
	}

	// Unsigned remote HTTP URL must be rejected.
	if _, err := loadIntegrityDLLManifest(context.Background(), ts.URL+"/dll-manifest.json", nil); err == nil {
		t.Fatal("unsigned HTTP manifest was accepted")
	}
}

func TestParseBanFeedSpecAndExportBanFeed(t *testing.T) {
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	hexPub := hex.EncodeToString(pub)
	b64Pub := base64.StdEncoding.EncodeToString(pub)

	spec, err := parseBanFeedSpec("https://bans.example/bans.json#" + hexPub + ":block")
	if err != nil || spec.Mode != signon.FeedModeBlock || spec.URL != "https://bans.example/bans.json" {
		t.Fatalf("parseBanFeedSpec block: got (%+v, %v)", spec, err)
	}
	specDefault, err := parseBanFeedSpec("http://127.0.0.1:8080/bans.json#" + b64Pub)
	if err != nil || specDefault.Mode != signon.FeedModeFlag {
		t.Fatalf("parseBanFeedSpec default flag: got (%+v, %v)", specDefault, err)
	}
	if _, err := parseBanFeedSpec("https://bans.example/bans.json"); err == nil {
		t.Fatal("missing pubkey fragment accepted")
	}
	if _, err := parseBanFeedSpec("https://bans.example/bans.json#" + hexPub + ":invalid"); err == nil {
		t.Fatal("invalid feed mode accepted")
	}

	// Verify DeviceStore.ExportBanFeed preserves publishable BanFPs and omits account names.
	ds, err := signon.OpenDeviceStore(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	tok0 := strings.Repeat("11", 32)
	tok1 := strings.Repeat("22", 32)
	ds.RecordSeen("Cheater", map[int]string{0: tok0, 1: tok1})
	n, fps, err := ds.BarDevice("Cheater", "spinbot", "A")
	if err != nil || n != 2 || len(fps) != 2 {
		t.Fatalf("BarDevice = (%d, %v, %v)", n, fps, err)
	}
	feed := ds.ExportBanFeed("logo-server", 7)
	if feed.Publisher != "logo-server" || feed.Seq != 7 || feed.RealmID != ds.RealmIDHex() || len(feed.Entries) != 1 {
		t.Fatalf("unexpected exported feed: %+v", feed)
	}
	raw, err := json.Marshal(feed)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "Cheater") || strings.Contains(string(raw), tok0) {
		t.Fatalf("exported feed leaked account name or raw token: %s", raw)
	}
}

func TestHostedLogAndOffModesNeverAutoBanOrKickOnMatchTierA(t *testing.T) {
	for _, mode := range []string{lobby.IntegrityLog, lobby.IntegrityOff} {
		t.Run("integrity_"+mode, func(t *testing.T) {
			r := newAdminRig(t)
			r.srv.cfg.Hosting = true
			r.srv.cfg.IntegrityMode = mode
			// Intentionally leave IntegrityAutoBan empty (and test autoBanMode()).
			r.srv.cfg.IntegrityAutoBan = ""
			if got := r.srv.autoBanMode(); got != AutoBanOff {
				t.Fatalf("hosted %s autoBanMode() = %q, want %q", mode, got, AutoBanOff)
			}

			alpha := r.online("Alpha")
			alpha.Flush()
			sess := r.Server.SessionOf(accounts.ID("Alpha"))
			if sess == nil {
				t.Fatal("Alpha session missing")
			}

			// Fire match Tier A, match Tier B, and direct enforceIntegrity Tier A.
			r.srv.HandleMatchAntiCheat("Alpha", "A", "spinbot", "pitch=180")
			r.srv.HandleMatchAntiCheat("Alpha", "B", "suspicious_burst", "score=0.95")
			r.srv.enforceIntegrity(sess, "integrity_check:memoryScan")

			if sanction, held := r.srv.security.passwords.Sanction("Alpha", time.Now()); held {
				t.Fatalf("hosted %s mode sanctioned Alpha: %+v", mode, sanction)
			}
			if strikes := r.srv.autoBan.ActiveStrikes(time.Now()); len(strikes) != 0 {
				t.Fatalf("hosted %s mode recorded strikes: %v", mode, strikes)
			}
			// Verify Alpha was NOT kicked.
			for _, m := range alpha.Collect(150 * time.Millisecond) {
				if m.CRC == jamgroups.InConnect && m.ID == 20503 {
					t.Fatalf("hosted %s mode kicked Alpha with code 0x%X", mode, jamcodec.UintAt(m.Value, "+0x78"))
				}
			}
			if r.Server.SessionOf(accounts.ID("Alpha")) == nil {
				t.Fatalf("hosted %s mode disconnected Alpha session", mode)
			}

			if mode == lobby.IntegrityLog {
				entries := readAuditEntries(t, r)
				var sawReview, sawLog bool
				for _, e := range entries {
					if e.Act == "anticheat.autoban" || e.Act == "anticheat.strike" || e.Act == "integrity.kick" {
						t.Fatalf("log mode recorded enforcement audit act %q", e.Act)
					}
					if e.Act == "anticheat.review" && e.Fields["name"] == "Alpha" && e.Fields["reason"] == "spinbot" {
						sawReview = true
					}
					if e.Act == "integrity.log" && e.Fields["name"] == "Alpha" && e.Fields["reason"] == "integrity_check:memoryScan" {
						sawLog = true
					}
				}
				if !sawReview || !sawLog {
					t.Fatalf("log mode missing audit entries: sawReview=%v sawLog=%v entries=%+v", sawReview, sawLog, entries)
				}
			}
		})
	}
}

func TestAutoBanTierBStrikeDedupWindow(t *testing.T) {
	var tr autoBanTracker
	t0 := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)

	// Strike 1 at t0.
	ban, count := tr.RecordStrike("Alpha", "integrity_check:timingCheck", t0)
	if ban || count != 1 {
		t.Fatalf("strike 1 = (%v, %d), want (false, 1)", ban, count)
	}
	// Duplicate strike 10 seconds later must be ignored (still 1 strike, no ban).
	ban, count = tr.RecordStrike("Alpha", "integrity_check:stateCheck", t0.Add(10*time.Second))
	if ban || count != 1 {
		t.Fatalf("duplicate strike at +10s = (%v, %d), want (false, 1)", ban, count)
	}
	// Another duplicate at +60s boundary is still within dedup window.
	ban, count = tr.RecordStrike("alpha", "integrity_check:runtimeCheck", t0.Add(60*time.Second))
	if ban || count != 1 {
		t.Fatalf("duplicate strike at +60s = (%v, %d), want (false, 1)", ban, count)
	}
	// Distinct strike >= 2 minutes later counts as Strike 2 and promotes to ban.
	ban, count = tr.RecordStrike("Alpha", "integrity_check:threadCheck", t0.Add(2*time.Minute))
	if !ban || count != 2 {
		t.Fatalf("distinct strike at +2m = (%v, %d), want (true, 2)", ban, count)
	}
}

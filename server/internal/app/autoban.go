// SPDX-FileCopyrightText: Copyright (C) 2026 OpenWatch Team
// SPDX-License-Identifier: LicenseRef-OpenWatch-Snapshot-1.0

package app

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"openwatch/internal/accounts"
	"openwatch/internal/admin"
	"openwatch/internal/audit"
	"openwatch/internal/game/guidname"
	"openwatch/internal/lobby"
	"openwatch/internal/logx"
	"openwatch/internal/passwords"
	"openwatch/internal/signon"
	"openwatch/internal/tasks"
)

// Automated anti-cheat sanction modes for Config.IntegrityAutoBan.
const (
	AutoBanEnforce = "enforce"
	AutoBanOff     = "off"

	autoBanStrikeWindow        = 24 * time.Hour
	autoBanStrikeDedupWindow   = 60 * time.Second
	autoBanStrikeThreshold     = 2
	autoBanStrikePruneInterval = 15 * time.Minute
	autoBanStrikePruneCap      = 1024
	autoBanCooldown            = 10 * time.Minute
	maxRecentAutoBans          = 50
	maxDLLManifestBytes        = 1 << 20
	dllManifestHTTPTimeout     = 10 * time.Second
)

type strikeEntry struct {
	Reason string
	At     time.Time
}

type autoBanRecord struct {
	Account string `json:"account"`
	Reason  string `json:"reason"`
	Tier    string `json:"tier"`
	At      string `json:"at"`
}

// autoBanTracker keeps a thread-safe, in-memory 24-hour Tier B strike window per normalized account name
// and a bounded history of recent automated permanent bans for operator inspection.
type autoBanTracker struct {
	mu        sync.Mutex
	strikes   map[string][]strikeEntry
	lastPrune time.Time
	recent    []autoBanRecord
}

func normalizeAccountKey(account string) string {
	return strings.ToLower(strings.TrimSpace(account))
}

// RecordStrike records a Tier B strike for account at now, pruning strikes older than 24 hours.
// Duplicate strikes for the same account within 60 seconds of the previous strike are ignored
// so a single noisy incident or concurrent reconnect race cannot immediately permaban.
// It returns shouldBan=true once the account reaches 2 strikes within the 24-hour window.
func (t *autoBanTracker) RecordStrike(account, reason string, now time.Time) (shouldBan bool, strikeCount int) {
	k := normalizeAccountKey(account)
	if k == "" {
		return false, 0
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.strikes == nil {
		t.strikes = make(map[string][]strikeEntry)
	}
	if t.lastPrune.IsZero() || now.Sub(t.lastPrune) >= autoBanStrikePruneInterval || now.Before(t.lastPrune) || len(t.strikes) > autoBanStrikePruneCap {
		t.pruneAllLocked(now)
	}
	kept := pruneStrikes(t.strikes[k], now)
	if len(kept) > 0 {
		if delta := now.Sub(kept[len(kept)-1].At); delta >= 0 && delta <= autoBanStrikeDedupWindow {
			t.strikes[k] = kept
			return false, len(kept)
		}
	}
	kept = append(kept, strikeEntry{Reason: reason, At: now})
	t.strikes[k] = kept
	return len(kept) >= autoBanStrikeThreshold, len(kept)
}

func (t *autoBanTracker) pruneAllLocked(now time.Time) {
	for key, entries := range t.strikes {
		kept := pruneStrikes(entries, now)
		if len(kept) == 0 {
			delete(t.strikes, key)
		} else {
			t.strikes[key] = kept
		}
	}
	t.lastPrune = now
}

// Clear removes all recorded strikes for account (called on account.unban and account.delete).
func (t *autoBanTracker) Clear(account string) {
	k := normalizeAccountKey(account)
	if k == "" {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.strikes, k)
}

// ActiveStrikes prunes expired strikes across all accounts and returns active strike counts per normalized account.
func (t *autoBanTracker) ActiveStrikes(now time.Time) map[string]int {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.pruneAllLocked(now)
	out := make(map[string]int, len(t.strikes))
	for k, entries := range t.strikes {
		out[k] = len(entries)
	}
	return out
}

// RecordBan appends a permanent automated ban entry to the bounded in-memory history (newest first).
func (t *autoBanTracker) RecordBan(account, reason string, tier lobby.IntegrityTier, now time.Time) {
	t.mu.Lock()
	defer t.mu.Unlock()
	rec := autoBanRecord{
		Account: account,
		Reason:  reason,
		Tier:    tier.String(),
		At:      now.UTC().Format(time.RFC3339),
	}
	t.recent = append([]autoBanRecord{rec}, t.recent...)
	if len(t.recent) > maxRecentAutoBans {
		t.recent = t.recent[:maxRecentAutoBans]
	}
}

// RecentBans returns a snapshot of recent automated permanent bans (newest first).
func (t *autoBanTracker) RecentBans() []autoBanRecord {
	t.mu.Lock()
	defer t.mu.Unlock()
	if len(t.recent) == 0 {
		return []autoBanRecord{}
	}
	return slices.Clone(t.recent)
}

func pruneStrikes(entries []strikeEntry, now time.Time) []strikeEntry {
	if len(entries) == 0 {
		return nil
	}
	kept := entries[:0]
	for _, e := range entries {
		if now.Sub(e.At) <= autoBanStrikeWindow {
			kept = append(kept, e)
		}
	}
	return kept
}

func (srv *Server) autoBanNow() time.Time {
	if srv.autoBanClock != nil {
		return srv.autoBanClock()
	}
	return time.Now()
}

func (srv *Server) integrityMode() string {
	m := strings.ToLower(strings.TrimSpace(srv.cfg.IntegrityMode))
	if m == "" {
		return lobby.IntegrityOff
	}
	return m
}

func (srv *Server) autoBanMode() string {
	if srv.integrityMode() != lobby.IntegrityEnforce {
		return AutoBanOff
	}
	switch strings.ToLower(strings.TrimSpace(srv.cfg.IntegrityAutoBan)) {
	case AutoBanEnforce:
		return AutoBanEnforce
	case AutoBanOff:
		return AutoBanOff
	}
	return AutoBanEnforce
}

type discardLogger struct{}

func (discardLogger) Infof(string, ...any) {}
func (discardLogger) Warnf(string, ...any) {}

func (srv *Server) logf() logx.Logger {
	if srv.log != nil {
		return srv.log
	}
	return discardLogger{}
}

func (srv *Server) recordAudit(actor, act string, args map[string]string) {
	if srv.security == nil || srv.security.audit == nil {
		return
	}
	if err := srv.security.record(actor, act, args); err != nil {
		if errors.Is(err, audit.ErrRefused) && args["detail"] != "" {
			clean := maps.Clone(args)
			delete(clean, "detail")
			if err2 := srv.security.record(actor, act, clean); err2 == nil {
				return
			}
		}
		srv.logf().Warnf("[anticheat] Audit record failed for %s (%s): %v", act, args["name"], err)
	}
}

func (srv *Server) canonicalAccountName(account string) string {
	account = strings.TrimSpace(account)
	if account == "" || srv.security == nil || srv.security.passwords == nil {
		return account
	}
	pw := srv.security.passwords
	if pw.Known(account) {
		return account
	}
	if spellings := pw.Spellings(account); len(spellings) > 0 {
		return spellings[0]
	}
	return account
}

func (srv *Server) isAdminAccount(account string) bool {
	if srv.security == nil || srv.security.passwords == nil {
		return false
	}
	return srv.security.passwords.AdminAnySpelling(account)
}

func clampSanctionReason(reason string) string {
	if len(reason) <= passwords.MaxReasonLen {
		return reason
	}
	return reason[:passwords.MaxReasonLen]
}

func (srv *Server) banAccountPassword(account, reason string) error {
	if srv.security == nil || srv.security.passwords == nil {
		return nil
	}
	pw := srv.security.passwords
	reason = clampSanctionReason(reason)
	if pw.Known(account) {
		return pw.SetBanned(account, true, reason)
	}
	spellings := pw.Spellings(account)
	if len(spellings) == 0 {
		return passwords.ErrUnknown
	}
	var errs []error
	for _, sp := range spellings {
		if err := pw.SetBanned(sp, true, reason); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func (srv *Server) suspendAccountPassword(account string, until time.Time, reason string) error {
	if srv.security == nil || srv.security.passwords == nil {
		return nil
	}
	pw := srv.security.passwords
	reason = clampSanctionReason(reason)
	if pw.Known(account) {
		return pw.SetSuspended(account, until, reason)
	}
	spellings := pw.Spellings(account)
	if len(spellings) == 0 {
		return passwords.ErrUnknown
	}
	var errs []error
	for _, sp := range spellings {
		if err := pw.SetSuspended(sp, until, reason); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func (srv *Server) sendNotice(account, text string) {
	if srv.lobby == nil || srv.lobby.Social == nil || text == "" {
		return
	}
	srv.lobby.LockState()
	defer srv.lobby.UnlockState()
	srv.lobby.Notice(accounts.ID(account), text)
}

func (srv *Server) kickAntiCheat(account string, reason uint64, sess *lobby.Session) {
	kickedLobby := false
	if srv.store != nil && srv.emulator != nil && srv.lobby != nil && srv.lobby.Social != nil {
		text := srv.kick(account, reason)
		kickedLobby = strings.Contains(text, "the lobby session ended")
	} else {
		if srv.store != nil {
			srv.store.Revoke(account)
		}
		if srv.signon != nil {
			names := []string{account}
			if srv.security != nil && srv.security.passwords != nil {
				for _, sp := range srv.security.passwords.Spellings(account) {
					if !slices.Contains(names, sp) {
						names = append(names, sp)
					}
				}
			}
			for _, name := range names {
				srv.signon.End(name)
			}
		}
		if srv.lobby != nil && srv.lobby.Social != nil {
			srv.lobby.LockState()
			kickedLobby = srv.lobby.KickAccount(accounts.ID(account), reason)
			srv.lobby.UnlockState()
		}
	}
	if !kickedLobby && sess != nil {
		sess.Kick(reason)
	}
}

func (srv *Server) unbarDevice(account string) error {
	if srv.onDeviceUnban == nil {
		return nil
	}
	return srv.onDeviceUnban(account)
}

// enforceAntiCheat applies the 3-tier automated anti-cheat policy to a confirmed detection.
func (srv *Server) enforceAntiCheat(account, reason string, tier lobby.IntegrityTier, sess *lobby.Session) {
	mode := srv.integrityMode()
	if mode == lobby.IntegrityOff {
		return
	}
	account = strings.TrimSpace(account)
	if account == "" && sess != nil {
		if acc := sess.Account(); acc != nil {
			account = acc.Name
		}
	}
	reason = strings.TrimSpace(reason)
	if mode == lobby.IntegrityLog {
		if account != "" {
			account = srv.canonicalAccountName(account)
		}
		srv.logf().Warnf("[integrity] Log-only detection on %s (tier %s): %s", account, tier, reason)
		if account != "" {
			srv.recordAudit("integrity", "integrity.log", map[string]string{
				"name":   account,
				"reason": reason,
				"tier":   tier.String(),
			})
		}
		return
	}
	if mode != lobby.IntegrityEnforce {
		return
	}
	if account == "" {
		if sess != nil {
			sess.Kick(guidname.TextKickedByAdmin)
		}
		return
	}
	account = srv.canonicalAccountName(account)

	// Kick-only detections (such as strict DLL version mismatch or unrecognized/outdated launcher DLL) never auto-ban or apply strikes.
	if tier == lobby.TierKickOnly {
		if reason == "strict_dll_mismatch" || reason == "unverified_own_dll" || reason == "module_impersonation" {
			srv.sendNotice(account, "Your OpenWatch launcher is out of date or unrecognized. Please update your launcher and reconnect.")
		}
		srv.logf().Warnf("[integrity] Enforcing kick-only on %s: %s", account, reason)
		srv.recordAudit("integrity", "integrity.kick", map[string]string{"name": account, "reason": reason, "tier": tier.String()})
		srv.kickAntiCheat(account, guidname.TextKickedByAdmin, sess)
		return
	}

	// Preserve kick-only behavior when automated bans are disabled or the detection tier is unclassified.
	if srv.autoBanMode() != AutoBanEnforce || tier == lobby.TierNone {
		srv.logf().Warnf("[integrity] Enforcing kick on %s: %s", account, reason)
		srv.recordAudit("integrity", "integrity.kick", map[string]string{"name": account, "reason": reason})
		srv.kickAntiCheat(account, guidname.TextKickedByAdmin, sess)
		return
	}

	// Safety guard: never automatically ban or suspend an operator/admin account.
	if srv.isAdminAccount(account) {
		srv.logf().Warnf("[anticheat] Admin account %s triggered %s (tier %s): skipping auto-ban, kicking only", account, reason, tier)
		srv.recordAudit("anticheat", "anticheat.admin_skip", map[string]string{"name": account, "reason": reason, "tier": tier.String()})
		srv.kickAntiCheat(account, guidname.TextKickedByAdmin, sess)
		return
	}

	now := srv.autoBanNow()
	switch tier {
	case lobby.TierA:
		srv.executeAutoBan(account, reason, tier, 0, sess, now)
	case lobby.TierB:
		shouldBan, strikes := srv.autoBan.RecordStrike(account, reason, now)
		if shouldBan {
			srv.executeAutoBan(account, reason, tier, strikes, sess, now)
			return
		}
		until := now.Add(autoBanCooldown)
		if err := srv.suspendAccountPassword(account, until, "integrity check: "+reason); err != nil {
			if errors.Is(err, passwords.ErrBanned) {
				srv.logf().Warnf("[anticheat] Account %s is already banned on Tier B strike (%s)", account, reason)
				srv.kickAntiCheat(account, guidname.TextKickedBanned, sess)
				return
			}
			srv.logf().Warnf("[anticheat] Could not apply 10m cooldown to %s: %v", account, err)
		}
		srv.sendNotice(account, fmt.Sprintf("Integrity check failed (%s). You received a 10-minute cooldown; a second violation within 24 hours will result in a permanent ban.", reason))
		srv.logf().Warnf("[anticheat] Tier B strike %d on %s (%s): 10m cooldown suspension", strikes, account, reason)
		srv.recordAudit("anticheat", "anticheat.strike", map[string]string{
			"name":     account,
			"reason":   reason,
			"tier":     tier.String(),
			"strikes":  strconv.Itoa(strikes),
			"cooldown": autoBanCooldown.String(),
		})
		srv.kickAntiCheat(account, guidname.TextKickedSuspended, sess)
	}
}

func (srv *Server) executeAutoBan(account, reason string, tier lobby.IntegrityTier, strikes int, sess *lobby.Session, now time.Time) {
	srv.logf().Warnf("[anticheat] Auto-banning %s (tier %s): %s", account, tier, reason)
	if err := srv.banAccountPassword(account, "anticheat: "+reason); err != nil {
		srv.logf().Warnf("[anticheat] Could not persist ban for %s: %v", account, err)
	}
	// Bar IP addresses and hardware device IDs before kick revokes active sign-in sessions.
	if _, err := srv.barAddresses(account); err != nil {
		srv.logf().Warnf("[anticheat] Could not bar addresses for %s: %v", account, err)
	}
	if srv.onDeviceBan != nil {
		if err := srv.onDeviceBan(account, reason); err != nil {
			srv.logf().Warnf("[anticheat] Could not bar device for %s: %v", account, err)
		}
	}
	if srv.lobby != nil && srv.game != nil {
		srv.cancelMatch(account)
	}
	srv.autoBan.RecordBan(account, reason, tier, now)
	fields := map[string]string{
		"name":   account,
		"reason": reason,
		"tier":   tier.String(),
	}
	if strikes > 0 {
		fields["strikes"] = strconv.Itoa(strikes)
	}
	srv.recordAudit("anticheat", "anticheat.autoban", fields)
	srv.kickAntiCheat(account, guidname.TextKickedBanned, sess)
}

// resolveAccountName maps a live match's 32-bit account ID back to its account name.
func (srv *Server) resolveAccountName(accountID uint32) string {
	id := uint64(accountID)
	if id == 0 {
		return ""
	}
	if srv.lobby != nil {
		if srv.lobby.Social != nil {
			if sess := srv.lobby.SessionOf(id); sess != nil {
				if acc := sess.Account(); acc != nil && acc.Name != "" {
					return acc.Name
				}
			}
		}
		if srv.lobby.Accounts != nil {
			srv.lobby.LockState()
			acc, err := srv.lobby.Accounts.ByID(id)
			srv.lobby.UnlockState()
			if err == nil && acc != nil && acc.Name != "" {
				return acc.Name
			}
		}
	}
	if srv.security != nil && srv.security.passwords != nil {
		for _, name := range srv.security.passwords.Names() {
			if accounts.ID(name) == id {
				return name
			}
		}
	}
	return ""
}

// onMatchAntiCheat adapts match.Deps.OnAntiCheat (running on a match tick goroutine) onto a
// contained background goroutine so synchronous enforcement/CancelMatch never blocks the match loop.
func (srv *Server) onMatchAntiCheat(accountID uint32, tier, reason, detail string) {
	go tasks.Contain(srv.logf(), "match anti-cheat", func() {
		account := srv.resolveAccountName(accountID)
		if account == "" {
			srv.logf().Warnf("[anticheat] Match Tier %s detection (%s) for unresolved account id %d: %s", tier, reason, accountID, detail)
			return
		}
		srv.HandleMatchAntiCheat(account, tier, reason, detail)
	})
}

// HandleMatchAntiCheat processes server-side gameplay anti-cheat findings from a match.
// Tier "A" triggers immediate automated enforcement (ban + match cancel + IP/device bar),
// Tier "B" enters the 2-strike 24-hour escalation path, and Tier "C" records a manual-review
// audit entry without permabanning.
// Note: HandleMatchAntiCheat runs synchronously (including CancelMatch); callers running on a
// match tick goroutine should invoke it asynchronously to avoid re-entering the match runner.
func (srv *Server) HandleMatchAntiCheat(accountName, tier, reason, detail string) {
	account := strings.TrimSpace(accountName)
	reason = strings.TrimSpace(reason)
	detail = strings.TrimSpace(detail)
	if account == "" || reason == "" {
		return
	}
	mode := srv.integrityMode()
	if mode == lobby.IntegrityOff {
		if detail != "" {
			srv.logf().Infof("[anticheat] Ignoring match Tier %s detection on %s (%s) while integrity=off: %s", tier, account, reason, detail)
		}
		return
	}
	t := strings.ToUpper(strings.TrimSpace(tier))
	switch t {
	case "A", "B", "C":
	default:
		srv.logf().Warnf("[anticheat] Match detection on %s with unknown tier %q (%s): %s", account, tier, reason, detail)
		return
	}
	if mode == lobby.IntegrityLog {
		canonical := srv.canonicalAccountName(account)
		srv.logf().Warnf("[anticheat] Match Tier %s log-only detection on %s (%s): %s", t, canonical, reason, detail)
		fields := map[string]string{
			"name":   canonical,
			"tier":   t,
			"reason": reason,
		}
		if detail != "" {
			fields["detail"] = detail
		}
		srv.recordAudit("anticheat", "anticheat.review", fields)
		return
	}
	if mode != lobby.IntegrityEnforce {
		return
	}
	switch t {
	case "A":
		if detail != "" {
			srv.logf().Warnf("[anticheat] Match Tier A detection on %s (%s): %s", account, reason, detail)
		}
		srv.enforceAntiCheat(account, reason, lobby.TierA, nil)
	case "B":
		if detail != "" {
			srv.logf().Warnf("[anticheat] Match Tier B detection on %s (%s): %s", account, reason, detail)
		}
		srv.enforceAntiCheat(account, reason, lobby.TierB, nil)
	case "C":
		canonical := srv.canonicalAccountName(account)
		srv.logf().Warnf("[anticheat] Match Tier C review flag on %s (%s): %s", canonical, reason, detail)
		fields := map[string]string{
			"name":   canonical,
			"tier":   "C",
			"reason": reason,
		}
		if detail != "" {
			fields["detail"] = detail
		}
		srv.recordAudit("anticheat", "anticheat.review", fields)
		if srv.lobby != nil && srv.lobby.Social != nil && srv.security != nil && srv.security.passwords != nil {
			notice := fmt.Sprintf("Anti-cheat review: %s (%s)", canonical, reason)
			srv.lobby.LockState()
			for _, s := range srv.lobby.Sessions() {
				if acc := s.Account(); acc != nil && srv.security.passwords.AdminAnySpelling(acc.Name) {
					srv.lobby.Notice(acc.ID, notice)
				}
			}
			srv.lobby.UnlockState()
		}
	}
}

type antiCheatStatusReply struct {
	Mode              string          `json:"mode"`
	IntegrityMode     string          `json:"integrity_mode"`
	KnownModuleCount  int             `json:"known_module_count"`
	RealmID           string          `json:"realm_id,omitempty"`
	BarredDeviceCount int             `json:"barred_device_count"`
	BanFeedCount      int             `json:"ban_feed_count"`
	ActiveStrikes     map[string]int  `json:"active_strikes"`
	RecentAutoBans    []autoBanRecord `json:"recent_auto_bans"`
}

type banFeedExportReply struct {
	Feed       signon.BanFeed `json:"feed"`
	RemovedIDs []string       `json:"removed_ids,omitempty"`
}

func (srv *Server) registerAntiCheatActs(a *admin.Server) {
	a.HandleAudited("anticheat.status", func(map[string]string) (any, error) {
		imode := srv.cfg.IntegrityMode
		if imode == "" {
			imode = lobby.IntegrityOff
		}
		knownCount := 0
		if srv.lobby != nil {
			knownCount = len(srv.lobby.KnownModules)
		}
		var realmID string
		var barredDevices, banFeeds int
		if srv.signon != nil {
			realmID = srv.signon.RealmID()
			if ds := srv.signon.DeviceStore(); ds != nil {
				barredDevices = len(ds.Entries())
			}
			if bf := srv.signon.BanFeeds(); bf != nil {
				banFeeds = bf.FeedCount()
			}
		}
		return antiCheatStatusReply{
			Mode:              srv.autoBanMode(),
			IntegrityMode:     imode,
			KnownModuleCount:  knownCount,
			RealmID:           realmID,
			BarredDeviceCount: barredDevices,
			BanFeedCount:      banFeeds,
			ActiveStrikes:     srv.autoBan.ActiveStrikes(srv.autoBanNow()),
			RecentAutoBans:    srv.autoBan.RecentBans(),
		}, nil
	})
	a.HandleAudited("banfeed.export", func(args map[string]string) (any, error) {
		if srv.signon == nil || srv.signon.DeviceStore() == nil {
			return nil, errors.New("device barring store is not enabled on this server")
		}
		publisher := strings.TrimSpace(args["publisher"])
		if publisher == "" {
			publisher = "openwatch"
		}
		var seq uint64 = 1
		if rawSeq := strings.TrimSpace(args["seq"]); rawSeq != "" {
			v, err := strconv.ParseUint(rawSeq, 10, 64)
			if err != nil {
				return nil, fmt.Errorf("seq is %q, not an unsigned integer", rawSeq)
			}
			seq = v
		}
		ds := srv.signon.DeviceStore()
		return banFeedExportReply{
			Feed:       ds.ExportBanFeed(publisher, seq),
			RemovedIDs: ds.RemovedIDs(),
		}, nil
	}, "publisher", "seq")
}

// parseBanFeedSpec parses "<url>#<ed25519-pubkey>[:block|flag]" into a signon.FeedSpec.
func parseBanFeedSpec(spec string) (signon.FeedSpec, error) {
	spec = strings.TrimSpace(spec)
	if spec == "" {
		return signon.FeedSpec{}, errors.New("empty ban feed spec")
	}
	rawURL, frag, ok := strings.Cut(spec, "#")
	if !ok {
		return signon.FeedSpec{}, errors.New("missing #<ed25519-pubkey>[:block|flag]")
	}
	rawURL = strings.TrimSpace(rawURL)
	u, err := url.Parse(rawURL)
	if err != nil || u.Host == "" || u.User != nil {
		return signon.FeedSpec{}, errors.New("invalid ban feed URL")
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return signon.FeedSpec{}, fmt.Errorf("unsupported URL scheme %q (use http or https)", u.Scheme)
	}
	keyPart := strings.TrimSpace(frag)
	mode := signon.FeedModeFlag
	if idx := strings.LastIndexByte(keyPart, ':'); idx >= 0 {
		mode = strings.ToLower(strings.TrimSpace(keyPart[idx+1:]))
		keyPart = strings.TrimSpace(keyPart[:idx])
	}
	if mode != signon.FeedModeBlock && mode != signon.FeedModeFlag {
		return signon.FeedSpec{}, fmt.Errorf("unsupported ban feed mode %q (use block or flag)", mode)
	}
	pub, err := signon.ParseBanFeedPublicKey(keyPart)
	if err != nil {
		return signon.FeedSpec{}, err
	}
	return signon.FeedSpec{
		URL:    u.String(),
		PubKey: pub,
		Mode:   mode,
	}, nil
}

type dllManifestSpec struct {
	source string
	isHTTP bool
	pubKey ed25519.PublicKey
}

func parseDLLManifestSpec(spec string) (dllManifestSpec, bool, error) {
	spec = strings.TrimSpace(spec)
	if spec == "" {
		return dllManifestSpec{}, false, nil
	}
	source := spec
	var pub ed25519.PublicKey
	if idx := strings.LastIndexByte(spec, '#'); idx >= 0 {
		source = strings.TrimSpace(spec[:idx])
		keyText := strings.TrimSpace(spec[idx+1:])
		if keyText == "" {
			return dllManifestSpec{}, false, errors.New("empty Ed25519 public key after '#'")
		}
		decoded, err := decodeEd25519PublicKey(keyText)
		if err != nil {
			return dllManifestSpec{}, false, err
		}
		pub = decoded
	}
	if source == "" {
		return dllManifestSpec{}, false, errors.New("empty manifest path or URL")
	}
	lower := strings.ToLower(source)
	isHTTP := strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://")
	if isHTTP {
		u, err := url.Parse(source)
		if err != nil || u.Host == "" || u.User != nil {
			return dllManifestSpec{}, false, errors.New("invalid manifest URL")
		}
		if len(pub) == 0 {
			return dllManifestSpec{}, false, errors.New("remote manifest URL requires #<ed25519-pubkey>")
		}
	}
	return dllManifestSpec{source: source, isHTTP: isHTTP, pubKey: pub}, true, nil
}

func decodeEd25519PublicKey(text string) (ed25519.PublicKey, error) {
	if len(text) == ed25519.PublicKeySize*2 {
		if raw, err := hex.DecodeString(text); err == nil && len(raw) == ed25519.PublicKeySize {
			return ed25519.PublicKey(raw), nil
		}
	}
	for _, enc := range []*base64.Encoding{
		base64.StdEncoding,
		base64.RawStdEncoding,
		base64.URLEncoding,
		base64.RawURLEncoding,
	} {
		if raw, err := enc.DecodeString(text); err == nil && len(raw) == ed25519.PublicKeySize {
			return ed25519.PublicKey(raw), nil
		}
	}
	return nil, errors.New("invalid Ed25519 public key (expected 32-byte base64 or 64-char hex)")
}

var dllManifestHTTPClient = &http.Client{
	Timeout: dllManifestHTTPTimeout,
	Transport: &http.Transport{
		Proxy: http.ProxyFromEnvironment,
		DialContext: (&net.Dialer{
			Timeout: 5 * time.Second,
		}).DialContext,
		TLSHandshakeTimeout:   5 * time.Second,
		ResponseHeaderTimeout: 5 * time.Second,
	},
	CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) >= 5 {
			return errors.New("too many redirects")
		}
		if len(via) > 0 && strings.EqualFold(via[len(via)-1].URL.Scheme, "https") && !strings.EqualFold(req.URL.Scheme, "https") {
			return errors.New("refusing HTTPS downgrade redirect")
		}
		return nil
	},
}

func loadIntegrityDLLManifest(ctx context.Context, spec string, log logx.Logger) ([]lobby.ModuleStamp, error) {
	parsed, ok, err := parseDLLManifestSpec(spec)
	if err != nil || !ok {
		return nil, err
	}
	if !parsed.isHTTP {
		if len(parsed.pubKey) == 0 {
			stamps, err := lobby.LoadModuleManifest(parsed.source)
			if err != nil {
				return nil, err
			}
			if log != nil {
				log.Infof("[integrity] Loaded %d module stamps from manifest %s", len(stamps), parsed.source)
			}
			return stamps, nil
		}
		f, err := os.Open(parsed.source)
		if err != nil {
			return nil, err
		}
		defer f.Close()
		raw, err := io.ReadAll(io.LimitReader(f, maxDLLManifestBytes+1))
		if err != nil {
			return nil, err
		}
		if len(raw) > maxDLLManifestBytes {
			return nil, fmt.Errorf("manifest %s exceeds %d bytes", parsed.source, maxDLLManifestBytes)
		}
		stamps, err := lobby.VerifySignedModuleManifest(parsed.pubKey, raw)
		if err != nil {
			return nil, err
		}
		if log != nil {
			log.Infof("[integrity] Loaded %d verified module stamps from signed manifest %s", len(stamps), parsed.source)
		}
		return stamps, nil
	}

	reqCtx, cancel := context.WithTimeout(ctx, dllManifestHTTPTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, parsed.source, nil)
	if err != nil {
		return nil, err
	}
	resp, err := dllManifestHTTPClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("fetch manifest: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("fetch manifest: HTTP %s", resp.Status)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxDLLManifestBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read manifest: %w", err)
	}
	if len(raw) > maxDLLManifestBytes {
		return nil, fmt.Errorf("manifest exceeds %d bytes", maxDLLManifestBytes)
	}
	stamps, err := lobby.VerifySignedModuleManifest(parsed.pubKey, raw)
	if err != nil {
		return nil, err
	}
	if log != nil {
		log.Infof("[integrity] Loaded %d verified module stamps from signed remote manifest", len(stamps))
	}
	return stamps, nil
}

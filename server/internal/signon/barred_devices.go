// SPDX-FileCopyrightText: Copyright (C) 2026 OpenWatch Team
// SPDX-License-Identifier: LicenseRef-OpenWatch-Snapshot-1.0

package signon

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"openwatch/internal/deviceid"
	"openwatch/internal/fileutil"
)

// Retention and capacity defaults for privacy-preserving device barring.
const (
	// DeviceSeenRetention is how long seen anonymized device tokens stay in the RAM-only LRU
	// so a delayed ban after a kick can still bar the cheater's device. Innocent players' tokens
	// are never written to disk.
	DeviceSeenRetention = 7 * 24 * time.Hour

	// DeviceBarTTL is the automatic expiry duration for persisted barred device entries.
	DeviceBarTTL = 180 * 24 * time.Hour

	// DefaultMaxSeenAccounts caps how many accounts are tracked in the RAM-only LRU.
	DefaultMaxSeenAccounts = 16384

	deviceSeenPruneInterval = 5 * time.Minute
	maxSeenSetsPerAccount   = 8
	maxRemovedIDs           = 4096
	barredDevicesVersion    = 1
	pepperDomain            = "ow-pepper-v1:"
	realmIDFileName         = "realm_id"
	devicePepperFileName    = "device_pepper"
	barredDevicesFileName   = "barred_devices.json"
	banFeedFileName         = "banfeed_entries.json"
)

// BarredDeviceEntry is one banned account's peppered anonymized device record persisted in
// barred_devices.json. Raw signals, unpeppered local tokens, and publishable ban fingerprints
// are never written to barred_devices.json.
type BarredDeviceEntry struct {
	ID        string         `json:"id"`
	Account   string         `json:"account"`
	Buckets   map[int]string `json:"buckets"` // bucket (0..3) -> peppered HMAC-SHA256 hex
	Reason    string         `json:"reason,omitempty"`
	Tier      string         `json:"tier,omitempty"`
	CreatedAt time.Time      `json:"created_at"`
	ExpiresAt time.Time      `json:"expires_at"`
}

type barredDevicesFile struct {
	Version int                 `json:"version"`
	Entries []BarredDeviceEntry `json:"entries"`
	Removed []string            `json:"removed,omitempty"`
	Follow  []string            `json:"follow,omitempty"`
}

type seenDevice struct {
	tokens   map[int]string // bucket -> localToken (lowercase 64-char hex)
	lastSeen time.Time
}

// DeviceStore manages the server's public realm_id, private device_pepper, RAM-only 7-day LRU
// of seen player tokens, and persisted barred_devices.json (containing only banned accounts).
type DeviceStore struct {
	mu              sync.Mutex
	stateDir        string // empty keeps everything in RAM only
	now             func() time.Time
	realmID         []byte // 32-byte public realm key
	realmIDHex      string
	pepper          []byte // 32-byte local secret pepper (0600)
	maxSeenAccounts int

	// RAM-only 7-day LRU of normalized account -> seen local tokens. Never persisted to disk.
	seen      map[string][]seenDevice
	lastPrune time.Time

	// Persisted in barred_devices.json (peppered only; only populated on BarDevice / UnbarDevice).
	entries []BarredDeviceEntry
	removed []string
	follow  []string

	// Persisted separately in banfeed_entries.json (zero account names; publishable ban_fp[b] only).
	feedEntries []BanFeedEntry
}

// OpenDeviceStore opens or initializes a DeviceStore in stateDir. When stateDir is empty,
// the store operates purely in memory with ephemeral keys (useful for tests).
func OpenDeviceStore(stateDir string, now func() time.Time) (*DeviceStore, error) {
	if now == nil {
		now = time.Now
	}
	ds := &DeviceStore{
		stateDir:        stateDir,
		now:             now,
		maxSeenAccounts: DefaultMaxSeenAccounts,
		seen:            map[string][]seenDevice{},
	}
	if stateDir == "" {
		ds.realmID = make([]byte, 32)
		ds.pepper = make([]byte, 32)
		if _, err := rand.Read(ds.realmID); err != nil {
			return nil, fmt.Errorf("signon: generating realm id: %w", err)
		}
		if _, err := rand.Read(ds.pepper); err != nil {
			return nil, fmt.Errorf("signon: generating device pepper: %w", err)
		}
		ds.realmIDHex = hex.EncodeToString(ds.realmID)
		return ds, nil
	}
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		return nil, fmt.Errorf("signon: creating device state dir: %w", err)
	}
	realm, err := loadOrCreateSecret32(filepath.Join(stateDir, realmIDFileName), 0o644)
	if err != nil {
		return nil, fmt.Errorf("signon: realm_id: %w", err)
	}
	pepper, err := loadOrCreateSecret32(filepath.Join(stateDir, devicePepperFileName), 0o600)
	if err != nil {
		return nil, fmt.Errorf("signon: device_pepper: %w", err)
	}
	ds.realmID = realm
	ds.realmIDHex = hex.EncodeToString(realm)
	ds.pepper = pepper

	if err := ds.loadLocked(); err != nil {
		return nil, err
	}
	if _, err := ds.PruneExpired(); err != nil {
		return nil, err
	}
	return ds, nil
}

func loadOrCreateSecret32(path string, perm os.FileMode) ([]byte, error) {
	data, err := os.ReadFile(path)
	if err == nil {
		raw, derr := hex.DecodeString(strings.TrimSpace(string(data)))
		if derr != nil || len(raw) != 32 {
			return nil, fmt.Errorf("corrupt 32-byte hex key in %s", path)
		}
		return raw, nil
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, err
	}
	if err := fileutil.WriteAtomic(path, []byte(hex.EncodeToString(key)+"\n"), perm); err != nil {
		return nil, err
	}
	return key, nil
}

func (d *DeviceStore) barredPath() string {
	if d.stateDir == "" {
		return ""
	}
	return filepath.Join(d.stateDir, barredDevicesFileName)
}

func (d *DeviceStore) banFeedPath() string {
	if d.stateDir == "" {
		return ""
	}
	return filepath.Join(d.stateDir, banFeedFileName)
}

func (d *DeviceStore) loadLocked() error {
	path := d.barredPath()
	if path == "" {
		return nil
	}
	data, err := os.ReadFile(path)
	if err == nil {
		var file barredDevicesFile
		if err := json.Unmarshal(data, &file); err != nil {
			return fmt.Errorf("signon: parsing barred devices in %s: %w", path, err)
		}
		d.entries = file.Entries
		d.removed = file.Removed
		d.follow = file.Follow
	} else if !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("signon: reading barred devices: %w", err)
	}
	feedData, err := os.ReadFile(d.banFeedPath())
	if err == nil {
		var entries []BanFeedEntry
		if err := json.Unmarshal(feedData, &entries); err != nil {
			return fmt.Errorf("signon: parsing ban feed entries in %s: %w", d.banFeedPath(), err)
		}
		d.feedEntries = entries
	} else if !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("signon: reading ban feed entries: %w", err)
	}
	return nil
}

func (d *DeviceStore) saveLocked() error {
	path := d.barredPath()
	if path == "" {
		return nil
	}
	file := barredDevicesFile{
		Version: barredDevicesVersion,
		Entries: d.entries,
		Removed: d.removed,
		Follow:  d.follow,
	}
	if file.Entries == nil {
		file.Entries = []BarredDeviceEntry{}
	}
	data, err := json.MarshalIndent(file, "", "  ")
	if err != nil {
		return err
	}
	if err := fileutil.WriteAtomic(path, data, 0o600); err != nil {
		return fmt.Errorf("signon: writing barred devices: %w", err)
	}
	feedPath := d.banFeedPath()
	if len(d.feedEntries) == 0 {
		if err := os.Remove(feedPath); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("signon: removing empty ban feed entries: %w", err)
		}
		return nil
	}
	feedData, err := json.MarshalIndent(d.feedEntries, "", "  ")
	if err != nil {
		return err
	}
	if err := fileutil.WriteAtomic(feedPath, feedData, 0o600); err != nil {
		return fmt.Errorf("signon: writing ban feed entries: %w", err)
	}
	return nil
}

// RealmID returns a copy of the server's 32-byte public realm identifier.
func (d *DeviceStore) RealmID() []byte {
	return append([]byte(nil), d.realmID...)
}

// RealmIDHex returns the server's public realm identifier as 64 lowercase hex characters.
func (d *DeviceStore) RealmIDHex() string {
	return d.realmIDHex
}

func (d *DeviceStore) pepperToken(bucket int, localToken string) string {
	mac := hmac.New(sha256.New, d.pepper)
	mac.Write([]byte(pepperDomain + strconv.Itoa(bucket) + ":" + strings.ToLower(strings.TrimSpace(localToken))))
	return hex.EncodeToString(mac.Sum(nil))
}

func normAccount(account string) string {
	return strings.ToLower(strings.TrimSpace(account))
}

func containsNormAccount(list []string, key string) bool {
	return slices.ContainsFunc(list, func(item string) bool {
		return normAccount(item) == key
	})
}

// RecordSeen stores an account's incoming realm-scoped local tokens in the RAM-only 7-day LRU.
// Innocent players' tokens are never persisted to disk.
func (d *DeviceStore) RecordSeen(account string, localTokens map[int]string) {
	key := normAccount(account)
	if key == "" {
		return
	}
	norm, ok := normalizeDeviceTokens(localTokens)
	if !ok || len(norm) == 0 {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	now := d.now()
	if d.lastPrune.IsZero() || now.Sub(d.lastPrune) >= deviceSeenPruneInterval || now.Before(d.lastPrune) || len(d.seen) > d.maxSeenAccounts {
		d.pruneSeenLocked(now)
	}

	sets := d.seen[key]
	for i := range sets {
		if maps.Equal(sets[i].tokens, norm) {
			sets[i].lastSeen = now
			// Move refreshed set to the back (most recent).
			if i != len(sets)-1 {
				item := sets[i]
				sets = append(sets[:i], sets[i+1:]...)
				sets = append(sets, item)
			}
			d.seen[key] = sets
			return
		}
	}
	sets = append(sets, seenDevice{tokens: norm, lastSeen: now})
	if len(sets) > maxSeenSetsPerAccount {
		sets = sets[len(sets)-maxSeenSetsPerAccount:]
	}
	d.seen[key] = sets

	if len(d.seen) > d.maxSeenAccounts {
		d.pruneSeenLocked(now)
	}
	for len(d.seen) > d.maxSeenAccounts {
		d.evictOldestSeenAccountLocked(key)
	}
}

func (d *DeviceStore) pruneSeenLocked(now time.Time) {
	d.lastPrune = now
	for acc, sets := range d.seen {
		kept := sets[:0]
		for _, s := range sets {
			if now.Sub(s.lastSeen) < DeviceSeenRetention {
				kept = append(kept, s)
			}
		}
		if len(kept) == 0 {
			delete(d.seen, acc)
		} else {
			d.seen[acc] = kept
		}
	}
}

func (d *DeviceStore) evictOldestSeenAccountLocked(keep string) {
	var oldestAcc string
	var oldestTime time.Time
	for acc, sets := range d.seen {
		if acc == keep || len(sets) == 0 {
			continue
		}
		latest := sets[len(sets)-1].lastSeen
		if oldestAcc == "" || latest.Before(oldestTime) {
			oldestAcc = acc
			oldestTime = latest
		}
	}
	if oldestAcc != "" {
		delete(d.seen, oldestAcc)
	}
}

// CheckDevice checks incoming realm-scoped local tokens against non-expired barred entries.
// Rule:
//   - hardBlock = true if BucketTPM (0) matches OR >= 2 buckets match a non-expired barred entry.
//   - softFlag  = true if no entry hard-blocks and exactly 1 non-TPM bucket matches.
func (d *DeviceStore) CheckDevice(localTokens map[int]string) (matchedAccount string, hardBlock bool, softFlag bool) {
	norm, ok := normalizeDeviceTokens(localTokens)
	if !ok || len(norm) == 0 {
		return "", false, false
	}
	peppered := make(map[int][]byte, len(norm))
	for b, tok := range norm {
		peppered[b] = []byte(d.pepperToken(b, tok))
	}

	d.mu.Lock()
	defer d.mu.Unlock()
	now := d.now()

	var softAcc string
	for _, entry := range d.entries {
		if !entry.ExpiresAt.IsZero() && !now.Before(entry.ExpiresAt) {
			continue
		}
		matches := 0
		tpmMatch := false
		for b, wantHex := range entry.Buckets {
			gotBytes, exists := peppered[b]
			if !exists {
				continue
			}
			wantBytes := []byte(strings.ToLower(strings.TrimSpace(wantHex)))
			if len(gotBytes) == len(wantBytes) && subtle.ConstantTimeCompare(gotBytes, wantBytes) == 1 {
				matches++
				if b == deviceid.BucketTPM {
					tpmMatch = true
				}
			}
		}
		if tpmMatch || matches >= 2 {
			return entry.Account, true, false
		}
		if matches == 1 && !softFlag {
			softFlag = true
			softAcc = entry.Account
		}
	}
	if softFlag {
		return softAcc, false, true
	}
	return "", false, false
}

// BarDevice bars all device token sets seen in RAM for account within DeviceSeenRetention,
// persists their peppered tokens with 180-day expiry to barred_devices.json, and returns
// the count of newly barred buckets plus the publishable ban_fp[b] map for bans.json export.
func (d *DeviceStore) BarDevice(account, reason, tier string) (bucketsBarred int, banFPs map[int]string, err error) {
	display := strings.TrimSpace(account)
	key := normAccount(display)
	if key == "" {
		return 0, nil, errors.New("signon: empty account for BarDevice")
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	now := d.now()
	d.pruneSeenLocked(now)

	changed := false
	if !containsNormAccount(d.follow, key) {
		d.follow = append(d.follow, key)
		changed = true
	}

	sets := d.seen[key]
	if len(sets) == 0 {
		if changed {
			if err := d.saveLocked(); err != nil {
				return 0, nil, err
			}
		}
		return 0, nil, nil
	}

	banFPs = make(map[int]string, deviceid.NumBuckets)
	for _, set := range sets {
		n, fps, added, berr := d.barTokensLocked(display, reason, tier, set.tokens, now)
		if berr != nil {
			return 0, nil, berr
		}
		bucketsBarred += n
		if added {
			changed = true
		}
		for b, fp := range fps {
			banFPs[b] = fp
		}
	}
	if changed {
		if err := d.saveLocked(); err != nil {
			return 0, nil, err
		}
	}
	if len(banFPs) == 0 {
		banFPs = nil
	}
	return bucketsBarred, banFPs, nil
}

// BarDeviceTokens bars an explicit local token set for a banned account, persists its
// peppered tokens to barred_devices.json, and returns newly barred buckets and ban_fp[b].
func (d *DeviceStore) BarDeviceTokens(account, reason, tier string, localTokens map[int]string) (bucketsBarred int, banFPs map[int]string, err error) {
	display := strings.TrimSpace(account)
	key := normAccount(display)
	if key == "" {
		return 0, nil, errors.New("signon: empty account for BarDeviceTokens")
	}
	norm, ok := normalizeDeviceTokens(localTokens)
	if !ok || len(norm) == 0 {
		return 0, nil, nil
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	now := d.now()
	n, fps, changed, err := d.barTokensLocked(display, reason, tier, norm, now)
	if err != nil {
		return 0, nil, err
	}
	if !containsNormAccount(d.follow, key) {
		d.follow = append(d.follow, key)
		changed = true
	}
	if changed {
		if err := d.saveLocked(); err != nil {
			return 0, nil, err
		}
	}
	return n, fps, nil
}

func (d *DeviceStore) barTokensLocked(account, reason, tier string, norm map[int]string, now time.Time) (int, map[int]string, bool, error) {
	key := normAccount(account)
	peppered := make(map[int]string, len(norm))
	banFPs := make(map[int]string, len(norm))
	for b, tok := range norm {
		peppered[b] = d.pepperToken(b, tok)
		banFPs[b] = deviceid.ComputeBanFingerprint(tok)
	}
	expires := now.Add(DeviceBarTTL)

	// Check if an active entry for this exact account+buckets already exists; if so, refresh expiry.
	for i := range d.entries {
		e := &d.entries[i]
		if normAccount(e.Account) == key && maps.Equal(e.Buckets, peppered) && (e.ExpiresAt.IsZero() || now.Before(e.ExpiresAt)) {
			e.ExpiresAt = expires
			if reason != "" {
				e.Reason = reason
			}
			if tier != "" {
				e.Tier = tier
			}
			d.upsertFeedEntryLocked(BanFeedEntry{
				ID:        e.ID,
				Buckets:   maps.Clone(banFPs),
				Reason:    e.Reason,
				Tier:      e.Tier,
				ExpiresAt: expires.UTC(),
			})
			return 0, banFPs, true, nil
		}
	}

	// Enforce per-account cap on barred device snapshots.
	acctEntries := 0
	for _, e := range d.entries {
		if normAccount(e.Account) == key && (e.ExpiresAt.IsZero() || now.Before(e.ExpiresAt)) {
			acctEntries++
		}
	}
	if acctEntries >= maxSeenSetsPerAccount {
		return 0, banFPs, false, nil
	}

	var idBytes [16]byte
	if _, err := rand.Read(idBytes[:]); err != nil {
		return 0, nil, false, err
	}
	entry := BarredDeviceEntry{
		ID:        hex.EncodeToString(idBytes[:]),
		Account:   account,
		Buckets:   peppered,
		Reason:    reason,
		Tier:      tier,
		CreatedAt: now.UTC(),
		ExpiresAt: expires.UTC(),
	}
	d.entries = append(d.entries, entry)
	d.upsertFeedEntryLocked(BanFeedEntry{
		ID:        entry.ID,
		Buckets:   maps.Clone(banFPs),
		Reason:    reason,
		Tier:      tier,
		ExpiresAt: expires.UTC(),
	})
	return len(peppered), banFPs, true, nil
}

func (d *DeviceStore) upsertFeedEntryLocked(fe BanFeedEntry) {
	if fe.ID == "" || len(fe.Buckets) == 0 {
		return
	}
	for i := range d.feedEntries {
		if d.feedEntries[i].ID == fe.ID {
			d.feedEntries[i] = fe
			return
		}
	}
	d.feedEntries = append(d.feedEntries, fe)
}

// UnbarDevice removes all barred device entries belonging to account, marks their IDs
// as removed for bans.json revocation sync, and returns how many entries were removed.
func (d *DeviceStore) UnbarDevice(account string) (int, error) {
	key := normAccount(account)
	if key == "" {
		return 0, nil
	}
	d.mu.Lock()
	defer d.mu.Unlock()

	removedCount := 0
	removedSet := map[string]struct{}{}
	kept := make([]BarredDeviceEntry, 0, len(d.entries))
	for _, e := range d.entries {
		if normAccount(e.Account) == key {
			removedCount++
			if e.ID != "" {
				removedSet[e.ID] = struct{}{}
				if !slices.Contains(d.removed, e.ID) {
					d.removed = append(d.removed, e.ID)
				}
			}
			continue
		}
		kept = append(kept, e)
	}
	if len(removedSet) > 0 && len(d.feedEntries) > 0 {
		keptFeed := make([]BanFeedEntry, 0, len(d.feedEntries))
		for _, fe := range d.feedEntries {
			if _, gone := removedSet[fe.ID]; !gone {
				keptFeed = append(keptFeed, fe)
			}
		}
		d.feedEntries = keptFeed
	}
	if len(d.removed) > maxRemovedIDs {
		d.removed = d.removed[len(d.removed)-maxRemovedIDs:]
	}
	prevFollowLen := len(d.follow)
	d.follow = slices.DeleteFunc(d.follow, func(item string) bool {
		return normAccount(item) == key
	})
	followRemoved := len(d.follow) != prevFollowLen
	if removedCount == 0 && !followRemoved {
		return 0, nil
	}
	d.entries = kept
	if err := d.saveLocked(); err != nil {
		return 0, err
	}
	return removedCount, nil
}

// Follows reports whether future device logins by the banned account should also be barred.
func (d *DeviceStore) Follows(account string) bool {
	key := normAccount(account)
	if key == "" {
		return false
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	return containsNormAccount(d.follow, key)
}

// RemovedIDs returns a copy of entry IDs removed by UnbarDevice for bans.json sync.
func (d *DeviceStore) RemovedIDs() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return slices.Clone(d.removed)
}

// Entries returns a snapshot of all non-expired barred device entries.
func (d *DeviceStore) Entries() []BarredDeviceEntry {
	d.mu.Lock()
	defer d.mu.Unlock()
	now := d.now()
	out := make([]BarredDeviceEntry, 0, len(d.entries))
	for _, e := range d.entries {
		if !e.ExpiresAt.IsZero() && !now.Before(e.ExpiresAt) {
			continue
		}
		cp := e
		cp.Buckets = maps.Clone(e.Buckets)
		out = append(out, cp)
	}
	return out
}

// ExportBanFeed builds an unsigned BanFeed snapshot from all active, non-expired barred device
// entries (zero account names, zero raw tokens).
func (d *DeviceStore) ExportBanFeed(publisher string, seq uint64) BanFeed {
	d.mu.Lock()
	defer d.mu.Unlock()
	now := d.now().UTC()
	entries := make([]BanFeedEntry, 0, len(d.feedEntries))
	for _, fe := range d.feedEntries {
		if !fe.ExpiresAt.IsZero() && !now.Before(fe.ExpiresAt) {
			continue
		}
		if len(fe.Buckets) == 0 {
			continue
		}
		cp := fe
		cp.Buckets = maps.Clone(fe.Buckets)
		entries = append(entries, cp)
	}
	return BanFeed{
		Publisher: strings.TrimSpace(publisher),
		RealmID:   d.realmIDHex,
		Seq:       seq,
		UpdatedAt: now,
		Entries:   entries,
	}
}

// PruneExpired removes entries past their ExpiresAt from barred_devices.json and banfeed_entries.json.
func (d *DeviceStore) PruneExpired() (int, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	now := d.now()
	kept := make([]BarredDeviceEntry, 0, len(d.entries))
	pruned := 0
	for _, e := range d.entries {
		if !e.ExpiresAt.IsZero() && !now.Before(e.ExpiresAt) {
			pruned++
			continue
		}
		kept = append(kept, e)
	}
	keptFeed := make([]BanFeedEntry, 0, len(d.feedEntries))
	feedPruned := 0
	for _, fe := range d.feedEntries {
		if !fe.ExpiresAt.IsZero() && !now.Before(fe.ExpiresAt) {
			feedPruned++
			continue
		}
		keptFeed = append(keptFeed, fe)
	}
	if pruned == 0 && feedPruned == 0 {
		return 0, nil
	}
	d.entries = kept
	d.feedEntries = keptFeed
	if err := d.saveLocked(); err != nil {
		return 0, err
	}
	return pruned, nil
}

func normalizeDeviceTokens(raw map[int]string) (map[int]string, bool) {
	if len(raw) == 0 {
		return nil, true
	}
	if len(raw) > deviceid.NumBuckets {
		return nil, false
	}
	out := make(map[int]string, len(raw))
	for b, tok := range raw {
		if !deviceid.ValidBucket(b) {
			return nil, false
		}
		norm := strings.ToLower(strings.TrimSpace(tok))
		if !validHexSHA256(norm) {
			return nil, false
		}
		out[b] = norm
	}
	return out, true
}

func normalizePeerProofs(raw map[string]map[int]string) (map[string]map[int]string, bool) {
	if len(raw) == 0 {
		return nil, true
	}
	if len(raw) > MaxSubscribedFeeds {
		return nil, false
	}
	out := make(map[string]map[int]string, len(raw))
	for realmHex, buckets := range raw {
		normRealm := strings.ToLower(strings.TrimSpace(realmHex))
		if !validHexSHA256(normRealm) {
			return nil, false
		}
		normBuckets, ok := normalizeDeviceTokens(buckets)
		if !ok {
			return nil, false
		}
		if len(normBuckets) > 0 {
			out[normRealm] = normBuckets
		}
	}
	return out, true
}

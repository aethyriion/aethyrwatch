// SPDX-FileCopyrightText: Copyright (C) 2026 OpenWatch Team
// SPDX-License-Identifier: LicenseRef-OpenWatch-Snapshot-1.0

package match

import (
	"time"

	"openwatch/internal/game/aimstat"
	"openwatch/internal/game/combat"
	"openwatch/internal/game/guidname"
)

// softSuppressDuration is the outgoing damage suppression window engaged on confirmed Tier A
// live anti-cheat alerts while asynchronous ban/cancel enforcement processes.
const softSuppressDuration = 5 * time.Second

// breakPlayerAim resets a player's aim continuity and invalidates the HoldClick baseline so the
// next command never compares a post-snap click against stale pre-reset angles (while keeping
// p.lastCommand non-nil for frame-tracking and movement callers).
func (m *Match) breakPlayerAim(p *Player) {
	if p == nil {
		return
	}
	m.markClickBroken(p)
	if m.combat != nil {
		m.combat.BreakAim(p)
	}
}

// markClickBroken invalidates HoldClick continuity for p's next command without clearing p.lastCommand.
func (m *Match) markClickBroken(p *Player) {
	if p == nil {
		return
	}
	if m.clickBroken == nil {
		m.clickBroken = map[*Player]bool{}
	}
	m.clickBroken[p] = true
}

// breakAllAim resets aim continuity and invalidates HoldClick baselines for every player in the match.
func (m *Match) breakAllAim() {
	for _, p := range m.players {
		m.markClickBroken(p)
	}
	if m.combat != nil {
		m.combat.BreakAimAll()
	}
}

// SuppressPlayer suppresses all outgoing offensive damage and combat hits from accountID against
// other players and targets for duration of match time. Repeated calls extend the active window.
// Passing duration <= 0 clears any active suppression immediately.
func (m *Match) SuppressPlayer(accountID uint32, duration time.Duration) {
	if accountID == 0 {
		return
	}
	key := uint64(accountID)
	if duration <= 0 {
		delete(m.suppressed, key)
		return
	}
	until := m.now + duration.Seconds()
	if m.suppressed == nil {
		m.suppressed = map[uint64]float64{}
	}
	if cur, ok := m.suppressed[key]; !ok || until > cur {
		m.suppressed[key] = until
	}
}

// IsSuppressed reports whether outgoing damage suppression is currently active for accountID.
func (m *Match) IsSuppressed(accountID uint32) bool {
	if accountID == 0 || m.suppressed == nil {
		return false
	}
	key := uint64(accountID)
	until, ok := m.suppressed[key]
	if !ok {
		return false
	}
	if m.now >= until {
		delete(m.suppressed, key)
		return false
	}
	return true
}

// SuppressOutgoing reports whether outgoing offensive damage from combatant c is currently suppressed.
func (m *Match) SuppressOutgoing(c combat.Combatant) bool {
	p, ok := c.(*Player)
	if !ok || p == nil || p.bot != nil || p.account == 0 {
		return false
	}
	return m.IsSuppressed(uint32(p.account))
}

// liveAntiCheatEnabled reports whether live anti-cheat enforcement callbacks and rolling suppression
// are active for this match: only in non-custom, non-Practice-Range, non-training/PvE PvP matches.
// Aim statistics are still recorded in all modes.
func (m *Match) liveAntiCheatEnabled() bool {
	if m.IsCustom() || m.waves != nil || len(m.maps.AI) > 0 {
		return false
	}
	if guidname.IsPracticeRange(m.maps.MapGUID, m.maps.ModeGUID) {
		return false
	}
	switch m.maps.ModeGUID {
	case guidname.ModePracticeRange, guidname.ModeTutorial, guidname.ModeRecorded, guidname.ModeSkirmish,
		guidname.ModeJunkensteinsRevenge, guidname.ModeUprising, guidname.ModeUprisingAllHeroes,
		guidname.ModeRetribution, guidname.ModeStormRising:
		return false
	}
	return true
}

// onAimViolation handles a live Tier A or Tier C violation from a player's aimstat collector.
func (m *Match) onAimViolation(c combat.Combatant, v aimstat.LiveViolation) {
	p, ok := c.(*Player)
	if !ok || p == nil || p.bot != nil || p.account == 0 {
		return
	}
	if !m.liveAntiCheatEnabled() {
		return
	}
	accountID := uint32(p.account)
	if m.deps != nil && m.deps.Log != nil {
		m.warnf("anti-cheat tier %s (%s) %s (account %d): %s", v.Tier, v.Reason, p.name, accountID, v.Detail)
	}
	if v.Tier == aimstat.TierA {
		m.SuppressPlayer(accountID, softSuppressDuration)
	}
	cb := m.OnAntiCheat
	if cb == nil && m.deps != nil {
		cb = m.deps.OnAntiCheat
	}
	if cb != nil {
		cb(accountID, v.Tier, v.Reason, v.Detail)
	}
}

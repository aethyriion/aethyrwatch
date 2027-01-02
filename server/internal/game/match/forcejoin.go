// SPDX-FileCopyrightText: Copyright (C) 2026 OpenWatch Team
// SPDX-License-Identifier: LicenseRef-OpenWatch-Snapshot-1.0

package match

import "openwatch/internal/game/guidname"

// A player whom an admin's .forcejoin put in the match (gamehost.PlayerSpec.With), and one on the units' side of a mission. The server's own
// rules: the game had neither.

// joinWait is how long the mode's own graphs have to make the picked hero's body before the server does.
const joinWait = 2.0

// stepJoined gives a joined player with a picked hero its body when the mode makes none, as in the rounds of Snowball Offensive.
func (m *Match) stepJoined() {
	for _, p := range m.players {
		if p.with == 0 {
			continue
		}
		pick := p.left.Get()
		hero, known := m.pickable(p, pick)
		if p.gone || p.hasBody || !p.left.IsSet() || !known || m.over() || m.assembling() || m.heroSelectHeld() {
			p.bodyDue.Clear()
			continue
		}
		if !p.bodyDue.IsSet() {
			p.bodyDue.Set(m.now + joinWait)
		}
		if m.now < p.bodyDue.Get() {
			continue
		}
		at := m.teamSpawn(p)
		if beside, ok := m.besideFoes(p); ok {
			at = beside
		}
		m.logf("%s joined by a command: the mode makes no body, so the server does", p.Describe())
		m.switchHeroAt(p, hero, &at)
		m.sendController(p)
	}
}

// heroSelectHeld reports whether the mode's graph holds its hero select (the assemble message).
func (m *Match) heroSelectHeld() bool {
	return m.modePlay.mode != nil && m.modePlay.mode.Raised(guidname.MessageAssembling)
}

// besideFoes is where a player on the units' side of a mission comes in, as that side has no spawn room: behind the player it was put in
// with, else behind the first living defender. False for any other player.
func (m *Match) besideFoes(p *Player) (spawnPoint, bool) {
	if p.bot != nil || p.team != 1 || m.waves == nil && !m.junkensteinMode() {
		return spawnPoint{}, false
	}
	var foe *Player
	for _, o := range m.players {
		if o.bot != nil || o.gone || !o.hasBody || o.team != 0 || m.combat.IsDead(o) {
			continue
		}
		if foe == nil || o.account == p.with {
			foe = o
		}
	}
	if foe == nil {
		return spawnPoint{}, false
	}
	var floor botFloor
	if w := m.collisionWorld(); w != nil {
		floor = w
	}
	at, ok := botSpot(floor, foe.mover.Position, foe.mover.Yaw+32768, nil)
	if !ok {
		at = foe.mover.Position
	}
	return spawnPoint{position: at, yaw: float64(foe.mover.Yaw) * 360 / 65536}, true
}

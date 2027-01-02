// SPDX-FileCopyrightText: Copyright (C) 2026 OpenWatch Team
// SPDX-License-Identifier: LicenseRef-OpenWatch-Snapshot-1.0

package match

import (
	"testing"

	"openwatch/internal/game/guidname"
	"openwatch/internal/gamehost"
)

// Catches: .hero that does nothing in a role queue's match for a hero of another role or an NPC (live 2026-12-31), a hero it gave that the
// respawn takes back, and a player's own pick that the queued role no longer refuses.
func TestAHeroGivenByACommandNeedsNoQueuedRole(t *testing.T) {
	t.Parallel()
	for _, given := range []uint64{guidname.HeroReaper, guidname.HeroHeavyAssault} {
		a := newBenchCard(t, gameOf(t, guidname.MapIlios, guidname.ModeControl, 6, 6), 0, serverOnly(nil))
		p := a.add(gamehost.PlayerSpec{Account: 1, Name: "Tank", Role: 2})
		a.boxes[p] = &testBox{clock: &a.tick, stock: stockChecker(t, a.m.deps.Graphs), mapGUID: a.m.maps.MapGUID, t: t}
		p.Attach(a.boxes[p])
		foe := a.join(2, "Foe", 1)
		a.spawn(p)
		a.spawn(foe)
		a.pick(foe, guidname.HeroReaper)
		a.pick(p, guidname.HeroReinhardt)
		plays := func(hero uint64, seconds float64, when string) {
			t.Helper()
			for from := a.now; a.now-from < seconds && !(p.hasBody && p.hero.GUID == hero && !a.m.combat.IsDead(p)); {
				a.run(0.25)
			}
			if !p.hasBody || p.hero.GUID != hero || a.m.combat.IsDead(p) {
				t.Fatalf("%s: plays %s (body %v)", when, p.hero.Name, p.hasBody)
			}
		}
		plays(guidname.HeroReinhardt, 60, "the pick of the queued role")
		a.m.SwitchHero(p, given)
		plays(given, 2, "the command in the spawn room")
		a.m.combat.KillByWorld(p)
		a.run(0.5)
		plays(given, 20, "the respawn")
		a.pick(p, guidname.HeroCassidy)
		a.run(1)
		plays(given, 0.1, "the player's own pick of another role")
	}
}

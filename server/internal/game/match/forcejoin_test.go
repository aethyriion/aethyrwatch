// SPDX-FileCopyrightText: Copyright (C) 2026 OpenWatch Team
// SPDX-License-Identifier: LicenseRef-OpenWatch-Snapshot-1.0

package match

import (
	"math"
	"testing"

	"openwatch/internal/catalog"
	"openwatch/internal/game/guidname"
	"openwatch/internal/gamehost"
)

// put adds an admin whom .forcejoin puts in the match with a player, loads its game and picks a hero.
func (a *bench) put(account uint64, team int, with *Player, hero uint64) *Player {
	a.t.Helper()
	p := a.add(gamehost.PlayerSpec{Account: account, Name: "Admin", Team: team, With: with.account})
	a.boxes[p] = &testBox{clock: &a.tick, stock: stockChecker(a.t, a.m.deps.Graphs), mapGUID: a.m.maps.MapGUID, t: a.t}
	p.Attach(a.boxes[p])
	a.spawn(p)
	a.pick(p, hero)
	return p
}

func gameOf(t *testing.T, mapGUID, mode uint64, sizes ...int) catalog.GameMap {
	t.Helper()
	game, ok := testDeps(t).Maps.Find(mapGUID, mode, "", false, sizes)
	if !ok {
		t.Fatalf("the data cannot host mode %X", mode)
	}
	return game
}

// Catches: a joined admin who takes a place the match still has, gets no body in a full team, or whose leave and result count.
func TestAJoinedAdminPlaysInAFullMatchAndCountsForNoOne(t *testing.T) {
	t.Parallel()
	a := newBenchCard(t, practice([2]int{1, 2}), 1, nil)
	first, foe := a.join(1, "First", 0), a.join(2, "Foe", 1)
	for _, p := range []*Player{first, foe} {
		a.spawn(p)
		a.pick(p, guidname.HeroReaper)
	}
	places := a.m.FreePlaces()
	admin := a.put(3, 0, first, guidname.HeroReaper)
	a.run(1)
	if !admin.hasBody || admin.team != 0 {
		t.Fatalf("the admin has a body: %v, on team %d", admin.hasBody, admin.team)
	}
	if now := a.m.FreePlaces(); now[0] != places[0] || now[1] != places[1] || now[1] != 1 {
		t.Errorf("free places %v, then %v with the admin", places, now)
	}
	if r := a.m.result(admin, 1); r.Card != 0 || r.Ranked {
		t.Errorf("its result counts for card %d (ranked %v)", r.Card, r.Ranked)
	}
	a.m.leaverResult(admin)
	if !admin.Spared() || len(a.m.results) != 0 {
		t.Errorf("its leave counts: spared %v, results %+v", admin.Spared(), a.m.results)
	}
}

// Catches: a round of Snowball Offensive, whose graph makes a late player's body at the next round only, that keeps the admin out.
func TestAJoinedAdminPlaysInASnowballRoundAtOnce(t *testing.T) {
	t.Parallel()
	a := newBenchCard(t, gameOf(t, 0x08000000000007F7, guidname.ModeMeisSnowballOffensive, 6, 6), 0, serverOnly(nil))
	first, foe := a.join(1, "First", 0), a.join(2, "Foe", 1)
	for _, p := range []*Player{first, foe} {
		a.spawn(p)
		a.pick(p, guidname.HeroMei)
	}
	for waited := 0; !first.hasBody && waited < 60; waited++ {
		a.run(1)
	}
	a.run(20)
	admin := a.put(3, 1, first, guidname.HeroMei)
	a.run(joinWait + 1)
	if !admin.hasBody || a.m.combat.IsDead(admin) {
		t.Fatalf("%.0f s after its pick the admin has a body: %v", joinWait+1, admin.hasBody)
	}
}

// Catches: an admin on the units' side of a mission who comes in far from the player it was put in with, or in no body at all.
func TestAJoinedAdminOnTheUnitsSideComesInBesideThePlayer(t *testing.T) {
	t.Parallel()
	a, p := retributionBench(t, guidname.CardRetributionAllHeroesNormal)
	a.pick(p, guidname.HeroReaper)
	for waited := 0; !p.hasBody && waited < 90; waited++ {
		a.run(1)
	}
	admin := a.put(3, 1, p, guidname.HeroSoldier76)
	a.run(joinWait + 1)
	if !admin.hasBody || admin.team != 1 {
		t.Fatalf("the admin has a body: %v, on team %d", admin.hasBody, admin.team)
	}
	if far := math.Hypot(admin.mover.Position[0]-p.mover.Position[0], admin.mover.Position[2]-p.mover.Position[2]); far > 8 {
		t.Errorf("the admin comes in %.1f m from the player", far)
	}
}

// Catches: .team that sends a living hero to its spawn room, heals it or takes its ultimate charge, one that a full team refuses, and clients
// that keep the old team's body.
func TestAForcedTeamKeepsTheHeroWhereItStands(t *testing.T) {
	t.Parallel()
	s := newSceneTuned(t, [2]int{1, 1}, nil, sceneHero{"Alpha", strikeHero, 0}, sceneHero{"Bravo", strikeHero, 1})
	p, m := s.order[0], s.a.m
	if err := m.ChangeTeam(p, 1); err == nil {
		t.Fatal("the team of one takes a second player: the test shows nothing")
	}
	s.placeFrom(p, p, [3]float64{0, 0, 30})
	s.drive(1, actor{p, steady(input{})})
	m.combat.VitalsOf(p).Damage(60)
	p.bodyScript.Comp.Set(342, 500.0)
	s.drive(0.1, actor{p, steady(input{})})
	at, body, health := p.mover.Position, p.body, m.combat.VitalsOf(p).Total()
	team, err := m.ForceTeam(p, gamehost.OtherTeam)
	if err != nil || team != 1 || p.team != 1 {
		t.Fatalf("on team %d (%d): %v", team, p.team, err)
	}
	s.drive(0.5, actor{p, steady(input{})})
	if far := math.Hypot(p.mover.Position[0]-at[0], p.mover.Position[2]-at[2]); far > 0.2 || m.combat.IsDead(p) {
		t.Errorf("the hero went %.1f m, dead %v", far, m.combat.IsDead(p))
	}
	if now := m.combat.VitalsOf(p).Total(); math.Abs(now-health) > 1 {
		t.Errorf("health %.0f, then %.0f", health, now)
	}
	if charge := ultCharge(p.bodyScript); charge < 500 {
		t.Errorf("the ultimate charge is %.0f, want 500 kept", charge)
	}
	if p.body == body {
		t.Error("its clients have the old team's body")
	}
	if team, err = m.ForceTeam(p, 0); err != nil || team != 0 || p.team != 0 {
		t.Errorf("back on team %d (%d): %v", team, p.team, err)
	}
}

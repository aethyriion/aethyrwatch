// SPDX-FileCopyrightText: Copyright (C) 2026 OpenWatch Team
// SPDX-License-Identifier: LicenseRef-OpenWatch-Snapshot-1.0

package match

import (
	"math"
	"slices"
	"testing"

	"openwatch/internal/game/archives"
	"openwatch/internal/game/commands"
	"openwatch/internal/game/guidname"
	"openwatch/internal/game/script/nodes"
	"openwatch/internal/game/server"
)

// archivesFillBench sets up an Archives match with Fill enabled (and empty Roles, as matchmaker.RoleMix returns for a 4-player
// card), joining n human players on team 0 and spawning them into the world.
func archivesFillBench(t *testing.T, mapGUID, modeGUID, card uint64, n int, withCollision bool) (*bench, []*Player) {
	t.Helper()
	deps := *testDeps(t)
	game, ok := deps.Maps.Find(mapGUID, modeGUID, "Archives", false, []int{4})
	if !ok {
		t.Fatalf("the data cannot host map %X mode %X", mapGUID, modeGUID)
	}
	game.Fill = true
	if withCollision {
		lib := gameModels(t)
		mode := game.ModeGUID
		lib.WorldWhenReady(game.MapGUID, game.Name, &mode)
		lib.Wait()
		lib.NavigationNow(game.MapGUID)
		deps.Collision = lib
	}
	a := &bench{t: t, now: 1000, tick: 1000, boxes: map[*Player]*testBox{}}
	a.m = New(&deps, game, card, func(p server.Player) { a.left = append(a.left, p.(*Player)) })
	var players []*Player
	for i := range n {
		p := a.join(uint64(i+1), string(rune('A'+i)), 0)
		a.spawn(p)
		players = append(players, p)
	}
	if withCollision && a.m.baseWorld() == nil {
		t.Skip("the map's collision did not load")
	}
	return a, players
}

// archivesToPlay skips any opening movie, submits the requested picks in the hero line-up (freeHero for 0), and advances the
// mission into its play stage plus one second for the fillers to spawn and settle.
func (a *bench) archivesToPlay(players []*Player, picks ...uint64) {
	a.t.Helper()
	for waited := 0.0; a.m.stage() < a.m.playStage(); waited += 0.5 {
		if waited > 160 {
			a.t.Fatalf("the mode graph is still at stage %d (want %d) after 160 s", a.m.stage(), a.m.playStage())
		}
		if a.m.mode.Comp.Running(archives.MovieGraph) != nil {
			if a.m.earlier() {
				for range 30 {
					for _, p := range players {
						p.TakeCommands([]commands.Command{{Frame: uint32(a.tick + 1), Subframe: commands.NoSubframe, Buttons: skipButton}})
					}
					a.step()
				}
				continue
			}
			a.run(0.5)
			continue
		}
		if !a.m.earlier() || a.m.lineupAcceptsPicks() {
			for i, p := range players {
				if !p.hasBody && !p.picked.IsSet() {
					var hero uint64
					if i < len(picks) && picks[i] != 0 {
						hero = picks[i]
					} else if h, ok := a.m.freeHero(p); ok {
						hero = h.GUID
					}
					if hero != 0 {
						a.pick(p, hero)
					}
				}
			}
		}
		a.run(0.5)
	}
	a.run(1)
}

// Catches: tagsWritten deadlocking on 4v0 Archives missions (Retribution, Uprising), Storm Rising spawning fillers on tick 1
// before sub-script 0x197B writes team 0's spawn tag, fillers stealing Story heroes during hero line-up, or fillers picking
// non-Story / duplicate heroes.
func TestArchivesFillStoryFillsExactRemainingStoryHeroes(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name      string
		mapGUID   uint64
		modeGUID  uint64
		card      uint64
		humanPick uint64
		roster    []uint64
	}{
		{
			name:      "Retribution Story",
			mapGUID:   guidname.MapRialtoArchives,
			modeGUID:  guidname.ModeRetribution,
			card:      guidname.CardRetributionStoryNormal,
			humanPick: guidname.HeroReaper,
			roster:    []uint64{guidname.HeroMoira, guidname.HeroCassidy, guidname.HeroGenji, guidname.HeroReaper},
		},
		{
			name:      "Uprising Story",
			mapGUID:   guidname.MapKingsRowArchives,
			modeGUID:  guidname.ModeUprising,
			card:      guidname.CardUprisingStoryNormal,
			humanPick: guidname.HeroTracer,
			roster:    []uint64{guidname.HeroReinhardt, guidname.HeroMercy, guidname.HeroTracer, guidname.HeroTorbjorn},
		},
		{
			name:      "Storm Rising Story",
			mapGUID:   guidname.MapHavanaStormRising,
			modeGUID:  guidname.ModeStormRising,
			card:      guidname.CardStormRisingStoryNormal,
			humanPick: guidname.HeroGenji,
			roster:    []uint64{guidname.HeroMercy, guidname.HeroGenji, guidname.HeroTracer, guidname.HeroWinston},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			a, players := archivesFillBench(t, tc.mapGUID, tc.modeGUID, tc.card, 1, false)
			p := players[0]

			// Before play begins (loading / opening movie / line-up), no filler bot has spawned to interfere with picks.
			a.run(0.5)
			if len(botsOf(a.m, 0)) != 0 {
				t.Fatalf("%s: %d bots spawned before play stage (stage %d)", tc.name, len(botsOf(a.m, 0)), a.m.stage())
			}

			a.archivesToPlay(players, tc.humanPick)

			if !p.hasBody || p.hero.GUID != tc.humanPick {
				t.Fatalf("%s: human has body %v hero %X, want %X", tc.name, p.hasBody, p.hero.GUID, tc.humanPick)
			}
			if tc.modeGUID == guidname.ModeStormRising && a.m.modePlay.writesTags {
				t.Errorf("Storm Rising root 0x19A3 unexpectedly set writesTags=true")
			}
			if tag, ok := a.m.mode.SpawnTag(0); !ok || tag == 0 {
				t.Errorf("%s: team-0 spawn tag not written at play stage (tag=%X, ok=%v)", tc.name, tag, ok)
			}
			bots := botsOf(a.m, 0)
			if len(bots) != 3 || len(botsOf(a.m, 1)) != 0 {
				t.Fatalf("%s: got %d team-0 and %d team-1 fillers, want 3 and 0", tc.name, len(bots), len(botsOf(a.m, 1)))
			}
			if !a.m.controlReleased() {
				t.Errorf("%s: controlReleased is false in play stage %d", tc.name, a.m.stage())
			}

			seen := map[uint64]bool{p.hero.GUID: true}
			for _, b := range bots {
				if !b.hasBody || !b.spawned || b.bot.owner != nil {
					t.Errorf("%s: filler %s body=%v spawned=%v owner=%v", tc.name, b.Describe(), b.hasBody, b.spawned, b.bot.owner)
				}
				if !b.bot.pocket || !b.bot.roams || b.bot.level != len(botSkills) {
					t.Errorf("%s: filler %s pocket=%v roams=%v level=%d, want true/true/%d", tc.name, b.Describe(), b.bot.pocket, b.bot.roams, b.bot.level, len(botSkills))
				}
				if !a.m.fillerMayFight(b) {
					t.Errorf("%s: filler %s cannot fight in play stage", tc.name, b.Describe())
				}
				if !slices.Contains(tc.roster, b.hero.GUID) {
					t.Errorf("%s: filler %s (%X) is not in the Story roster", tc.name, b.hero.Name, b.hero.GUID)
				}
				if seen[b.hero.GUID] {
					t.Errorf("%s: duplicate Story hero %s", tc.name, b.hero.Name)
				}
				seen[b.hero.GUID] = true
				if b.skin.Theme == 0 {
					t.Errorf("%s: Story filler %s did not get its forced Story skin", tc.name, b.hero.Name)
				}
				if d := flat(b.mover.Position, p.mover.Position); d > 30 {
					t.Errorf("%s: filler %s spawned %.1f m from human (bot=%v, human=%v)", tc.name, b.hero.Name, d, b.mover.Position, p.mover.Position)
				}
				if dy := math.Abs(b.mover.Position[1] - p.mover.Position[1]); dy > 10 {
					t.Errorf("%s: filler %s height %.1f differs from human %.1f", tc.name, b.hero.Name, b.mover.Position[1], p.mover.Position[1])
				}
			}
			for _, h := range tc.roster {
				if !seen[h] {
					t.Errorf("%s: Story hero %X is missing from the filled team", tc.name, h)
				}
			}
		})
	}
}

// Catches: 4-player All Heroes and Challenge missions spawning unbalanced role mixes (e.g. 3 Tanks / 0 Supports) when
// catalog.GameMap.Roles is empty, failing to prioritize a Support healer for larger human parties, picking heroes banned by a
// challenge ruleset (e.g. Blood Moon Rising, Surgical Strike), or missing a challenge card from the Archives host registry.
func TestArchivesFillAllHeroesAndChallengesBalanceRoles(t *testing.T) {
	t.Parallel()
	const (
		cardStormRisingAllHeroesNormal = 0x063000000000008E
		cardBloodMoonRising            = 0x0630000000000111
		cardStormRaging                = 0x063000000000011B
		cardThunderstorm               = 0x06300000000001AB
	)
	cards := []struct {
		name      string
		mapGUID   uint64
		modeGUID  uint64
		card      uint64
		picks     []uint64
		wantRoles map[string]int
		noSupport bool
	}{
		{
			name:      "Retribution All Heroes solo Damage",
			mapGUID:   guidname.MapRialtoArchives,
			modeGUID:  guidname.ModeRetribution,
			card:      guidname.CardRetributionAllHeroesNormal,
			picks:     []uint64{guidname.HeroSoldier76},
			wantRoles: map[string]int{"Tank": 1, "Damage": 2, "Support": 1},
		},
		{
			name:      "Retribution Challenge Surgical Strike solo Tank",
			mapGUID:   guidname.MapRialtoArchives,
			modeGUID:  guidname.ModeRetribution,
			card:      guidname.CardSurgicalStrike,
			picks:     []uint64{guidname.HeroOrisa},
			wantRoles: map[string]int{"Tank": 1, "Damage": 2, "Support": 1},
		},
		{
			name:      "Retribution Challenge Close Quarters solo Damage",
			mapGUID:   guidname.MapRialtoArchives,
			modeGUID:  guidname.ModeRetribution,
			card:      guidname.CardCloseQuarters,
			picks:     []uint64{guidname.HeroReaper},
			wantRoles: map[string]int{"Tank": 1, "Damage": 2, "Support": 1},
		},
		{
			name:      "Retribution Challenge Sympathy Gains solo Support",
			mapGUID:   guidname.MapRialtoArchives,
			modeGUID:  guidname.ModeRetribution,
			card:      guidname.CardSympathyGains,
			picks:     []uint64{guidname.HeroMercy},
			wantRoles: map[string]int{"Tank": 1, "Damage": 2, "Support": 1},
		},
		{
			name:      "Uprising All Heroes solo Support",
			mapGUID:   guidname.MapKingsRowArchives,
			modeGUID:  guidname.ModeUprisingAllHeroes,
			card:      guidname.CardUprisingAllHeroesNormal,
			picks:     []uint64{guidname.HeroMercy},
			wantRoles: map[string]int{"Tank": 1, "Damage": 2, "Support": 1},
		},
		{
			name:      "Uprising Challenge Glass Cannon duo Tank",
			mapGUID:   guidname.MapKingsRowArchives,
			modeGUID:  guidname.ModeUprisingAllHeroes,
			card:      guidname.CardGlassCannon,
			picks:     []uint64{guidname.HeroReinhardt, guidname.HeroWinston},
			wantRoles: map[string]int{"Tank": 2, "Damage": 1, "Support": 1},
		},
		{
			name:      "Uprising Challenge Molten Cores solo Damage",
			mapGUID:   guidname.MapKingsRowArchives,
			modeGUID:  guidname.ModeUprisingAllHeroes,
			card:      guidname.CardMoltenCores,
			picks:     []uint64{guidname.HeroSoldier76},
			wantRoles: map[string]int{"Tank": 1, "Damage": 2, "Support": 1},
		},
		{
			name:      "Uprising Challenge Bulletproof Barriers solo Support",
			mapGUID:   guidname.MapKingsRowArchives,
			modeGUID:  guidname.ModeUprisingAllHeroes,
			card:      guidname.CardBulletproofBarriers,
			picks:     []uint64{guidname.HeroMercy},
			wantRoles: map[string]int{"Tank": 1, "Damage": 2, "Support": 1},
		},
		{
			name:      "Storm Rising All Heroes trio Damage gets Support",
			mapGUID:   guidname.MapHavanaStormRising,
			modeGUID:  guidname.ModeStormRising,
			card:      cardStormRisingAllHeroesNormal,
			picks:     []uint64{guidname.HeroSoldier76, guidname.HeroReaper, guidname.HeroGenji},
			wantRoles: map[string]int{"Tank": 0, "Damage": 3, "Support": 1},
		},
		{
			name:      "Storm Rising Challenge Blood Moon Rising solo Damage",
			mapGUID:   guidname.MapHavanaStormRising,
			modeGUID:  guidname.ModeStormRising,
			card:      cardBloodMoonRising,
			picks:     []uint64{guidname.HeroSoldier76},
			noSupport: true,
		},
		{
			name:      "Storm Rising Challenge Blood Moon Rising duo Damage",
			mapGUID:   guidname.MapHavanaStormRising,
			modeGUID:  guidname.ModeStormRising,
			card:      cardBloodMoonRising,
			picks:     []uint64{guidname.HeroSoldier76, guidname.HeroReaper},
			noSupport: true,
		},
		{
			name:      "Storm Rising Challenge Storm Raging solo Damage",
			mapGUID:   guidname.MapHavanaStormRising,
			modeGUID:  guidname.ModeStormRising,
			card:      cardStormRaging,
			picks:     []uint64{guidname.HeroTracer},
			wantRoles: map[string]int{"Tank": 1, "Damage": 2, "Support": 1},
		},
		{
			name:      "Storm Rising Challenge Thunderstorm solo Tank",
			mapGUID:   guidname.MapHavanaStormRising,
			modeGUID:  guidname.ModeStormRising,
			card:      cardThunderstorm,
			picks:     []uint64{guidname.HeroWinston},
			wantRoles: map[string]int{"Tank": 1, "Damage": 2, "Support": 1},
		},
		{
			name:      "Retribution All Heroes full 4-human party spawns 0 bots",
			mapGUID:   guidname.MapRialtoArchives,
			modeGUID:  guidname.ModeRetribution,
			card:      guidname.CardRetributionAllHeroesNormal,
			picks:     []uint64{guidname.HeroReinhardt, guidname.HeroSoldier76, guidname.HeroReaper, guidname.HeroMercy},
			wantRoles: map[string]int{"Tank": 1, "Damage": 2, "Support": 1},
		},
	}
	for _, tc := range cards {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			a, players := archivesFillBench(t, tc.mapGUID, tc.modeGUID, tc.card, len(tc.picks), false)
			if tc.card == cardBloodMoonRising {
				if roster := a.m.missionRoster(0); roster != nil {
					t.Fatalf("Blood Moon Rising missionRoster(0) = %v, want nil", roster)
				}
				// Even if a future NotSpecific/All card falls back to Default (AllHeroes=false), missionRoster must not shrink to Story.
				saved := a.m.waves.mission.AllHeroes
				a.m.waves.mission.AllHeroes = false
				roster := a.m.missionRoster(0)
				a.m.waves.mission.AllHeroes = saved
				if roster != nil {
					t.Fatalf("NotSpecific team rule with AllHeroes=false fell back to Story roster %v", roster)
				}
			}
			a.archivesToPlay(players, tc.picks...)

			wantBots := 4 - len(tc.picks)
			bots := botsOf(a.m, 0)
			if len(bots) != wantBots {
				t.Fatalf("%s: got %d fillers, want %d", tc.name, len(bots), wantBots)
			}
			roles := map[string]int{}
			seen := map[uint64]bool{}
			for _, member := range append(slices.Clone(players), bots...) {
				if !a.m.fillHeroAllowed(0, member.hero.GUID) {
					t.Errorf("%s: member %s (%s, %X) is disallowed by card %X ruleset", tc.name, member.name, member.hero.Name, member.hero.GUID, tc.card)
				}
				if seen[member.hero.GUID] {
					t.Errorf("%s: duplicate hero %s", tc.name, member.hero.Name)
				}
				seen[member.hero.GUID] = true
				roles[member.hero.Role]++
			}
			if tc.noSupport && roles["Support"] != 0 {
				t.Errorf("%s: picked %d Support heroes despite Support ban (roles=%v)", tc.name, roles["Support"], roles)
			}
			for role, want := range tc.wantRoles {
				if roles[role] != want {
					t.Errorf("%s: team roles %v, want %v", tc.name, roles, tc.wantRoles)
					break
				}
			}
		})
	}
}

// Catches: a filler bot blocking a human from picking a Story hero (storyHeldBy), a Story filler failing to yield when a human
// takes its hero during play (balanceFillers skipped bots outside spawn rooms or with empty maps.Roles, or Retribution's 0-Tank
// Story roster failed the role match), or human backfill (makeRoom) failing to remove a filler bot.
func TestArchivesFillStoryYieldAndHumanBackfill(t *testing.T) {
	t.Parallel()
	a, players := archivesFillBench(t, guidname.MapRialtoArchives, guidname.ModeRetribution, guidname.CardRetributionStoryNormal, 1, false)
	p := players[0]
	a.archivesToPlay(players, guidname.HeroReaper)
	a.live(4, p) // past 0x100B's 3 s living-list delay

	if len(botsOf(a.m, 0)) != 3 {
		t.Fatalf("got %d fillers, want 3", len(botsOf(a.m, 0)))
	}
	if free := a.m.FreePlaces(); !slices.Equal(free, []int{3, 0}) {
		t.Fatalf("FreePlaces = %v, want [3 0]", free)
	}

	// Fillers must never block a human from picking a Story hero held by a filler (here Moira, the sole Support on Retribution Story).
	if a.m.storyTaken(p, guidname.HeroMoira) {
		t.Fatal("a filler bot blocked the human from picking Moira on Retribution Story")
	}

	// Down the human, have them pick Moira (currently played by a filler), and revive: the Moira filler must yield to Reaper.
	if !a.m.combat.Kill(p, nil) {
		t.Fatal("could not down the human")
	}
	a.live(0.5, p)
	a.pick(p, guidname.HeroMoira)
	if !p.picked.IsSet() || p.picked.Get() != guidname.HeroMoira {
		t.Fatalf("human's downed pick of Moira was refused: picked=%v (%X)", p.picked.IsSet(), p.picked.Get())
	}
	f := p.feet()
	helper := botsOf(a.m, 0)[0]
	for end := a.now + 15; a.now < end && a.m.combat.IsDead(p) && !a.m.over(); {
		helper.mover.Relocate([3]float64{f[0] + 1, f[1], f[2]})
		helper.mover.Velocity = [3]float64{}
		a.live(0.1, p)
	}
	if a.m.combat.IsDead(p) {
		t.Fatalf("human was not revived (over=%v)", a.m.over())
	}
	if p.hero.GUID != guidname.HeroMoira {
		t.Fatalf("revived human plays %s, want Moira", p.hero.Name)
	}

	assertDistinctStoryTeam := func(label string, wantHumans, wantBots int) {
		t.Helper()
		bots := botsOf(a.m, 0)
		if len(bots) != wantBots {
			t.Fatalf("%s: got %d fillers, want %d", label, len(bots), wantBots)
		}
		seen := map[uint64]bool{}
		humans := 0
		for _, o := range a.m.players {
			if o.gone || o.team != 0 || !o.hasBody {
				continue
			}
			if o.bot == nil {
				humans++
			} else if o.name != o.hero.Name {
				t.Errorf("%s: filler %s kept stale name %q", label, o.hero.Name, o.name)
			}
			if !a.m.heroAllowed(0, o.hero.GUID) {
				t.Errorf("%s: %s plays disallowed hero %s", label, o.name, o.hero.Name)
			}
			if seen[o.hero.GUID] {
				t.Errorf("%s: duplicate Story hero %s", label, o.hero.Name)
			}
			seen[o.hero.GUID] = true
		}
		if humans != wantHumans || len(seen) != 4 {
			t.Errorf("%s: %d humans, %d distinct Story heroes (want %d humans, 4 heroes)", label, humans, len(seen), wantHumans)
		}
	}
	assertDistinctStoryTeam("after downed Moira pick and revive", 1, 3)

	// Human backfill (fill_running): joining a second human removes a filler via makeRoom, and if the newcomer spawns on a
	// remaining filler's Story hero, that filler yields cleanly and its non-body deployables (STUPetComponent) are destroyed.
	yielding := botsOf(a.m, 0)[0]
	remainingHero := yielding.hero.GUID
	q := a.join(2, "B", 0)
	if len(botsOf(a.m, 0)) != 2 {
		t.Fatalf("after 2nd human joined: got %d fillers, want 2", len(botsOf(a.m, 0)))
	}
	if free := a.m.FreePlaces(); !slices.Equal(free, []int{2, 0}) {
		t.Fatalf("FreePlaces after 2nd human = %v, want [2 0]", free)
	}
	if !yielding.gone {
		petID, made := a.m.made.MakeEntity(nodes.Making{Maker: yielding.body, PetMaster: yielding.entity, Definition: 0x04000000000028B7})
		if !made {
			t.Fatal("failed to make deployable pet for yielding filler")
		}
		if pets, ok := a.m.petsOf(yielding.entity); !ok || !slices.Contains(pets, petID) {
			t.Fatalf("expected pet %08X owned by yielding filler, got %v (%v)", petID, pets, ok)
		}
	}
	q.picked.Set(remainingHero)
	a.spawn(q)
	a.run(0.5)
	if !q.hasBody || q.hero.GUID != remainingHero {
		t.Fatalf("backfilled human has body=%v hero=%X, want %X", q.hasBody, q.hero.GUID, remainingHero)
	}
	if !yielding.gone {
		if pets, ok := a.m.petsOf(yielding.entity); ok && len(pets) != 0 {
			t.Errorf("yielding filler kept orphaned deployable pets %v after mid-mission hero swap", pets)
		}
	}
	assertDistinctStoryTeam("after 2nd human backfill taking a filler's hero", 2, 2)

	// Third and fourth humans remove the remaining fillers.
	r := a.join(3, "C", 0)
	a.spawn(r)
	s := a.join(4, "D", 0)
	a.spawn(s)
	a.run(0.5)
	if len(botsOf(a.m, 0)) != 0 {
		t.Fatalf("with 4 humans, %d fillers still remain", len(botsOf(a.m, 0)))
	}
	if free := a.m.FreePlaces(); !slices.Equal(free, []int{0, 0}) {
		t.Fatalf("FreePlaces with 4 humans = %v, want [0 0]", free)
	}
}

// Catches: roamOf returning an empty roam (leaving Support or idle PvE fillers frozen at spawn) when p.bot.owner == nil, or
// PvE fillers failing to target downed humans, PvE made units, or Retribution's dropship.
func TestArchivesFillRoamOfHandlesOwnerlessPvEFillers(t *testing.T) {
	t.Parallel()
	a, players := archivesFillBench(t, guidname.MapRialtoArchives, guidname.ModeRetribution, guidname.CardRetributionStoryNormal, 1, false)
	p := players[0]
	a.archivesToPlay(players, guidname.HeroReaper)
	a.run(4)

	var support, dps *Player
	for _, b := range botsOf(a.m, 0) {
		if b.hero.Role == "Support" {
			support = b
		} else {
			dps = b
		}
	}
	if support == nil || dps == nil {
		t.Fatalf("expected both Support and Damage fillers, got support=%v dps=%v", support != nil, dps != nil)
	}

	// Idle (no enemies, nobody hurt): owner == nil falls back to the nearest living human teammate.
	far := [3]float64{p.mover.Position[0] + 25, p.mover.Position[1], p.mover.Position[2]}
	p.mover.Relocate(far)
	for _, b := range []*Player{support, dps} {
		r := a.m.roamOf(b)
		if !r.ok || flat(r.at, far) > 0.1 {
			t.Errorf("idle %s roam = %+v, want human at %v", b.hero.Name, r, far)
		}
	}

	// A living PvE unit appears: non-Support filler targets the foe while Support stays with the healthy human.
	foeSpot := [3]float64{far[0] + 15, far[1], far[2]}
	u := a.stormMake(guidname.HeroTrooper, foeSpot, far)
	if u == nil {
		t.Fatal("failed to make Trooper unit")
	}
	a.run(0.2)
	uPos := [3]float64{u.Position.X, u.Position.Y, u.Position.Z}
	if r := a.m.roamOf(dps); !r.ok || flat(r.at, uPos) > 1 {
		t.Errorf("DPS filler roam = %+v, want Trooper at %v", r, uPos)
	}

	// Downed human takes highest priority (first=true) for every PvE filler.
	if !a.m.combat.Kill(p, nil) {
		t.Fatal("could not down human")
	}
	a.run(0.2)
	for _, b := range []*Player{support, dps} {
		r := a.m.roamOf(b)
		if !r.ok || !r.first || flat(r.at, p.mover.Position) > 0.1 {
			t.Errorf("downed-human roam for %s = %+v, want first=true at %v", b.hero.Name, r, p.mover.Position)
		}
	}
}

// Catches: ownerless PvE fillers failing to shoot/damage made PvE enemies or failing to target Retribution's dropship and
// respawn at archives.Extraction when dead during PhaseDropship (runs without requiring map collision files).
func TestArchivesFillFightAndDropshipRoutingWithoutCollision(t *testing.T) {
	t.Parallel()
	a, players := archivesFillBench(t, guidname.MapRialtoArchives, guidname.ModeRetribution, guidname.CardRetributionStoryNormal, 1, false)
	p := players[0]
	a.archivesToPlay(players, guidname.HeroMoira)
	a.live(4, p)

	bots := botsOf(a.m, 0)
	if len(bots) != 3 {
		t.Fatalf("got %d fillers, want 3", len(bots))
	}

	// Place a Talon Trooper in clear sight of the fillers: they must engage and deal damage.
	base := p.mover.Position
	for i, b := range bots {
		b.mover.Relocate([3]float64{base[0] + float64(i)*1.5, base[1], base[2]})
	}
	u := a.stormMake(guidname.HeroTrooper, [3]float64{base[0], base[1], base[2] + 10}, base)
	if u == nil {
		t.Fatal("failed to spawn Trooper")
	}
	for end := a.now + 8; a.now < end && !u.Died(); {
		a.combatHeal(p)
		for _, b := range bots {
			if !a.m.combat.IsDead(b) {
				a.combatHeal(b)
			}
		}
		a.live(0.1, p)
	}
	dealt := 0.0
	for _, b := range bots {
		dealt += b.Stats().Value(guidname.StatAllDamage)
	}
	if dealt == 0 && !u.Died() {
		t.Fatalf("PvE fillers dealt no damage to a visible Trooper 10 m away (died=%v)", u.Died())
	}

	// Dropship phase: roamOf routes every living filler to the extraction terrace, and shipRespawnPoint places a dead filler there.
	a.jumpToPhase(archives.PhaseDropship)
	for _, b := range bots {
		r := a.m.roamOf(b)
		if !r.ok || !r.first || flat(r.at, extractionStand) > 0.5 {
			t.Errorf("dropship roam for %s = %+v, want first=true at extractionStand %v", b.hero.Name, r, extractionStand)
		}
	}
	dead := bots[0]
	dead.spawn.position = [3]float64{-133, 3.8, -103}
	a.m.shipRespawnPoint(dead)
	if flat(dead.spawn.position, extractionStand) > 0.1 || flat(dead.spawn.position, archives.Extraction) > 1.5 {
		t.Errorf("shipRespawnPoint left filler spawn at %v, want extractionStand %v", dead.spawn.position, extractionStand)
	}
}

// Catches: Retribution PhaseHold respawning dead fillers behind the shut rotunda doors (softlocking the subsequent dropship),
// mid-mission PvE deaths respawning fillers 170-260 m back in the start room instead of beside the living human, or respawning
// onto an unsafe kill-volume spot.
func TestArchivesFillRespawnPointsAvoidShutDoorsAndStartRoom(t *testing.T) {
	t.Parallel()
	a, players := archivesFillBench(t, guidname.MapRialtoArchives, guidname.ModeRetribution, guidname.CardRetributionStoryNormal, 1, false)
	p := players[0]
	a.archivesToPlay(players, guidname.HeroReaper)
	a.live(4, p)

	dead := botsOf(a.m, 0)[0]
	startSpot := [3]float64{-133, 3.8, -103}

	// PhaseHold: doors behind the rotunda are shut, so dead bots respawn at archives.Rendezvous on the extraction plaza.
	a.jumpToPhase(archives.PhaseHold)
	dead.spawn.position = startSpot
	a.m.shipRespawnPoint(dead)
	if flat(dead.spawn.position, archives.Rendezvous) > 0.1 {
		t.Errorf("PhaseHold respawn = %v, want Rendezvous %v", dead.spawn.position, archives.Rendezvous)
	}

	// PhaseDropship: dead bots respawn on the extraction terrace beside the escape ship.
	a.jumpToPhase(archives.PhaseDropship)
	dead.spawn.position = startSpot
	a.m.shipRespawnPoint(dead)
	if flat(dead.spawn.position, extractionStand) > 0.1 || flat(dead.spawn.position, archives.Extraction) > 1.5 {
		t.Errorf("PhaseDropship respawn = %v, want extractionStand %v", dead.spawn.position, extractionStand)
	}

	// Mid-mission (PhaseRendezvous): a dead filler respawns beside the living human on safe ground, not 200 m back at start.
	a.jumpToPhase(archives.PhaseRendezvous)
	midMap := [3]float64{130, 0.5, -20}
	p.mover.Relocate(midMap)
	dead.spawn.position = startSpot
	a.m.shipRespawnPoint(dead)
	if flat(dead.spawn.position, midMap) > 0.1 {
		t.Errorf("PhaseRendezvous mid-mission respawn = %v, want human spot %v", dead.spawn.position, midMap)
	}

	// Unsafe human spot (inside Rialto's canal kill volume below -3.91): filler falls back to its safe spawn point instead.
	p.mover.Relocate([3]float64{midMap[0], -20, midMap[2]})
	dead.spawn.position = startSpot
	a.m.shipRespawnPoint(dead)
	if flat(dead.spawn.position, startSpot) > 0.1 {
		t.Errorf("unsafe kill-volume human moved filler respawn to %v, want fallback %v", dead.spawn.position, startSpot)
	}

	// Non-Retribution PvE (Storm Rising): mid-mission filler also respawns near the living human teammate.
	sr, srPlayers := archivesFillBench(t, guidname.MapHavanaStormRising, guidname.ModeStormRising, guidname.CardStormRisingStoryNormal, 1, false)
	srHuman := srPlayers[0]
	sr.archivesToPlay(srPlayers, guidname.HeroWinston)
	srDead := botsOf(sr.m, 0)[0]
	srAhead := [3]float64{srHuman.mover.Position[0] + 100, srHuman.mover.Position[1], srHuman.mover.Position[2]}
	srHuman.mover.Relocate(srAhead)
	srDead.spawn.position = [3]float64{0, 0, 0}
	sr.m.shipRespawnPoint(srDead)
	if flat(srDead.spawn.position, srAhead) > 0.1 {
		t.Errorf("Storm Rising mid-mission respawn = %v, want human spot %v", srDead.spawn.position, srAhead)
	}
}

// Catches: Mercy Guardian-Angeling out of the landed dropship cabin to a hurt teammate outside during PhaseDropship, or Ana
// wasting Nano Boost during PhaseDropship, while verifying stationary healing still works.
func TestArchivesFillDropshipBlocksGuardianAngelAndNanoBoost(t *testing.T) {
	t.Parallel()
	a, players := archivesFillBench(t, guidname.MapRialtoArchives, guidname.ModeRetribution, guidname.CardRetributionAllHeroesNormal, 1, false)
	p := players[0]
	a.archivesToPlay(players, guidname.HeroSoldier76)
	a.live(4, p)

	bots := botsOf(a.m, 0)
	if len(bots) < 2 {
		t.Fatalf("got %d fillers, want at least 2", len(bots))
	}
	mercy, ana := bots[0], bots[1]
	mercyHero, ok := a.m.deps.Heroes.Get(guidname.HeroMercy)
	if !ok {
		t.Fatal("missing Mercy hero")
	}
	anaHero, ok := a.m.deps.Heroes.Get(guidname.HeroAna)
	if !ok {
		t.Fatal("missing Ana hero")
	}
	a.m.switchHero(mercy, mercyHero)
	a.m.switchHero(ana, anaHero)
	a.m.botScript(mercy)
	a.m.botScript(ana)

	// Place Mercy and Ana in the dropship cabin, and a hurt teammate 15 m away in clear sight (inside Guardian Angel's 9-28 m range).
	cabin := archives.Cabin
	outside := [3]float64{cabin[0] - 15, cabin[1], cabin[2]}
	mercy.mover.Relocate(cabin)
	ana.mover.Relocate([3]float64{cabin[0], cabin[1], cabin[2] + 1})
	p.mover.Relocate(outside)
	if len(bots) > 2 {
		bots[2].mover.Relocate([3]float64{cabin[0] + 1, cabin[1], cabin[2]})
	}
	foe := a.stormMake(guidname.HeroTrooper, [3]float64{outside[0] - 5, outside[1], outside[2]}, outside)
	if foe == nil {
		t.Fatal("failed to spawn Trooper")
	}

	// Hurt p to 70% HP (low enough for lowestAlly / Mercy GA / Ana Nano, above Ana's 55% nade threshold so Nano is tried first).
	pv := a.m.combat.VitalsOf(p)
	if pv == nil {
		t.Fatal("human has no vitals")
	}
	setHurt := func() {
		a.combatHeal(p)
		pv.Damage(0.3 * pv.MostTotal())
		ana.bodyScript.SetUltCharge(ana.bodyScript.UltCost())
		ana.bot.brain.target = foe.ID
		a.m.senses[0] = teamSense{next: a.m.tick + 100, fight: true, advantage: 1}
		mercy.mover.Yaw, mercy.mover.Pitch = yawToward(mercy.mover.Position, outside), 0
		ana.mover.Yaw, ana.mover.Pitch = yawToward(ana.mover.Position, outside), 0
		mercy.bot.mind, ana.bot.mind = nil, nil
	}

	stepTactics := func(bot *Player) (buttons int, tried string) {
		var c commands.Command
		for dt := range 25 {
			c.Buttons = 0
			a.m.runTactics(bot, &c, a.m.tick+dt)
			bot.mover.Yaw, bot.mover.Pitch = c.Yaw, c.Pitch
			buttons |= c.Buttons
			if name := a.m.mindOf(bot).tried.name; name != "" && tried == "" {
				tried = name
			}
		}
		return buttons, tried
	}

	// Positive control in PhaseHold: Mercy triggers Guardian Angel and Ana triggers Nano Boost under this exact setup.
	a.jumpToPhase(archives.PhaseHold)
	setHurt()
	mercyBtns, mercyTried := stepTactics(mercy)
	anaBtns, anaTried := stepTactics(ana)
	if mercyBtns&abilityOne == 0 || mercyTried != "guardian angel" {
		t.Fatalf("control check in PhaseHold: Mercy buttons=%#x tried=%q, want Ability1 / guardian angel", mercyBtns, mercyTried)
	}
	if anaBtns&ultimateButton == 0 || anaTried != "nano" {
		t.Fatalf("control check in PhaseHold: Ana buttons=%#x tried=%q, want Ultimate / nano", anaBtns, anaTried)
	}

	// During PhaseDropship: Guardian Angel and Nano Boost are strictly blocked, while stationary heal still fires.
	a.jumpToPhase(archives.PhaseDropship)
	setHurt()
	mercyBtns, mercyTried = stepTactics(mercy)
	anaBtns, anaTried = stepTactics(ana)
	if mercyBtns&abilityOne != 0 || mercyTried == "guardian angel" {
		t.Errorf("PhaseDropship: Mercy pressed Guardian Angel out of the dropship (buttons=%#x, tried=%q)", mercyBtns, mercyTried)
	}
	if anaBtns&ultimateButton != 0 || anaTried == "nano" {
		t.Errorf("PhaseDropship: Ana wasted Nano Boost (buttons=%#x, tried=%q)", anaBtns, anaTried)
	}
	if anaBtns&commands.Fire == 0 || anaTried != "heal" {
		t.Errorf("PhaseDropship: Ana stationary heal did not run (buttons=%#x, tried=%q)", anaBtns, anaTried)
	}
}

// Catches: PvE fillers on Retribution failing to fight Talon units, failing to revive a downed human, or softlocking the
// dropship extraction (either by failing to board or by respawning behind the shut doors).
func TestArchivesFillRetributionFightsRevivesAndBoardsDropship(t *testing.T) {
	if testing.Short() {
		t.Skip("reads the map's collision")
	}
	inlineOffTick = true // way searches answer on the tick that asked: deterministic under parallel test load
	t.Cleanup(func() { inlineOffTick = false })
	a, players := archivesFillBench(t, guidname.MapRialtoArchives, guidname.ModeRetribution, guidname.CardRetributionAllHeroesNormal, 1, true)
	p := players[0]
	a.archivesToPlay(players, guidname.HeroSoldier76)
	bots := botsOf(a.m, 0)
	if len(bots) != 3 {
		t.Fatalf("got %d fillers, want 3", len(bots))
	}
	for _, b := range bots {
		t.Logf("spawned %s (%s) at %.1f, %.1f m from human %.1f", b.hero.Name, b.hero.Role, b.mover.Position, flat(b.mover.Position, p.mover.Position), p.mover.Position)
	}
	a.placeBreach(p)
	p.mover.Relocate(p.mover.Position)
	t.Logf("after placeBreach: stage=%d phase=%d control=%v units=%d", a.m.stage(), a.m.objectivePhase(a.m.waves), a.m.controlReleased(), livingUnits(a))

	// Fight: fillers engage Talon waves and roam beyond the bodyguard leash.
	far := 0.0
	for end := a.now + 60; a.now < end && !a.m.over(); {
		a.combatHeal(p)
		a.live(0.25, p)
		for _, b := range bots {
			if b.hasBody && !a.m.combat.IsDead(b) {
				far = max(far, flat(b.mover.Position, p.mover.Position))
			}
		}
	}
	dealt := 0.0
	for _, b := range bots {
		d := b.Stats().Value(guidname.StatAllDamage)
		dealt += d
		t.Logf("after 60 s: %s (%s) damage=%.0f blows=%v dead=%v at=%.1f (%.1f m from human)", b.hero.Name, b.hero.Role, d, b.Stats().Value(guidname.StatFinalBlows), a.m.combat.IsDead(b), b.mover.Position, flat(b.mover.Position, p.mover.Position))
	}
	t.Logf("after 60 s: total=%.0f far=%.1f phase=%d control=%v units=%d", dealt, far, a.m.objectivePhase(a.m.waves), a.m.controlReleased(), livingUnits(a))
	if dealt == 0 {
		t.Fatal("PvE fillers dealt no damage in 60 s of Retribution")
	}
	if far <= chargeLeash {
		t.Errorf("PvE fillers stayed within %.1f m of the human", far)
	}

	// Revive: when the human is downed, the fillers keep the mission alive and walk over to revive them.
	a.m.combat.Kill(p, nil)
	for end := a.now + 30; a.now < end && a.m.combat.IsDead(p) && !a.m.over(); {
		for _, b := range bots {
			if !a.m.combat.IsDead(b) {
				a.combatHeal(b)
			}
		}
		a.live(0.1, p)
	}
	if a.m.combat.IsDead(p) {
		t.Fatalf("no filler revived the downed human in 30 s (over=%v)", a.m.over())
	}

	// PhaseHold & airborne-human respawn checks with real map collision: PhaseHold puts dead fillers on the extraction plaza
	// (past the shut rotunda doors), and pveAllyRespawnSpot rejects an airborne human with no ground within botDrop.
	a.jumpToPhase(archives.PhaseHold)
	bots[0].spawn.position = [3]float64{-133, 3.8, -103}
	a.m.shipRespawnPoint(bots[0])
	if flat(bots[0].spawn.position, archives.Rendezvous) > 0.1 || !a.m.missionGround(bots[0].spawn.position) {
		t.Errorf("PhaseHold collision respawn = %v (missionGround=%v), want Rendezvous %v", bots[0].spawn.position, a.m.missionGround(bots[0].spawn.position), archives.Rendezvous)
	}
	savedHumanPos := p.mover.Position
	p.mover.Relocate([3]float64{archives.Rendezvous[0], archives.Rendezvous[1] + 15, archives.Rendezvous[2]})
	if spot, ok := a.m.pveAllyRespawnSpot(bots[0]); ok {
		t.Errorf("pveAllyRespawnSpot accepted airborne human 15 m above ground: %v", spot)
	}
	p.mover.Relocate(savedHumanPos)

	// Dropship extraction: one dead filler respawns at archives.Extraction (shipRespawnPoint) and all fillers board the cabin.
	a.jumpToPhase(archives.PhaseDropship)
	street := [3]float64{185, -1.2, -20}
	a.m.combat.Kill(bots[0], nil)
	for i, b := range bots[1:] {
		b.mover.Relocate([3]float64{street[0], street[1], street[2] + float64(2*i)})
		b.bot.drive = nil
	}
	a.stormMake(guidname.HeroTrooper, [3]float64{180, -1.2, -20}, street)
	for end := a.now + 60; a.now < end && !a.m.over(); {
		if !a.m.shipDown() {
			p.mover.Relocate(archives.Extraction)
		} else if flat(p.mover.Position, archives.Cabin) > 2 {
			p.mover.Relocate([3]float64{archives.Cabin[0], archives.Cabin[1] - 1, archives.Cabin[2]})
		}
		for _, b := range append([]*Player{p}, bots...) {
			if !a.m.combat.IsDead(b) {
				a.combatHeal(b)
			}
		}
		a.live(0.25, p)
	}
	if team, named := a.m.wonBy(); !a.m.over() || !named || team != 0 {
		t.Errorf("60 s after dropship phase: over=%v wonBy=%d (%v)", a.m.over(), team, named)
		for _, b := range bots {
			t.Errorf("filler %s at %.1f, %.1f m from cabin", b.hero.Name, b.mover.Position, flat(b.mover.Position, archives.Cabin))
		}
	}
	// Fillers stay inside the cabin while the dropship flies away.
	for end := a.now + 3; a.now < end; {
		a.live(0.1, p)
		for _, b := range bots {
			if !a.m.flown(b.mover.Parent()) {
				t.Fatalf("filler %s left the flying dropship: at %.1f parent=%X dead=%v air=%v", b.hero.Name, b.mover.Position, b.mover.Parent(), a.m.combat.IsDead(b), b.mover.Airborne())
			}
		}
	}
}

// Catches: Storm Rising fillers spawning on tick 1 before 0x197B writes spawn tags or before collision loads, dropping under
// the map or standing 170-200 m away from the garage.
func TestArchivesFillStormRisingSpawnsOnSolidGroundInGarage(t *testing.T) {
	if testing.Short() {
		t.Skip("reads the map's collision")
	}
	a, players := archivesFillBench(t, guidname.MapHavanaStormRising, guidname.ModeStormRising, guidname.CardStormRisingStoryNormal, 1, true)
	p := players[0]
	a.archivesToPlay(players, guidname.HeroWinston)

	bots := botsOf(a.m, 0)
	if len(bots) != 3 {
		t.Fatalf("got %d fillers on Storm Rising, want 3", len(bots))
	}
	for _, b := range bots {
		if d := flat(b.mover.Position, p.mover.Position); d > 30 {
			t.Errorf("Storm Rising filler %s spawned %.1f m from human (bot=%v, human=%v)", b.hero.Name, d, b.mover.Position, p.mover.Position)
		}
	}
	a.live(5, p)
	for _, b := range bots {
		t.Logf("Storm Rising filler %s at %.1f (%.1f m from human %.1f)", b.hero.Name, b.mover.Position, flat(b.mover.Position, p.mover.Position), p.mover.Position)
		if b.mover.Position[1] < -20 {
			t.Errorf("Storm Rising filler %s fell under the map to y=%.1f", b.hero.Name, b.mover.Position[1])
		}
	}
}

// Catches: Uprising Story fillers failing to spawn on solid ground beside the human or failing to match the Uprising Story team.
func TestArchivesFillUprisingSpawnsOnSolidGround(t *testing.T) {
	if testing.Short() {
		t.Skip("reads the map's collision")
	}
	a, players := archivesFillBench(t, guidname.MapKingsRowArchives, guidname.ModeUprising, guidname.CardUprisingStoryNormal, 1, true)
	p := players[0]
	a.archivesToPlay(players, guidname.HeroTracer)

	bots := botsOf(a.m, 0)
	if len(bots) != 3 {
		t.Fatalf("got %d fillers on Uprising, want 3", len(bots))
	}
	for _, b := range bots {
		if d := flat(b.mover.Position, p.mover.Position); d > 30 {
			t.Errorf("Uprising filler %s spawned %.1f m from human (bot=%v, human=%v)", b.hero.Name, d, b.mover.Position, p.mover.Position)
		}
	}
	a.live(5, p)
	for _, b := range bots {
		t.Logf("Uprising filler %s at %.1f (%.1f m from human %.1f)", b.hero.Name, b.mover.Position, flat(b.mover.Position, p.mover.Position), p.mover.Position)
		if b.mover.Position[1] < -20 {
			t.Errorf("Uprising filler %s fell under the map to y=%.1f", b.hero.Name, b.mover.Position[1])
		}
	}
}

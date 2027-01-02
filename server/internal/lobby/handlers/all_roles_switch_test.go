// SPDX-FileCopyrightText: Copyright (C) 2026 OpenWatch Team
// SPDX-License-Identifier: LicenseRef-OpenWatch-Snapshot-1.0

package handlers_test

import (
	"context"
	"testing"

	"openwatch/internal/game/guidname"
	"openwatch/internal/jamcodec"
	"openwatch/internal/jamgroups"
	"openwatch/internal/lobby/lobbytest"
	"openwatch/internal/lobby/matchmaker"
	"openwatch/internal/testutil"
)

// Catches: OW174_ALL_ROLES not reaching the search (a queue of damage players waits for ever), a group of three damage
// players still refused with it on, or the switch at work while it is off.
func TestAllRolesSwitchFillsAMatchFromDamagePicks(t *testing.T) {
	t.Parallel()
	for _, on := range []bool{true, false} {
		f := newFixture(t, matchmaker.Settings{MinimumPlayers: 6})
		f.mm.AllRoles = func() bool { return on }
		damage := []any{uint64(1)}
		var all []*player
		for _, name := range []string{"Alpha", "Bravo", "Charlie", "Delta", "Echo", "Foxtrot"} {
			p := f.login(name)
			all = append(all, p)
			p.Send(jamgroups.Matchmake, 44100, jamcodec.Message{"+0x78": lobbytest.QueueKey(guidname.CardQuickPlay)})
			p.Expect(jamgroups.QueueWaits, 56200)
			p.Send(jamgroups.Matchmake, 44103, jamcodec.Message{"+0x78": damage})
		}
		if !on {
			testutil.WaitFor(t, "all six searching", func() bool { return len(f.mm.Queued()) == 6 })
			if f.mm.FitsATeam(guidname.CardQuickPlay, [][]int{{1}, {1}, {1}}) {
				t.Error("off: three damage players fit a team")
			}
			continue
		}
		for _, p := range all {
			p.Expect(jamgroups.Queue, 44202)
		}
		lineup, err := f.h.Game.Lineup(context.Background(), matchOf(f, all[0]))
		if err != nil {
			t.Fatal(err)
		}
		roles := map[int]int{}
		for _, e := range lineup {
			roles[e.Role]++
		}
		if len(lineup) != 6 || roles[1] != 2 || roles[2] != 2 || roles[3] != 2 {
			t.Errorf("on: %d players with roles %v, want two of each", len(lineup), roles)
		}
		if !f.mm.FitsATeam(guidname.CardQuickPlay, [][]int{{1}, {1}, {1}}) {
			t.Error("on: three damage players are refused")
		}
	}
}

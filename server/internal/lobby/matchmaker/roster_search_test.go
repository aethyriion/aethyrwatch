// SPDX-FileCopyrightText: Copyright (C) 2026 OpenWatch Team
// SPDX-License-Identifier: LicenseRef-OpenWatch-Snapshot-1.0

package matchmaker

import (
	"math/rand/v2"
	"slices"
	"testing"

	"openwatch/internal/accounts"
)

// queueOf makes a queue of parties from their members' roles; the accounts are numbered from 1 in that order.
func queueOf(parties [][][]int) []*Ticket {
	var out []*Ticket
	id := uint64(1)
	for _, p := range parties {
		t := &Ticket{}
		for _, roles := range p {
			t.Members = append(t.Members, Member{&accounts.Account{ID: id}, roles})
			id++
		}
		out = append(out, t)
	}
	return out
}

func apartFrom(pairs [][2]uint64) Apart {
	x := Apart{}
	for _, p := range pairs {
		x[pairOf(p[0], p[1])] = true
	}
	return x
}

// checkRoster fails unless the teams are full, each role has its slots, parties are whole and avoided players of two parties are apart.
func checkRoster(t *testing.T, r *Roster, size int, slots map[int]int, avoid Apart) {
	t.Helper()
	teamOf, seats := map[*Ticket]int{}, map[*Ticket]int{}
	used := map[uint64]bool{}
	for i, team := range r.Teams {
		roles := map[int]int{}
		for j, s := range team {
			roles[s.Role]++
			if used[s.Account.ID] {
				t.Errorf("account %d plays twice", s.Account.ID)
			}
			used[s.Account.ID] = true
			if at, ok := teamOf[s.Ticket]; ok && at != i {
				t.Error("a party is on two teams")
			}
			teamOf[s.Ticket] = i
			seats[s.Ticket]++
			m := s.Ticket.Members[slices.IndexFunc(s.Ticket.Members, func(m Member) bool { return m.Account == s.Account })]
			if !slices.Contains(m.picks(), s.Role) {
				t.Errorf("account %d plays role %d, not one of its picks %v", s.Account.ID, s.Role, m.picks())
			}
			for _, o := range team[j+1:] {
				if s.Ticket != o.Ticket && avoid.Has(s.Account.ID, o.Account.ID) {
					t.Errorf("accounts %d and %d are on one team", s.Account.ID, o.Account.ID)
				}
			}
		}
		if len(team) != size {
			t.Errorf("team %d has %d players, not %d", i, len(team), size)
		}
		for role, n := range slots {
			if roles[role] != n {
				t.Errorf("team %d has %d of role %d, not %d", i, roles[role], role, n)
			}
		}
	}
	for ticket, n := range seats {
		if n != len(ticket.Members) {
			t.Error("a party was split")
		}
	}
}

// Two competitive queues of 2026-12-30 in which a match was possible and the search ran into its limit first: many damage
// players, few tanks, some groups. In the second, one player is kept apart from two others.
func TestALongDamageQueueStillFindsItsMatch(t *testing.T) {
	slots := map[int]int{1: 2, 2: 2, 3: 2}
	for name, q := range map[string]struct {
		parties [][][]int
		apart   [][2]uint64
	}{
		"30 waiting":                    {[][][]int{{{1}}, {{1}}, {{2}, {1}, {3}}, {{1}}, {{1}}, {{1}}, {{1}, {3}, {1, 2, 3}}, {{1}}, {{1}}, {{1}}, {{3}, {1}}, {{1}}, {{3}}, {{1}}, {{1, 3}}, {{2}}, {{1}}, {{3}}, {{1}}, {{2}, {1}}, {{1}}, {{3}}, {{2}, {1}}}, [][2]uint64{}},
		"27 waiting, two avoided pairs": {[][][]int{{{1}}, {{1}}, {{1}}, {{1, 2, 3}}, {{1}}, {{1, 2, 3}}, {{1}}, {{1, 2, 3}}, {{1, 2, 3}}, {{1}}, {{1}}, {{1}}, {{3}, {1}}, {{1}}, {{1}}, {{1}}, {{1}}, {{2}, {1}}, {{1}}, {{2}, {1}}, {{1}, {3}}, {{1, 3}}, {{2}}}, [][2]uint64{{24, 8}, {24, 26}}},
	} {
		t.Run(name, func(t *testing.T) {
			tickets := queueOf(q.parties)
			avoid := apartFrom(q.apart)
			avoid[pairOf(1, 1<<40)] = true // someone who does not wait
			r := BuildRoster(tickets, Ruleset{TeamSizes: []int{6, 6}}, slots, 0, avoid)
			if r == nil {
				t.Fatal("no match")
			}
			checkRoster(t, r, 6, slots, avoid)
		})
	}
}

// The search that cuts dead ends short finds what the whole search finds, the same players on the same teams.
func TestTheRosterSearchLosesNoMatch(t *testing.T) {
	picks := [][]int{{1}, {1}, {1}, {2}, {3}, {1, 3}, {2, 3}, {1, 2, 3}}
	slots := map[int]int{1: 1, 2: 1, 3: 1}
	found, none, cut := 0, 0, 0
	for seed := range uint64(4000) {
		rng := rand.New(rand.NewPCG(seed, 1))
		var parties [][][]int
		players := 0
		for range 3 + rng.IntN(5) {
			var p [][]int
			for range 1 + rng.IntN(5)/3 {
				p = append(p, picks[rng.IntN(len(picks))])
				players++
			}
			parties = append(parties, p)
		}
		var pairs [][2]uint64
		for range rng.IntN(8) {
			if a, b := 1+rng.Uint64N(uint64(players)), 1+rng.Uint64N(uint64(players)); a != b {
				pairs = append(pairs, [2]uint64{a, b})
			}
		}
		tickets, avoid := queueOf(parties), apartFrom(pairs)
		goal := 6 - rng.IntN(5)/3 // 5: Players to start
		search := func(whole bool) (*filler, bool) {
			f := &filler{tickets: tickets, ruleset: Ruleset{TeamSizes: []int{3, 3}}, capacity: []int{3, 3}, roles: slots, goal: goal, avoid: avoid,
				chosen: make([][]chosenSeat, 2)}
			if !whole {
				f.dead, f.foe, f.kinds = map[string]bool{}, foesOf(tickets, avoid), []int{1, 2, 3}
				f.countLeft()
			}
			return f, f.search(0, 0)
		}
		all, want := search(true)
		if all.steps > searchLimit {
			continue
		}
		short, got := search(false)
		if got != want {
			t.Fatalf("queue %d %v apart %v: goal %d: match %v, the whole search says %v", seed, parties, pairs, goal, got, want)
		}
		if short.steps < all.steps {
			cut++
		}
		if !want {
			none++
			continue
		}
		found++
		for i := range all.chosen {
			if !slices.EqualFunc(all.chosen[i], short.chosen[i], func(a, b chosenSeat) bool { return a.member.Account == b.member.Account }) {
				t.Fatalf("queue %d: not the players of the whole search", seed)
			}
		}
		if goal == 6 {
			checkRoster(t, short.roster(), 3, slots, avoid)
		}
	}
	if found < 500 || none < 500 || cut < 200 {
		t.Errorf("the queues prove too little: %d with a match, %d without, %d cut short", found, none, cut)
	}
	t.Logf("%d with a match, %d without, %d cut short", found, none, cut)
}

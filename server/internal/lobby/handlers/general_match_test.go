// SPDX-FileCopyrightText: Copyright (C) 2026 OpenWatch Team
// SPDX-License-Identifier: LicenseRef-OpenWatch-Snapshot-1.0

package handlers_test

import (
	"slices"
	"testing"

	"openwatch/internal/gamehost"
	"openwatch/internal/jamcodec"
	"openwatch/internal/jamgroups"
	"openwatch/internal/lobby/handlers"
	"openwatch/internal/lobby/lobbytest"
	"openwatch/internal/lobby/matchmaker"
	"openwatch/internal/services"
)

func generalChanges(list []lobbytest.Received) (joined, left int) {
	for id, n := range map[uint32]*int{20402: &joined, 20404: &left} {
		for _, v := range messagesOf(list, jamgroups.ChatIn, id) {
			if jamcodec.UintAt(jamcodec.MessageAt(v, "+0x78"), "+0x10") == services.ChannelGeneral {
				*n++
			}
		}
	}
	return joined, left
}

// General chat goes on in the Practice Range and in a custom game: the client is not taken out, its lines and the menu's
// reach each other, and it is not joined twice at the way back. A queue's match has no General, also after one of these.
func TestGeneralChatInThePracticeRangeAndCustomGames(t *testing.T) {
	for _, where := range []string{"practice", "custom"} {
		f := newFixture(t, matchmaker.Settings{MinimumPlayers: 2})
		f.mm.GeneralStays = func() bool { return true }
		s := f.h.Server
		a, b, c := f.login("Alpha"), f.login("Bravo"), f.login("Charlie")
		general := s.Social.General
		a.Flush()
		if where == "practice" {
			practice(f, a)
		} else {
			createRoom(a, "Room")
			a.Expect(jamgroups.CustomGames, 23310)
			a.Send(jamgroups.GameRequest, 24018, jamcodec.Message{"+0x78": uint64(1)})
		}
		got := chatsUntilHandoff(t, a)
		if joined, left := generalChanges(got); joined != 0 || left != 0 {
			t.Fatalf("%s: General joined %d and left %d times", where, joined, left)
		}
		match := matchOf(f, a)
		b.Flush()
		a.Send(jamgroups.ChatOut, 21700, jamcodec.Message{"+0x78": general, "+0x90": "from the match"})
		if line := jamcodec.StringAt(b.Expect(jamgroups.ChatIn, 20400).Value, "+0x100"); line != "from the match" {
			t.Fatalf("%s: Bravo got %q", where, line)
		}
		a.Flush()
		b.Send(jamgroups.ChatOut, 21700, jamcodec.Message{"+0x78": general, "+0x90": "from the menu"})
		if line := jamcodec.StringAt(a.Expect(jamgroups.ChatIn, 20400).Value, "+0x100"); line != "from the menu" {
			t.Fatalf("%s: Alpha got %q", where, line)
		}
		a.Send(jamgroups.ChatOut, 21703, jamcodec.Message{"+0x78": general})
		a.Expect(jamgroups.ChatIn, 20404)
		if slices.Contains(s.Social.ChannelMembers(general), a.account) {
			t.Fatalf("%s: Alpha cannot leave General in the match", where)
		}
		a.Send(jamgroups.ChatOut, 21702, jamcodec.Message{"+0x78": services.ChannelGeneral})
		a.Expect(jamgroups.ChatIn, 20402)

		a.Flush()
		s.LockState()
		handlers.GameLeft(s, gamehost.Left{Account: a.account.ID, Match: match})
		s.UnlockState()
		if joined, left := generalChanges(a.Flush()); joined != 0 || left != 0 {
			t.Fatalf("%s: on the way back General joined %d and left %d times", where, joined, left)
		}
		if !slices.Contains(s.Social.ChannelMembers(general), a.account) {
			t.Fatalf("%s: Alpha is not in General after the match", where)
		}

		b.Flush()
		enterQueueOf(b)
		enterQueueOf(c)
		got = chatsUntilHandoff(t, b)
		if joined, left := generalChanges(got); joined != 0 || left != 1 {
			t.Fatalf("%s: a queue's match: General joined %d and left %d times", where, joined, left)
		}
		if slices.Contains(s.Social.ChannelMembers(general), b.account) {
			t.Fatalf("%s: Bravo is in General in a queue's match", where)
		}
	}
}

// The queue's match takes a player from the Practice Range, where General stayed: it leaves General for the match and is
// back in it once after it.
func TestAQueuesMatchFromThePracticeRangeLeavesGeneral(t *testing.T) {
	f := newFixture(t, matchmaker.Settings{MinimumPlayers: 2})
	f.mm.GeneralStays = func() bool { return true }
	s, general := f.h.Server, f.h.Server.Social.General
	a, b := f.login("Alpha"), f.login("Bravo")
	enterQueueOf(a)
	practice(f, a)
	first := matchOf(f, a)
	connectAll(f, first, a)
	a.Flush()
	if !slices.Contains(s.Social.ChannelMembers(general), a.account) {
		t.Fatal("Alpha is not in General in the Practice Range")
	}
	enterQueueOf(b)
	b.Expect(jamgroups.Handoff, 20600)
	s.LockState()
	handlers.GameLeft(s, gamehost.Left{Account: a.account.ID, Match: first})
	s.UnlockState()
	got := chatsUntilHandoff(t, a)
	if joined, left := generalChanges(got); joined != 0 || left != 1 || slices.Contains(s.Social.ChannelMembers(general), a.account) {
		t.Fatalf("General joined %d and left %d times", joined, left)
	}
	second := matchOf(f, b)
	s.LockState()
	handlers.GameLeft(s, gamehost.Left{Account: a.account.ID, Match: second})
	s.UnlockState()
	if joined, left := generalChanges(a.Flush()); joined != 1 || left != 0 {
		t.Fatalf("after the match General joined %d and left %d times", joined, left)
	}
}

func enterQueueOf(p *player) {
	p.Send(jamgroups.Matchmake, 44100, jamcodec.Message{"+0x78": lobbytest.QueueKey(unknownCard)})
}

// SPDX-FileCopyrightText: Copyright (C) 2026 OpenWatch Team
// SPDX-License-Identifier: LicenseRef-OpenWatch-Snapshot-1.0

package handlers_test

import (
	"context"
	"slices"
	"testing"

	"openwatch/internal/gamehost"
	"openwatch/internal/jamcodec"
	"openwatch/internal/jamgroups"
	"openwatch/internal/lobby/handlers"
	"openwatch/internal/services"
	"openwatch/internal/testutil"
)

// joinHost keeps the players the last JoinMatch was for.
type joinHost struct {
	gamehost.GameHost
	specs []gamehost.PlayerSpec
}

func (h *joinHost) JoinMatch(ctx context.Context, id gamehost.MatchID, players []gamehost.PlayerSpec) ([]gamehost.Handoff, error) {
	h.specs = players
	return h.GameHost.JoinMatch(ctx, id, players)
}

// playing puts the players in one match of a card, by teams, with their games connected.
func (f *fixture) playing(card uint64, teams map[*player]int) gamehost.MatchID {
	f.t.Helper()
	var specs []gamehost.PlayerSpec
	for p, team := range teams {
		specs = append(specs, gamehost.PlayerSpec{Account: p.account.ID, Name: p.account.Name, Team: team})
	}
	handoffs, err := f.h.Game.CreateMatch(context.Background(), gamehost.MapSpec{TeamSizes: [2]int{1, 1}}, specs, card)
	if err != nil {
		f.t.Fatal(err)
	}
	f.h.Server.LockState()
	defer f.h.Server.UnlockState()
	for p := range teams {
		f.h.Game.Connect(p.account.ID)
		handlers.GameJoined(f.h.Server, joinedOf(f, p.account.ID, handoffs[0].Match))
	}
	return handoffs[0].Match
}

// Catches: .forcejoin with the teams the wrong way round, one that lets a place or a leave count, one refused by a full match, and a second
// one that joins the match again and does not change the team.
func TestForceJoinPutsAnAdminInThePlayersMatch(t *testing.T) {
	t.Parallel()
	f := staffed(t, "Alpha")
	a, b, c := f.login("Alpha"), f.login("Bravo"), f.login("Charlie")
	const usage = "Use .forcejoin <player> <0|1>: 1 puts you on the player's team, 0 on the other. The start of the name is enough."
	for text, want := range map[string]string{
		".forcejoin": usage, ".forcejoin bravo": usage, ".forcejoin bravo 2": usage,
		".forcejoin bravo 1": "Bravo is not in a match.", ".forcejoin alpha 1": "No other player called 'alpha' is online.",
	} {
		if got := f.say(a, text); got != want {
			t.Errorf("%s: %q, want %q", text, got, want)
		}
	}
	match := f.playing(1, map[*player]int{b: 1, c: 0})
	host := &joinHost{GameHost: f.h.Server.Game}
	f.h.Server.Game = host
	if got := f.say(a, ".forceJoin BRA 0"); got != "You join the match, against Bravo." {
		t.Fatalf("against Bravo: %q", got)
	}
	if len(host.specs) != 1 || host.specs[0].Account != a.account.ID || host.specs[0].Team != 0 || host.specs[0].With != b.account.ID {
		t.Fatalf("the game server is asked for %+v", host.specs)
	}
	if got := matchOf(f, a); got != match {
		t.Fatalf("Alpha is in match %v, want %v", got, match)
	}
	host.specs = nil
	f.h.Game.Connect(a.account.ID)
	if got := f.say(a, ".forcejoin bravo 1"); got != "You play on the team of Bravo now." || host.specs != nil {
		t.Errorf("in the match already: %q, asked the game server for %+v", got, host.specs)
	}
	if got := f.say(a, ".team"); got != "You play on team 1 now." {
		t.Errorf(".team: %q", got)
	}
}

// Catches: a private group or custom game that refuses a game master, one that takes an admin with GM mode off, and a group's leader or a
// room's owner who removes a game master.
func TestAGameMasterJoinsAnyGroupAndRoomAndStays(t *testing.T) {
	t.Parallel()
	f := staffed(t, "Alpha")
	a, b, c := f.login("Alpha"), f.login("Bravo"), f.login("Charlie")
	f.join(b, c)
	b.Send(jamgroups.SocialOut, 22202, jamcodec.Message{"+0x78": jamcodec.Message{"+0x7": 0, "+0x8": true}}) // open to nobody
	settled(b)
	if got := f.say(a, ".forcejoingroup charlie"); got != "Turn GM mode on first: .gmmode." || f.members(b.account) != 2 {
		t.Fatalf("with GM mode off: %q, %d members", got, f.members(b.account))
	}
	f.say(a, ".gmmode")
	if got := f.say(a, ".forceJoinGroup charlie"); got != "You are in the group of Charlie now." || f.members(b.account) != 3 {
		t.Fatalf(".forcejoingroup: %q, %d members", got, f.members(b.account))
	}
	kick := func(who *player) {
		b.Send(jamgroups.PartyOut, 22105, jamcodec.Message{"+0x78": id16(who.account)})
		settled(b)
	}
	kick(a)
	if f.members(b.account) != 3 {
		t.Fatal("the leader removed a game master from the group")
	}
	kick(c)
	if f.members(b.account) != 2 {
		t.Fatal("the leader could not remove another player")
	}
	a.Send(jamgroups.PartyOut, 22107, jamcodec.Message{})
	testutil.WaitFor(t, "Alpha out of the group", func() bool { return f.members(b.account) == 1 })
	a.Send(jamgroups.PartyOut, 22103, jamcodec.Message{"+0x78": id16(b.account)}) // the client's own Join Group
	testutil.WaitFor(t, "Alpha in the private group", func() bool { return f.members(b.account) == 2 })
	a.Send(jamgroups.PartyOut, 22107, jamcodec.Message{})
	testutil.WaitFor(t, "Alpha out again", func() bool { return f.members(b.account) == 1 })

	createRoom(b, "Bravo's Game")
	b.Expect(jamgroups.CustomGames, 23310)
	settings := roomSettingsOf(f, b)
	settings["+0xD8"] = jamcodec.Message{"+0x4D": false, "+0x49": false, "+0x4A": false} // Invite Only
	b.Send(jamgroups.GameRequest, 24008, jamcodec.Message{"+0x78": settings})
	settled(b)
	id := f.room(b).ID
	a.Send(jamgroups.MatchLobbyOut, 52900, jamcodec.Message{"+0x78": jamcodec.Message{"+0x0": []any{id[0], id[1]}}})
	a.Expect(jamgroups.CustomGames, 23320)
	b.Send(jamgroups.GameRequest, 24002, jamcodec.Message{"+0x78": jamcodec.ID16(a.account.ID)})
	b.Send(jamgroups.GameRequest, 24017, jamcodec.Message{"+0x78": jamcodec.ID16(a.account.ID), "+0x88": uint64(services.SectionUnassigned), "+0x89": uint64(0), "+0x8A": uint64(255)})
	settled(b)
	room := f.room(b)
	if place := room.Slots[a.account.ID]; len(room.Guests) != 1 || place.Section != services.SectionTeams {
		t.Fatalf("the owner removed a game master: guests %d, place %+v", len(room.Guests), place)
	}
	f.say(a, ".gmmode")
	b.Send(jamgroups.GameRequest, 24002, jamcodec.Message{"+0x78": jamcodec.ID16(a.account.ID)})
	a.Expect(jamgroups.CustomGames, 23311)
}

// Catches: a game master's line or whisper that the word filter stops, one that a player's own filter shows as it is, and an admin's line
// that goes out with GM mode off.
func TestTheWordFilterStopsNoGameMastersLine(t *testing.T) {
	t.Parallel()
	f := staffed(t, "Alpha")
	a, b, c := f.login("Alpha"), f.login("Bravo"), f.login("Charlie")
	b.Send(jamgroups.SocialOut, 22202, jamcodec.Message{"+0x78": jamcodec.Message{"+0x5": 1, "+0x9": 2, "+0xD": 2}}) // Bravo's filters are off
	settled(b)
	said := func() (toBravo, toCharlie []string) {
		for _, p := range []*player{a, b, c} {
			p.Flush()
		}
		a.write(f.h.Server.Social.General, "you retard")
		a.Send(jamgroups.FriendsOut, 27004, jamcodec.Message{"+0x78": uint64(1), "+0x80": id16(b.account), "+0xA0": "you retard"})
		settled(a)
		texts := func(p *player) (out []string) {
			got := p.Flush()
			for _, m := range messagesOf(got, jamgroups.ChatIn, 20400) {
				out = append(out, jamcodec.StringAt(m, "+0x100"))
			}
			for _, m := range messagesOf(got, jamgroups.Friends, 27117) {
				out = append(out, jamcodec.StringAt(m, "+0x88"))
			}
			return out
		}
		return texts(b), texts(c)
	}
	if toBravo, toCharlie := said(); len(toBravo)+len(toCharlie) != 0 {
		t.Fatalf("with GM mode off: Bravo got %q, Charlie %q", toBravo, toCharlie)
	}
	f.say(a, ".gmmode")
	toBravo, toCharlie := said()
	if !slices.Equal(toBravo, []string{"you retard", "you retard"}) || !slices.Equal(toCharlie, []string{"you ******"}) {
		t.Errorf("in GM mode: Bravo got %q, Charlie %q", toBravo, toCharlie)
	}
}

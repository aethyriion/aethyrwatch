// SPDX-FileCopyrightText: Copyright (C) 2026 OpenWatch Team
// SPDX-License-Identifier: LicenseRef-OpenWatch-Snapshot-1.0

package handlers

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"openwatch/internal/accounts"
	"openwatch/internal/gamehost"
	"openwatch/internal/lobby"
	"openwatch/internal/lobby/matchmaker"
)

const (
	forceJoinUsage  = "Use .forcejoin <player> <0|1>: 1 puts you on the player's team, 0 on the other. The start of the name is enough."
	forceGroupUsage = "Use .forcejoingroup <player>: it puts you in the player's group. The start of the name is enough."
)

// forceJoinCommand puts the admin in the match of a player: .forcejoin <player> <0|1>, on the player's team (1) or the other (0). It asks for
// no place and no hero limit of the match (gamehost.PlayerSpec.With). An admin in that match already changes team in it.
func forceJoinCommand(ctx context.Context, sess *lobby.Session, rest string) answer {
	s, me := sess.Server, sess.Account()
	at := strings.LastIndexByte(rest, ' ')
	if at < 0 || rest[at+1:] != "0" && rest[at+1:] != "1" {
		return answer{forceJoinUsage, commandUsage}
	}
	target, refusal := otherPlayer(s, me, strings.TrimSpace(rest[:at]))
	if target == nil {
		return refusal
	}
	name := target.Profile.PlayerName
	in, err := s.Game.PlayerOf(ctx, target.ID)
	mm, ok := s.Matchmaker.(*matchmaker.Matchmaker)
	switch {
	case err != nil || !ok:
		return noServer
	case in == nil:
		return answer{fmt.Sprintf("%s is not in a match.", name), commandRefused}
	}
	team, known := s.Social.MatchTeam(matchKey(in.Match), target.ID)
	if !known {
		return answer{fmt.Sprintf("%s is still on the way to a match. Try again in a moment.", name), commandRefused}
	}
	side := "on the team of " + name
	switch {
	case team < 0:
		team, side = gamehost.SpectatorTeam, fmt.Sprintf("as a spectator, as %s is one", name)
	case rest[at+1:] == "0":
		if team == 0 || team == 1 {
			team = 1 - team
		} else {
			team = 0 // free-for-all slot >= 2: avoid negative SpectatorTeam/invalid team indices
		}
		side = "against " + name
	}
	if mine := playerIn(ctx, s, me.ID); mine != nil {
		if mine.Match != in.Match {
			return answer{"Leave your current match first.", commandRefused}
		}
		switch _, err := s.Game.ForceTeam(ctx, me.ID, team); {
		case errors.Is(err, gamehost.ErrNoTeam), errors.Is(err, gamehost.ErrNotPlaying):
			return answer{fmt.Sprintf("You are in the match of %s already, and cannot change team in it.", name), commandRefused}
		case err != nil:
			return noServer
		}
		putOnTeam(sess, team)
		return answer{fmt.Sprintf("You play %s now.", side), commandDone}
	}
	endPartySearch(sess, s.Social.PartyIfAny(me))
	if room := roomParty(s, me); room != nil {
		leaveRoomMatch(s, room.Custom, me.ID, "joined another match by a command")
		leaveCustomRoom(s, sess, room, false)
	}
	if err := mm.JoinPlayer(me.ID, in.Match, team, target.ID); err != nil {
		sess.Logf("[chat] cannot join the match of %s: %v", target.Name, err)
		return answer{fmt.Sprintf("The match of %s is over or takes nobody.", name), commandRefused}
	}
	return answer{fmt.Sprintf("You join the match, %s.", side), commandDone}
}

// forceJoinGroupCommand puts a game master in the group of a player, and in the custom game the player is in: .forcejoingroup <player>.
func forceJoinGroupCommand(_ context.Context, sess *lobby.Session, rest string) answer {
	s, me := sess.Server, sess.Account()
	if rest == "" {
		return answer{forceGroupUsage, commandUsage}
	}
	if !s.Social.GameMaster(me) {
		return answer{"Turn GM mode on first: .gmmode.", commandRefused}
	}
	target, refusal := otherPlayer(s, me, rest)
	if target == nil {
		return refusal
	}
	name, group := target.Profile.PlayerName, s.Social.PartyOf(target)
	switch {
	case group.HasMember(me):
		return answer{fmt.Sprintf("You are in the group of %s already.", name), commandRefused}
	case len(group.Members) >= maxPartySize:
		return answer{fmt.Sprintf("The group of %s is full: a group has %d places.", name, maxPartySize), commandRefused}
	}
	joinParty(sess, group)
	if room := roomParty(s, target); room != nil && roomParty(s, me) != room { // the player is a guest of a room its group does not own
		admitCustomRoom(sess, room, nil, func(uint64) {})
	}
	return answer{fmt.Sprintf("You are in the group of %s now.", name), commandDone}
}

// otherPlayer is the online player the text names, another than the admin; with none (nil), the answer says why.
func otherPlayer(s *lobby.Server, me *accounts.Account, typed string) (*accounts.Account, answer) {
	target, refusal := onlinePlayer(s, typed, func(a *accounts.Account) bool { return a != me })
	if target == nil && refusal.reply == "" {
		refusal = answer{fmt.Sprintf("No other player called '%s' is online.", typed), commandUsage}
	}
	return target, refusal
}

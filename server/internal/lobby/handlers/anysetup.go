// SPDX-FileCopyrightText: Copyright (C) 2026 OpenWatch Team
// SPDX-License-Identifier: LicenseRef-OpenWatch-Snapshot-1.0

package handlers

import (
	"context"
	"slices"

	"openwatch/internal/game/archives"
	"openwatch/internal/game/guidname"
	"openwatch/internal/jamcodec"
	"openwatch/internal/lobby"
	"openwatch/internal/lobby/matchmaker"
	"openwatch/internal/services"
)

// One of these marks follows a room's maps (hostableMessage). They are no maps of the data, so the client passes over them.
// openwatch.dll looks for them (dll/anysetup.h, the same numbers). With roomMark the client's editor offers Co-op, the event modes
// and the menu maps (catalog.MenuMap) too, and with anySetupMark every mode with every map.
const (
	roomMark     = 0x08000000FFFFFFFE
	anySetupMark = 0x08000000FFFFFFFF
)

// publishHostable sends the room's members its maps again once it has another owner, whose game may not have them, and once it begins
// or stops to take any map in any mode.
func publishHostable(s *lobby.Server, party *services.Party) {
	room := party.Custom
	mm, ok := s.Matchmaker.(*matchmaker.Matchmaker)
	if !ok || room.HostableAny == s.Social.AnySetup(party) && room.HostableTo == party.RoomOwner() {
		return
	}
	sendHostable(s, party, mm)
}

// anySetupCommand turns .noinvalid on or off for the custom game the player is in.
func anySetupCommand(_ context.Context, sess *lobby.Session, rest string) answer {
	if rest != "" {
		return answer{"Use .noinvalid alone: it lets the custom game you are in take any map in any mode, or stops that.", commandUsage}
	}
	party := roomParty(sess.Server, sess.Account())
	if party == nil {
		return answer{"You are not in a custom game.", commandRefused}
	}
	party.Custom.AnySetup = !party.Custom.AnySetup
	publishHostable(sess.Server, party)
	switch {
	case party.Custom.AnySetup:
		return answer{"This custom game takes any map in any mode.", commandDone}
	case sess.Server.Social.AnySetup(party):
		return answer{".noinvalid is off, but the owner of this custom game has .selfnoinvalid on: it still takes any map in any mode.", commandDone}
	}
	return answer{"This custom game takes only the maps and modes that go together again.", commandDone}
}

// selfAnySetupCommand turns .selfnoinvalid on or off for the custom games the admin who types it owns. It is kept in the profile.
func selfAnySetupCommand(_ context.Context, sess *lobby.Session, rest string) answer {
	if rest != "" {
		return answer{"Use .selfnoinvalid alone: it lets the custom games you own take any map in any mode, or stops that.", commandUsage}
	}
	p := sess.Profile()
	p.AnySetup = !p.AnySetup
	sess.Save()
	if party := roomParty(sess.Server, sess.Account()); party != nil {
		publishHostable(sess.Server, party)
	}
	if p.AnySetup {
		return answer{"The custom games you own take any map in any mode, until you use .selfnoinvalid again.", commandDone}
	}
	return answer{"The custom games you own take only the maps and modes that go together again.", commandDone}
}

// modesOn are the modes the settings have on, never nil.
func modesOn(settings jamcodec.Message) []uint64 {
	modes := []uint64{}
	for _, e := range jamcodec.ListAt(settings, roomModeList) {
		if entry, ok := e.(jamcodec.Message); ok && jamcodec.UintAt(entry, "+0x108")&1 != 0 {
			modes = append(modes, jamcodec.UintAt(entry, "+0xB0"))
		}
	}
	return modes
}

// keepOwnMaps leaves a mode that the edit turned on the maps the data plays it on. The client turns a mode on with every map it lists
// for it (0xB83E70), which are all maps in a room that takes any of them. The owner turns others on in a later edit. A mode that the
// edit gave none of its own maps keeps what it has.
func keepOwnMaps(s *lobby.Server, party *services.Party) {
	room := party.Custom
	before := room.ModesBefore
	room.ModesBefore = nil
	mm, ok := s.Matchmaker.(*matchmaker.Matchmaker)
	if !ok || before == nil || !s.Social.AnySetup(party) {
		return
	}
	var own []uint64
	for _, e := range roomMaps(room) {
		if entry, ok := e.(jamcodec.Message); ok {
			if key := mapEntryKey(entry); mm.PlaysMode(key[0], key[1]) {
				own = append(own, key[1])
			}
		}
	}
	room.Settings[roomMapList] = slices.DeleteFunc(roomMaps(room), func(e any) bool {
		entry, ok := e.(jamcodec.Message)
		if !ok {
			return false
		}
		key := mapEntryKey(entry)
		return !slices.Contains(before, key[1]) && slices.Contains(own, key[1]) && !mm.PlaysMode(key[0], key[1])
	})
}

// followMission puts Co-op (archives.RoomMode) on the map of the mission its settings ask for, where it is on that of another mission.
// The client turns Co-op on with the maps of all three.
func followMission(s *lobby.Server, party *services.Party) {
	room := party.Custom
	mm, ok := s.Matchmaker.(*matchmaker.Matchmaker)
	if !ok {
		return
	}
	missions := []uint64{
		mm.MissionMap(guidname.ModeUprising), mm.MissionMap(guidname.ModeStormRising), mm.MissionMap(guidname.ModeRetribution),
	}
	out := []any{}
	kept := map[[2]uint64]bool{}
	for _, e := range roomMaps(room) {
		if entry, ok := e.(jamcodec.Message); ok {
			if key := mapEntryKey(entry); key[1] == guidname.ModeUprising {
				if asked := mm.MissionMap(archives.RoomMode(key[1], customSetup(mapMode(room, entry)).ModeRules)); asked != 0 && slices.Contains(missions, key[0]) {
					entry["+0x138"] = asked
				}
				if key = mapEntryKey(entry); kept[key] {
					continue
				}
				kept[key] = true
			}
		}
		out = append(out, e)
	}
	room.Settings[roomMapList] = out
}

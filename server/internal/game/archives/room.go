// SPDX-FileCopyrightText: Copyright (C) 2026 OpenWatch Team
// SPDX-License-Identifier: LicenseRef-OpenWatch-Snapshot-1.0

package archives

import (
	"openwatch/internal/game/guidname"
	"openwatch/internal/gamehost"
)

// The mode settings of Co-op, the one mode that stands for the missions in the client's custom game editor (dll/anysetup.cpp), which
// is Uprising's: these and RuleAllHeroes.
const (
	// missionSetting is which mission: its value is the number of the mission's mode. The server's own, no setting of the game.
	missionSetting = 0xFF01
	// difficultySetting is Difficulty, which Junkenstein's Revenge has in its schema 0C6 0x37.
	difficultySetting = 0x1A5F
)

// RoomMode is the mode that a custom game in the mode plays: Co-op's is that of the mission its settings ask for, and Uprising with
// every hero is a mode of its own. Any other mode is itself.
func RoomMode(mode uint64, settings []gamehost.HeroSetting) uint64 {
	if mode != guidname.ModeUprising {
		return mode
	}
	for _, s := range settings {
		if s.ID == missionSetting && s.Kind == gamehost.SettingEnum {
			if asked := guidname.TypeMode | uint64(s.Bits); asked == guidname.ModeStormRising || asked == guidname.ModeRetribution {
				return asked
			}
		}
	}
	if AllHeroesOf(settings) {
		return guidname.ModeUprisingAllHeroes
	}
	return mode
}

// AllHeroesOf reports whether a custom game's mode settings ask for every hero.
func AllHeroesOf(settings []gamehost.HeroSetting) bool {
	for _, s := range settings {
		if s.ID == RuleAllHeroes && s.Kind == gamehost.SettingBool {
			return s.Bits != 0
		}
	}
	return false
}

// Room is the mission of a custom game with the mode settings: the host's default, or that of its All Heroes cards, on the
// room's difficulty.
func (h Host) Room(settings []gamehost.HeroSetting) Mission {
	mission := h.Default
	if AllHeroesOf(settings) {
		for _, m := range h.Cards {
			if m.AllHeroes && m.Difficulty == Normal { // the challenges are Expert
				mission = m
			}
		}
	}
	for _, s := range settings {
		if s.ID == difficultySetting && s.Kind == gamehost.SettingEnum {
			if d, ok := DifficultyOf(guidname.TypeIdentifier | uint64(s.Bits)); ok {
				mission.Difficulty = d
			}
		}
	}
	return mission
}

// SPDX-FileCopyrightText: Copyright (C) 2026 OpenWatch Team
// SPDX-License-Identifier: LicenseRef-OpenWatch-Snapshot-1.0

package services

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"openwatch/internal/accounts"
)

// GM mode shows an admin's name in chat in red, with the Overwatch logo before it. The client draws a line's name as rich
// text, where "</fg>" gives the channel's color back.

const (
	// gmLogo is the texture of the "Logo" spray.
	gmLogo = 0x0C00000000005F6F
	// longestName is the most bytes of a name before its '#' that the client copies with room for the end mark.
	longestName = 127
)

// GMTag is a BattleTag with the client's own color and picture tags around its name. A name too
// long for the client with them is cut.
func GMTag(battleTag string) string {
	open, end := fmt.Sprintf("<fg%02x%02x%02xFF><tx%16x>", 0xFF, 0, 0, uint64(gmLogo)), "</fg>"
	name, number, _ := strings.Cut(battleTag, "#")
	for len(open)+len(name)+len(end) > longestName {
		_, size := utf8.DecodeLastRuneInString(name)
		name = name[:len(name)-size]
	}
	return open + name + end + "#" + number
}

// GameMaster reports whether the account is an admin in GM mode. Any group and custom game takes it, and nobody removes it from one.
func (s *Social) GameMaster(account *accounts.Account) bool {
	return account != nil && account.Profile != nil && account.Profile.GMMode && s.IsStaff != nil && s.IsStaff(account)
}

// AnySetup reports whether the party's custom game takes any map in any mode: .noinvalid is on for it, or its owner is an admin with
// .selfnoinvalid on.
func (s *Social) AnySetup(party *Party) bool {
	if party == nil || party.Custom == nil {
		return false
	}
	owner := party.RoomOwner()
	return party.Custom.AnySetup || owner != nil && owner.Profile != nil && owner.Profile.AnySetup && s.IsStaff != nil && s.IsStaff(owner)
}

// OwnTag is the BattleTag the player's own client has for the player in chat: the GM tag of a game master, "" for any other.
func (s *Social) OwnTag(account *accounts.Account) string {
	if !s.GameMaster(account) {
		return ""
	}
	return GMTag(account.BattleTag())
}

// SPDX-FileCopyrightText: Copyright (C) 2026 OpenWatch Team
// SPDX-License-Identifier: LicenseRef-OpenWatch-Snapshot-1.0

// The modes and maps of custom games that the client's own data holds back (internal/lobby/handlers/anysetup.go).
//
// The client alone refuses such settings ("Invalid Settings") and never asks the server. Its check (0x447C60) and its editor's lists
// (0x438520) go by loaded data: a mode's m_showInCustomGame and m_requiredCelebrations (0xB8D3E0), and a map header's
// m_supportedGameModes. The last of the maps the server sent for the room (23301) is a mark, and while it is there this changes that
// data; then it puts the data back. No code of the game is changed.
//
// In every room of such a server (kRoomMark):
//   - Co-op, the Archives missions Uprising, Storm Rising and Retribution as one mode with the Archives' logo. Uprising's mode stands for
//     them all, and the modes of the others, and of Uprising with every hero, stay hidden. Its settings are which mission, Junkenstein's
//     Revenge's Difficulty and an All Heroes switch. The server plays them (internal/game/archives/room.go).
//   - Junkenstein's Revenge, Mei's Snowball Offensive, Snowball Deathmatch, Freezethaw Elimination and Lucioball at any time of the year.
//   - The menu scenes that are played as maps (data/menu_maps_174.json), under the names of their real maps.
// In a room that takes any map in any mode (kAnyMark) every mode with every map, too.
#pragma once

#include <cstdint>

namespace ow {
namespace anysetup {

// The marks are no maps of the data, so a client without this passes over them (roomMark and anySetupMark in anysetup.go).
constexpr uint64_t kRoomMark = 0x08000000FFFFFFFEull, kAnyMark = 0x08000000FFFFFFFFull;

// Starts the thread that looks for a mark. The offsets are those of the build that relay::CheckBuild knows. False when it cannot start.
bool Start(uint64_t base);

}  // namespace anysetup
}  // namespace ow

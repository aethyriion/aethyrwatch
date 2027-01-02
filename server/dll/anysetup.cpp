// SPDX-FileCopyrightText: Copyright (C) 2026 OpenWatch Team
// SPDX-License-Identifier: LicenseRef-OpenWatch-Snapshot-1.0

#include "anysetup.h"

#include <windows.h>

#include <cstring>

#include "log.h"
#include "util.h"

namespace ow {
namespace anysetup {
namespace {

// The client's custom game object, as 0xB85910 finds it, and its list of the maps of 23301 (0xE1D300).
constexpr uint32_t kSystems = 0x2F586E0, kSystemsKey = 0x2EE4BD0, kSystemList = 0x140;
constexpr uint64_t kSystemsMask = 0x4E3494C633194824ull;
constexpr uint32_t kCustomGame = 0x26, kMaps = 0x2A8, kMapCount = 0x2B0;

// The loaded assets by GUID, as 0x173BA30 looks one up (0x1738160): chains of nodes that begin with the asset.
constexpr uint32_t kAssets = 0x3225890, kBuckets = 0x48, kBucketCount = 0x58, kNodeGuid = 0x10, kNodeNext = 0x18;

constexpr uint64_t kModeType = 0x0230000000000000ull, kMapHeaderType = 0x0790000000000000ull;
constexpr uint64_t kSchemaType = 0x0A30000000000000ull, kIdentifierType = 0x0D80000000000000ull;
// STUGameMode: the GUIDs of m_displayName and m_image, m_gameRulesetSchemas, m_requiredCelebrations, and the word with
// m_showInCustomGame, at +0xE1.
constexpr uint32_t kName = 0x60, kImage = 0x70, kSchemas = 0x78, kCelebrations = 0xA8, kShowWord = 0xE0;
constexpr uint64_t kShow = 0xFF00;
// STUMapHeader: m_supportedGameModes, and the GUIDs of m_displayName and of m_overrideName, which goes before it (0x43C490).
constexpr uint32_t kMapModes = 0x38, kMapName = 0xF0, kMapOwnName = 0x100;
constexpr uint32_t kSchemaName = 0x10, kEntries = 0x18;  // STUGameRulesetSchema: the GUID of m_displayText, and m_entries

constexpr uint32_t kMostMaps = 1024, kMostModes = 256, kMostChain = 4096, kMostSchemas = 8, kMostMapModes = 16;

// An item of a list of assets: the client compares the GUID alone.
struct Item {
    uint64_t unused, guid;
};
Item g_modes[kMostModes];
uint64_t g_modes_count = 0;

// STUGameRulesetSchemaEntry, a setting of a schema, as far as it is changed here.
struct Entry {
    uint64_t unused0, name;
    uint8_t unused1[0x18];
    uint64_t var;
    uint8_t unused2[0x20];
    uint64_t value;
    uint8_t unused3[0xC];
    int32_t sort;
};
static_assert(sizeof(Entry) == 0x68, "the client steps through a schema's entries by 0x68");

// STUGameRulesetSchemaValueEnum, a setting's list of choices, and STUGameRulesetSchemaValueEnumChoice.
struct EnumValue {
    uint64_t table, choices, kind, unused, standard;
};
struct Choice {
    uint64_t unused0, name, unused1, id;
};

constexpr uint32_t kUprising = 0x0F, kUprisingAllHeroes = 0x1A, kRetribution = 0x25, kStormRising = 0x43, kAssaultTestMode = 0x67;
// Junkenstein Endless: Junkenstein's Revenge with its setting Endless Mode on.
constexpr uint32_t kJunkensteinEndless = 0x2A;
// Junkenstein's Revenge, Mei's Snowball Offensive, Lucioball, Freezethaw Elimination and Snowball Deathmatch.
constexpr uint32_t kEventModes[] = {0x03, 0x08, 0x20, 0x46, 0x59};

// The maps of Storm Rising and Retribution, which Co-op is played on besides Uprising's own.
constexpr uint32_t kMissionMaps[] = {0xAFE, 0x79F};

// A menu scene that is played as a map, as tools/menumaps found them: the modes of its real map that it gets, the free-for-all ones alone
// (Deathmatch, Bounty Hunter) or all that need no object of the real map, and whether it has no name of its own.
struct MenuMap {
    uint32_t map, real;
    bool free_for_all, nameless;
};
constexpr MenuMap kMenuMaps[] = {
    {0x664, 0x165, true, true},  {0x677, 0x1DB, true, true},  {0x678, 0x2AF, true, true},   {0x6E0, 0x7F4, true, true},
    {0x700, 0x6B1, true, true},  {0x764, 0x0D4, true, true},  {0x794, 0x6D3, true, true},   {0xC46, 0x05B, true, true},
    {0xD77, 0x6B1, true, true},  {0x85F, 0x7F7, false, false}, {0xC61, 0x7F7, false, false}, {0xA5A, 0x836, false, false},
    {0xD7A, 0x70D, false, true}, {0xE49, 0xCD7, false, true},
};
constexpr uint32_t kFreeModes[] = {0x1E, 0x70}, kFullModes[] = {0x09, 0x1D, 0x1E, 0x46, 0x70};

// The settings of Co-op: Mission, Difficulty of Junkenstein's Revenge's schema, and that schema's Endless Mode made the switch All Heroes
// (RuleAllHeroes in internal/game/archives). They take the place of the entries of Assault Test's schema, whose mode gets Assault's own, the
// same settings. Mission is no setting of the game (missionSetting in internal/game/archives): a choice's number is that of the mission's mode.
constexpr uint64_t kJunkenstein = kSchemaType | 0x37, kAssaultTest = kSchemaType | 0x66, kAssault = kSchemaType | 0x09;
constexpr uint64_t kDifficulty = kIdentifierType | 0x1A5F, kEndless = kIdentifierType | 0x2C7A, kAllHeroes = kIdentifierType | 0x27CA,
                   kMission = kIdentifierType | 0xFF01;
constexpr uint64_t kCoopText = 0x0DE000000000579Dull, kMissionText = 0x0DE000000000855Full, kAllHeroesText = 0x0DE0000000005981ull;
constexpr Choice kMissions[] = {{~0ull, 0x0DE0000000005C1Full, ~0ull, kIdentifierType | kUprising},     // "Uprising"
                                {~0ull, 0x0DE000000000A56Dull, ~0ull, kIdentifierType | kStormRising},  // "Storm Rising"
                                {~0ull, 0x0DE00000000072B4ull, ~0ull, kIdentifierType | kRetribution}};  // "Retribution"
EnumValue g_mission;
Entry g_settings[3];

// A mode's name and picture, which the data lacks. The editor draws a picture at its own size, and a mode's tile has room for about
// 300 x 170 above the name (seen in game: the 648 x 588 pictures of the Arcade cards covered the list).
struct Look {
    uint32_t mode;
    uint64_t name, image;
};
constexpr Look kCoop = {kUprising, kCoopText, 0x0C00000000016362ull};  // the Archives' logo, 128 x 128

// The layouts of the custom game editor (05E), and in them, from the first instance, the Image of the template 0x396D4E27: the picture of a
// mode's tile, with its 4 values, the height 205 last. It has no width, so the tile is as wide as the picture: 300 for the game's own modes.
constexpr uint64_t kLayouts = 0x0BA000000000028Aull;
constexpr uint32_t kTileImage = 0xB2E0, kLocalValues = 0x08, kTileValues = 4;
// A property of an element is the CRC-32 of its lower-case name xor the number of its class, STUUXElement (0x6F37773E).
constexpr uint32_t kHeight = 0x9A7A9231, kMinWidth = 0x2713C813;
constexpr float kTileHeight = 205, kTileWidth = 300;
// STUUXFloat and STUUXLocalValueEntry.
struct Float {
    uint64_t table;
    float value, unused;
};
struct LocalValue {
    uint64_t table, value, property;
};

// A list of an asset: its pointer names {items, count} when the word after it is 1, else {count, items}. This one serves for both.
struct List {
    uint64_t items_first[2], count_first[2];
};
List g_mode_list, g_setting_list, g_mission_list, g_tile_list;
Float g_tile_width;
LocalValue g_tile_min_width;
uint64_t g_tile_values[kTileValues + 1];
struct Schemas {
    Item items[kMostSchemas];
    List list;
} g_schemas[kMostModes];
struct MapModes {
    Item items[kMostMapModes];
    List list;
} g_menu_modes[sizeof kMenuMaps / sizeof *kMenuMaps], g_mission_modes[sizeof kMissionMaps / sizeof *kMissionMaps];

// A word of an asset that was changed, to put it back.
struct Change {
    uint64_t asset, table, at, was, now;
};
Change g_changes[6 * kMostModes + kMostMaps];
size_t g_count = 0;
uint64_t g_base = 0;

uint64_t Rd(uint64_t p) {
    uint64_t v = 0;
    SafeReadU64(reinterpret_cast<const void*>(p), &v);
    return v;
}

uint64_t FindAsset(uint64_t guid) {
    uint32_t hash = 0x811C9DC5u;
    for (int i = 0; i < 8; i++) hash = (hash ^ static_cast<uint8_t>(guid >> (8 * i))) * 0x1000193u;
    const uint32_t buckets = static_cast<uint32_t>(Rd(g_base + kAssets + kBucketCount));
    if (!buckets) return 0;
    uint64_t node = Rd(Rd(g_base + kAssets + kBuckets) + 8 * uint64_t(hash & (buckets - 1)));
    for (uint32_t i = 0; node && i < kMostChain; i++, node = Rd(node + kNodeNext)) {
        if (Rd(node + kNodeGuid) == guid) return Rd(node);
    }
    return 0;
}

bool Put(uint64_t asset, uint64_t at, uint64_t now) {
    const Change c = {asset, Rd(asset), at, Rd(at), now};
    if (c.was == now || !c.table || g_count == sizeof g_changes / sizeof *g_changes) return false;
    if (!SafeWriteU64(reinterpret_cast<void*>(at), now)) return false;
    g_changes[g_count++] = c;
    return true;
}

uint64_t CountAt(uint64_t at) { return Rd(at + 8) == 1 ? Rd(at) + 8 : Rd(at); }  // where the list keeps its count
uint64_t ItemsOf(uint64_t at) { return Rd(Rd(at + 8) == 1 ? Rd(at) : Rd(at) + 8); }

bool IsOurs(uint64_t at, const List& list) {
    return Rd(at) == reinterpret_cast<uint64_t>(list.items_first) || Rd(at) == reinterpret_cast<uint64_t>(list.count_first);
}

bool PutList(uint64_t asset, uint64_t at, List* list, const void* items, uint64_t count) {
    if (IsOurs(at, *list)) return false;
    const uint64_t first = reinterpret_cast<uint64_t>(items);
    *list = {{first, count}, {count, first}};
    return Put(asset, at, reinterpret_cast<uint64_t>(Rd(at + 8) == 1 ? list->items_first : list->count_first));
}

// Makes the settings of Co-op; false when the data is not loaded or not as expected, and nothing is changed then.
bool MakeSettings() {
    const uint64_t from = FindAsset(kJunkenstein), to = FindAsset(kAssaultTest);
    if (!from || !to || !FindAsset(kAssault)) return false;
    if (IsOurs(to + kEntries, g_setting_list)) return true;
    const uint64_t items = ItemsOf(from + kEntries);
    const uint32_t count = static_cast<uint32_t>(Rd(CountAt(from + kEntries)));
    EnumValue tmp_mission = {};
    Entry tmp_settings[3] = {};
    bool difficulty = false, heroes = false;
    for (uint32_t i = 0; i < count && i < kMostModes; i++) {
        Entry e;
        if (!SafeCopy(&e, reinterpret_cast<const void*>(items + sizeof e * i), sizeof e)) return false;
        if (e.var == kDifficulty) {
            if (!SafeCopy(&tmp_mission, reinterpret_cast<const void*>(e.value), sizeof tmp_mission)) return false;
            e.sort = 1;
            tmp_settings[1] = e;
            e.name = kMissionText;
            e.var = kMission;
            e.value = reinterpret_cast<uint64_t>(&g_mission);
            e.sort = 0;
            tmp_settings[0] = e;
            difficulty = true;
        } else if (e.var == kEndless) {
            e.name = kAllHeroesText;
            e.var = kAllHeroes;
            e.sort = 2;
            tmp_settings[2] = e;
            heroes = true;
        }
    }
    if (!difficulty || !heroes) return false;
    const uint64_t first = reinterpret_cast<uint64_t>(kMissions), missions = sizeof kMissions / sizeof *kMissions;
    g_mission_list = {{first, missions}, {missions, first}};
    tmp_mission.choices = reinterpret_cast<uint64_t>(tmp_mission.kind == 1 ? g_mission_list.items_first : g_mission_list.count_first);
    tmp_mission.standard = kMissions[0].id;
    g_mission = tmp_mission;
    memcpy(g_settings, tmp_settings, sizeof g_settings);
    Put(to, to + kSchemaName, kCoopText);
    PutList(to, to + kEntries, &g_setting_list, g_settings, sizeof g_settings / sizeof *g_settings);
    return true;
}

// Co-op's schemas with its own settings before them; Assault Test's with Assault's in the place of its own.
void PutSchemas(uint32_t index, uint64_t mode) {
    const bool coop = index == kUprising;
    if (!coop && index != kAssaultTestMode) return;
    Schemas& s = g_schemas[index];
    if (Rd(mode + kSchemas) == reinterpret_cast<uint64_t>(s.list.items_first) ||
        Rd(mode + kSchemas) == reinterpret_cast<uint64_t>(s.list.count_first)) {
        return;
    }
    const uint64_t items = ItemsOf(mode + kSchemas);
    const uint32_t count = static_cast<uint32_t>(Rd(CountAt(mode + kSchemas)));
    if (count >= kMostSchemas) return;
    uint32_t n = 0;
    if (coop) s.items[n++] = {~0ull, kAssaultTest};
    for (uint32_t i = 0; i < count; i++) {
        const uint64_t guid = Rd(items + sizeof(Item) * i + 8);
        s.items[n++] = {~0ull, guid == kAssaultTest ? kAssault : guid};
    }
    PutList(mode, mode + kSchemas, &s.list, s.items, n);
}

template <size_t N>
bool Has(const uint32_t (&list)[N], uint64_t what) {
    for (uint32_t x : list) {
        if (x == what) return true;
    }
    return false;
}

// The modes of a menu scene are those of its real map that it gets, and a name it lacks is that map's.
void PutMenuMap(uint64_t map, const MenuMap& menu, MapModes& modes, bool any) {
    const uint64_t real = FindAsset(kMapHeaderType | menu.real);
    if (!real) return;
    if (menu.nameless) {
        const uint64_t own = Rd(real + kMapOwnName);
        Put(map, map + kMapName, own ? own : Rd(real + kMapName));
    }
    if (any || IsOurs(map + kMapModes, modes.list)) return;
    const uint64_t items = ItemsOf(real + kMapModes);
    const uint32_t count = static_cast<uint32_t>(Rd(CountAt(real + kMapModes)));
    if (count > kMostModes) return;
    uint32_t n = 0;
    for (uint32_t i = 0; i < count && n < kMostMapModes; i++) {
        const uint64_t mode = Rd(items + sizeof(Item) * i + 8);
        if (menu.free_for_all ? Has(kFreeModes, mode & 0xFFFFFFFF) : Has(kFullModes, mode & 0xFFFFFFFF)) modes.items[n++] = {~0ull, mode};
    }
    if (n == 0) return;
    PutList(map, map + kMapModes, &modes.list, modes.items, n);
}

// Co-op is played on the map too.
void PutMissionMap(uint64_t map, MapModes& modes) {
    if (IsOurs(map + kMapModes, modes.list)) return;
    const uint64_t items = ItemsOf(map + kMapModes);
    const uint32_t count = static_cast<uint32_t>(Rd(CountAt(map + kMapModes)));
    if (count >= kMostMapModes) return;
    for (uint32_t i = 0; i < count; i++) modes.items[i] = {~0ull, Rd(items + sizeof(Item) * i + 8)};
    modes.items[count] = {~0ull, kModeType | kUprising};
    PutList(map, map + kMapModes, &modes.list, modes.items, count + 1);
}

// Gives the picture of a mode's tile a least width, for Co-op's logo. The client reads the layout each time it makes a tile (0x1C73D90), and
// has it loaded only with the editor.
void WidenTiles() {
    const uint64_t layouts = FindAsset(kLayouts), at = layouts + kTileImage + kLocalValues;
    if (!layouts || IsOurs(at, g_tile_list) || static_cast<uint32_t>(Rd(CountAt(at))) != kTileValues) return;
    const uint64_t items = ItemsOf(at);
    LocalValue height;
    Float value;
    if (!SafeCopy(&height, reinterpret_cast<const void*>(Rd(items + 8 * (kTileValues - 1))), sizeof height) ||
        static_cast<uint32_t>(height.property) != kHeight || !SafeCopy(&value, reinterpret_cast<const void*>(height.value), sizeof value) ||
        value.value != kTileHeight) {
        return;
    }
    for (uint32_t i = 0; i < kTileValues; i++) g_tile_values[i] = Rd(items + 8 * i);
    g_tile_width = {value.table, kTileWidth, 0};
    g_tile_min_width = {height.table, reinterpret_cast<uint64_t>(&g_tile_width), kMinWidth};
    g_tile_values[kTileValues] = reinterpret_cast<uint64_t>(&g_tile_min_width);
    if (PutList(layouts, at, &g_tile_list, g_tile_values, kTileValues + 1)) log::Write("anysetup: the modes' tiles have a least width");
}

void Open(uint64_t maps, uint32_t map_count, bool any) {
    const bool build_modes = g_modes_count == 0;
    uint64_t modes = g_modes_count;
    int shown = 0, opened = 0;
    const bool settings = MakeSettings();
    for (uint32_t i = 0; i < kMostModes; i++) {
        const uint64_t mode = FindAsset(kModeType | i);
        if (!mode) continue;
        if (build_modes) g_modes[modes++] = {~0ull, kModeType | i};
        if (i == kUprisingAllHeroes || i == kRetribution || i == kStormRising || i == kJunkensteinEndless) continue;
        if (i == kCoop.mode) {
            Put(mode, mode + kName, kCoop.name);
            Put(mode, mode + kImage, kCoop.image);
        }
        if (settings) PutSchemas(i, mode);
        if (!any && i != kCoop.mode && !Has(kEventModes, i)) continue;
        bool put = false;
        const uint64_t word = Rd(mode + kShowWord);
        if (!(word & kShow)) put = Put(mode, mode + kShowWord, word | 0x100);
        if (Rd(mode + kCelebrations)) {
            const uint64_t count = CountAt(mode + kCelebrations);
            put = Put(mode, count, Rd(count) & 0xFFFFFFFF00000000ull) || put;
        }
        if (put) shown++;
    }
    if (build_modes && modes > 0) {
        g_modes_count = modes;
        const uint64_t first = reinterpret_cast<uint64_t>(g_modes);
        g_mode_list = {{first, modes}, {modes, first}};
    }
    for (uint32_t i = 0; modes && i < map_count; i++) {
        const uint32_t index = static_cast<uint32_t>(Rd(maps + 8 * uint64_t(i)));
        const uint64_t map = FindAsset(kMapHeaderType | index);
        if (!map) continue;
        const size_t before = g_count;
        for (size_t k = 0; k < sizeof kMenuMaps / sizeof *kMenuMaps; k++) {
            if (kMenuMaps[k].map == index) PutMenuMap(map, kMenuMaps[k], g_menu_modes[k], any);
        }
        for (size_t k = 0; !any && k < sizeof kMissionMaps / sizeof *kMissionMaps; k++) {
            if (kMissionMaps[k] == index) PutMissionMap(map, g_mission_modes[k]);
        }
        if (any && !IsOurs(map + kMapModes, g_mode_list)) {
            Put(map, map + kMapModes,
                reinterpret_cast<uint64_t>(Rd(map + kMapModes + 8) == 1 ? g_mode_list.items_first : g_mode_list.count_first));
        }
        if (g_count != before) opened++;
    }
    log::Write("anysetup: on%s, %d more modes and %d more maps; Co-op's settings are %s", any ? " for any map in any mode" : "", shown, opened,
               settings ? "there" : "NOT there");
}

void Close() {
    int restored = 0;
    while (g_count) {
        const Change& c = g_changes[--g_count];
        // an asset the game has let go of since is not written to
        if (Rd(c.asset) == c.table && Rd(c.at) == c.now && SafeWriteU64(reinterpret_cast<void*>(c.at), c.was)) restored++;
    }
    g_modes_count = 0;
    log::Write("anysetup: off, %d changes are taken back", restored);
}

DWORD WINAPI Worker(LPVOID) {
    uint64_t open = 0, open_mark = 0;  // the list the data was changed for, and its mark
    for (;; Sleep(100)) {
        const uint64_t systems = Rd(g_base + kSystems);
        const uint64_t list = systems ? Rd(systems + kSystemList) ^ (kSystemsMask - Rd(g_base + kSystemsKey)) : 0;
        const uint64_t custom = list ? Rd(list + 8 * kCustomGame) : 0;
        const uint64_t maps = custom ? Rd(custom + kMaps) : 0;
        const uint32_t count = custom ? static_cast<uint32_t>(Rd(custom + kMapCount)) : 0;
        uint64_t mark = maps && count && count <= kMostMaps ? Rd(maps + 8 * uint64_t(count - 1)) : 0;
        if (mark != kRoomMark && mark != kAnyMark) mark = 0;
        if (open_mark && mark != open_mark) Close();
        if (mark && (mark != open_mark || maps != open)) Open(maps, count, mark == kAnyMark);
        if (mark) WidenTiles();
        open = maps;
        open_mark = mark;
    }
}

}  // namespace

bool Start(uint64_t base) {
    g_base = base;
    HANDLE thread = CreateThread(nullptr, 0, Worker, nullptr, 0, nullptr);
    if (!thread) return false;
    SetThreadPriority(thread, THREAD_PRIORITY_BELOW_NORMAL);
    CloseHandle(thread);
    return true;
}

}  // namespace anysetup
}  // namespace ow

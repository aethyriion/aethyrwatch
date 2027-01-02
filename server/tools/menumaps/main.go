// SPDX-FileCopyrightText: Copyright (C) 2026 OpenWatch Team
// SPDX-License-Identifier: LicenseRef-OpenWatch-Snapshot-1.0

// Command menumaps writes data/menu_maps_174.json: the menu scenes that can be played as maps (catalog.MenuMap). It asks the collision
// of each scene which spawn points of its real map have ground there, and keeps
//
//   - a scene with ground under all of them, in the modes of the real map that need no object of it;
//
//   - any other scene with ground under at least 12 of the free-for-all points, as many as Deathmatch has players, in the free-for-all modes.
//
//     menumaps > data/menu_maps_174.json
//
// Run from the repository root: python tools/go.py run ./tools/menumaps. Needs an install (OW_CLIENT_EXE) and OPENWATCH_CACHE; the
// collision files go to a temporary folder.
package main

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"openwatch/internal/catalog"
	"openwatch/internal/game/clientconst"
	"openwatch/internal/game/collision"
	"openwatch/internal/game/gamedata"
	"openwatch/internal/game/guidname"
	"openwatch/internal/game/match"
	"openwatch/internal/game/modescript"
	"openwatch/internal/game/script/expr"
	"openwatch/internal/game/script/graph"
	"openwatch/internal/game/script/ids"
	"openwatch/internal/game/script/roles"
	"openwatch/internal/guid"
)

// realMaps are the menu scenes (002) and the map each is a part or a version of, by the names of their files and their places. Busan's other
// Lucioball scene, 0xA14, has spawn points for one team alone, and Kanezaka's, 0xD86 and 0xDBC, list Skirmish, which they cannot hold:
// these are not among them.
var realMaps = [][2]uint64{
	{0x0664, 0x0165}, {0x0675, 0x0184}, {0x0676, 0x00D4}, {0x0677, 0x01DB}, {0x0678, 0x02AF}, {0x06E0, 0x07F4}, {0x0700, 0x06B1},
	{0x0710, 0x07E2}, {0x0715, 0x06B7}, {0x0764, 0x00D4}, {0x0794, 0x06D3}, {0x0801, 0x0756}, {0x085F, 0x07F7}, {0x08BE, 0x0871},
	{0x0A5A, 0x0836}, {0x0A84, 0x05BB}, {0x0A9E, 0x0A5B}, {0x0AF0, 0x0891}, {0x0B55, 0x0A44}, {0x0B56, 0x0A44},
	{0x0C04, 0x068D}, {0x0C46, 0x005B}, {0x0C61, 0x07F7}, {0x0CAC, 0x05BB}, {0x0CE6, 0x0891}, {0x0CFE, 0x0CEB}, {0x0CFF, 0x0CDC},
	{0x0D77, 0x06B1}, {0x0D7A, 0x070D}, {0x0E49, 0x0CD7},
}

// fullModes are the modes a whole scene is played in: those whose rounds need none of the real map's own objects, and Lucioball, whose
// scenes have theirs.
var fullModes = []uint64{
	guidname.ModeElimination, 0x0230000000000046, guidname.ModeTeamDeathmatch, guidname.ModeDeathmatch, guidname.ModeLucioball, 0x0230000000000070,
}

// freeModes are the free-for-all modes: Deathmatch and Bounty Hunter.
var freeModes = []uint64{guidname.ModeDeathmatch, 0x0230000000000070}

const fewest = 12

type quiet struct{}

func (quiet) Infof(string, ...any)  {}
func (quiet) Warnf(string, ...any)  {}
func (quiet) Errorf(string, ...any) {}
func (quiet) Debugf(string, ...any) {}

func must[T any](v T, err error) T {
	if err != nil {
		fmt.Fprintln(os.Stderr, "menumaps:", err)
		os.Exit(1)
	}
	return v
}

func main() {
	game := os.Getenv("OW_CLIENT_EXE")
	store := must(gamedata.Load(game, os.Getenv("OPENWATCH_CACHE"), "data"))
	names := expr.NewNames(ids.Default(), roles.Default(), clientconst.Default())
	install := match.NewInstallMaps(store, names)
	maps := must(catalog.LoadGameMaps("data", install))
	temp := must(os.MkdirTemp("", "menumaps"))
	defer os.RemoveAll(temp)
	path := filepath.Join(temp, "game_path.txt")
	if err := os.WriteFile(path, []byte(game), 0o644); err != nil {
		must(0, err)
	}
	library := must(collision.NewLibrary("data", temp, path, store, quiet{}))
	first := true
	fmt.Println("{")
	for _, pair := range realMaps {
		scene, real := guidname.TypeMap|pair[0], guidname.TypeMap|pair[1]
		name, _ := maps.Name(scene)
		mode := uint64(guidname.ModeDeathmatch)
		world := library.WorldFor(scene, name, true, &mode)
		if world == nil {
			fmt.Fprintf(os.Stderr, "%04X %s: no collision\n", pair[0], name)
			continue
		}
		grounded := func(p modescript.Point) bool {
			_, ok := world.Ground(p.Position.X, p.Position.Z, p.Position.Y+1.5, p.Position.Y-3, collision.Mover)
			return ok
		}
		var modes []uint64
		for _, m := range maps.Modes(real) {
			if slices.Contains(fullModes, m) {
				modes = append(modes, m)
			}
		}
		points, whole := pointsOf(store, names, real, modes, grounded)
		if len(modes) == 0 || !whole {
			modes = slices.DeleteFunc(modes, func(m uint64) bool { return !slices.Contains(freeModes, m) })
			points, _ = pointsOf(store, names, real, modes, grounded)
			whole = false
		}
		if len(modes) == 0 || len(points) < fewest {
			fmt.Fprintf(os.Stderr, "%04X %s: %d points with ground, left out\n", pair[0], name, len(points))
			continue
		}
		if len(store.BorrowedPoints(scene)) == 0 { // the file that is written may be there already
			if own, all := pointsOf(store, names, scene, modes, grounded); len(own) >= fewest && all {
				points = nil // its own are there
			}
		}
		fmt.Fprintf(os.Stderr, "%04X %s: whole %v, %d modes, %d points borrowed\n", pair[0], name, whole, len(modes), len(points))
		if !first {
			fmt.Println(",")
		}
		first = false
		fmt.Printf(" %q: {\n  \"real\": %q,\n  \"modes\": [", guid.Format(scene), guid.Format(real))
		for i, m := range modes {
			if i > 0 {
				fmt.Print(", ")
			}
			fmt.Printf("%q", guid.Format(m))
		}
		fmt.Print("],\n  \"points\": [")
		for i, p := range points {
			if i > 0 {
				fmt.Print(", ")
			}
			fmt.Print(p)
		}
		fmt.Print("]\n }")
	}
	fmt.Println("\n}")
}

// pointsOf are the indexes of the map's spawn points in the modes that have ground, and whether all of them have.
func pointsOf(store *graph.Store, names *expr.Names, mapGUID uint64, modes []uint64, grounded func(modescript.Point) bool) ([]int, bool) {
	first, ok := store.FirstEntity(mapGUID)
	if !ok {
		return nil, false
	}
	var out []int
	whole := true
	for _, m := range modes {
		mode, ok := store.Mode(m)
		if !ok {
			continue
		}
		points := modescript.FreeSpawns(store, names, mode, mapGUID, first)
		if !slices.Contains(freeModes, m) {
			byTeam, _ := modescript.FirstSpawns(store, names, mode, mapGUID, first)
			points = slices.Concat(points, byTeam[0], byTeam[1])
		}
		for _, p := range points {
			index := int(p.Entity&^0x80000000) - first
			switch {
			case !grounded(p):
				whole = false
			case !slices.Contains(out, index):
				out = append(out, index)
			}
		}
	}
	slices.Sort(out)
	return out, whole
}

// SPDX-FileCopyrightText: Copyright (C) 2026 OpenWatch Team
// SPDX-License-Identifier: LicenseRef-OpenWatch-Snapshot-1.0

package catalog

import (
	"encoding/json"
	"fmt"
	"path/filepath"

	"openwatch/internal/guid"
	"openwatch/internal/jsonx"
)

// MenuMap is a menu scene that is played as a map (data/menu_maps_174.json, made by tools/menumaps): a version of a real map whose ground
// holds enough of that map's spawn points. That it is played is the server's own rule.
type MenuMap struct {
	GUID, Real uint64
	Modes      []uint64 // those of the real map's modes that work there
	// Points are the placeables of the real map's chunk that are spawn points with ground under them in the scene; none for a scene
	// that has spawn points of its own.
	Points []int
}

// LoadMenuMaps reads the menu scenes that are played as maps; none when the file is missing.
func LoadMenuMaps(dataDir string) ([]MenuMap, error) {
	var table jsonx.Object
	if _, err := jsonx.ReadFile(filepath.Join(dataDir, "menu_maps_174.json"), &table); err != nil {
		return nil, err
	}
	var out []MenuMap
	for _, item := range table {
		var entry struct {
			Real   string   `json:"real"`
			Modes  []string `json:"modes"`
			Points []int    `json:"points"`
		}
		if err := json.Unmarshal(item.Value, &entry); err != nil {
			return nil, fmt.Errorf("menu map %s: %w", item.Key, err)
		}
		menu := MenuMap{Points: entry.Points}
		var err error
		if menu.GUID, err = guid.Parse(item.Key); err != nil {
			return nil, fmt.Errorf("menu map %s: %w", item.Key, err)
		}
		if menu.Real, err = guid.Parse(entry.Real); err != nil {
			return nil, fmt.Errorf("menu map %s: %w", item.Key, err)
		}
		for _, text := range entry.Modes {
			mode, err := guid.Parse(text)
			if err != nil {
				return nil, fmt.Errorf("menu map %s: %w", item.Key, err)
			}
			menu.Modes = append(menu.Modes, mode)
		}
		out = append(out, menu)
	}
	return out, nil
}

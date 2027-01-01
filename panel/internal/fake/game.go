package fake

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// gameActs are what an agent from 0.4.0 on can do for an admin, beside the acts for profiles.
var gameActs = []string{"match", "match.set", "card", "card.maps", "card.only", "card.reset", "maps", "map", "map.set", "queue.accuracy",
	"arcade", "arcade.set", "arcade.reset", "season", "season.set", "economy.status", "economy.set", "reward.code.list", "reward.code.create", "reward.code.revoke"}

// game is the part of the server that says what players can play. Every name is made up.
type game struct {
	players int
	forced  string // a map's GUID
	cards   []*card
	slots   map[int]string // what an operator put into the Arcade; empty: nothing
	season  int
	mode    string
	xp      float64
	codes   []map[string]any
}

type card struct {
	id, name, shown string
	competitive     bool
	size            int // of a team
	players         int
	fill            bool
	pairs           []*pair
	usual           []bool // which pairs are on by default
}

type pair struct {
	Map      string `json:"map"`
	MapName  string `json:"map_name"`
	Mode     string `json:"mode"`
	ModeName string `json:"mode_name"`
	On       bool   `json:"on"`
	Why      string `json:"why,omitempty"`
}

var gameMaps = []string{"Map A", "Map B", "Map C", "Map D", "Map E", "Map F", "Map G", "Map H"}

func mapID(i int) string  { return fmt.Sprintf("0x0800%012X", i+1) }
func modeID(i int) string { return fmt.Sprintf("0x0230%012X", i+1) }

func newGame() *game {
	g := &game{slots: map[int]string{}, season: 32, mode: "sandbox", xp: 1}
	g.codes = []map[string]any{{"code": "OLD-CODE", "label": "opening night", "status": "active", "uses": 31, "max_uses": 100, "per_account_limit": 1, "grants": map[string]any{"credits": 500, "boxes": map[string]int{"Standard": 2}}}}
	for i, c := range []struct {
		name, shown string
		competitive bool
		size        int
		maps, modes int
	}{{"Casual", "always", false, 6, 8, 2}, {"Ranked", "never", true, 6, 6, 2}, {"Duel", "always", false, 1, 4, 1}, {"Mystery", "daily", false, 6, 8, 1}, {"Festival Brawl", "event:Event A", false, 4, 2, 1}, {"", "never", false, 3, 2, 1}} {
		v := &card{id: fmt.Sprintf("0x0630%012X", i+1), name: c.name, shown: c.shown, competitive: c.competitive, size: c.size}
		for m := range c.maps {
			mode := m % c.modes
			v.pairs = append(v.pairs, &pair{Map: mapID(m), MapName: gameMaps[m], Mode: modeID(mode), ModeName: fmt.Sprintf("Mode %d", mode+1), On: m != 5})
			v.usual = append(v.usual, m != 5)
		}
		g.cards = append(g.cards, v)
	}
	g.cards[0].pairs[7].Why, g.cards[0].pairs[7].On, g.cards[0].usual[7] = "the server has no navigation data for it", false, false
	return g
}

func (c *card) row(fields string) map[string]any {
	on, changed := 0, false
	for i, p := range c.pairs {
		if p.On {
			on++
		}
		changed = changed || p.On != c.usual[i]
	}
	row := map[string]any{"card": c.id, "name": c.name, "players_to_start": c.players, "fill_running": c.fill, "pairs_on": on, "pairs": len(c.pairs), "changed": changed}
	if fields != "" {
		seen, modes := map[string]bool{}, []map[string]any{}
		for _, p := range c.pairs {
			if !seen[p.Mode] {
				seen[p.Mode] = true
				modes = append(modes, map[string]any{"mode": p.Mode, "name": p.ModeName, "team_sizes": []int{c.size, c.size}, "pairs": 1})
			}
		}
		row["competitive"], row["shown"], row["modes"] = c.competitive, c.shown, modes
	}
	return row
}

func (g *game) force(message bool) map[string]any {
	res := map[string]any{"map": "none", "guid": "", "forced": false, "cannot_play": []any{}}
	if g.forced != "" {
		misfits := []map[string]string{}
		for _, c := range g.cards {
			if !slices.ContainsFunc(c.pairs, func(p *pair) bool { return p.Map == g.forced && p.Why == "" }) {
				misfits = append(misfits, map[string]string{"card": c.id, "name": c.name})
			}
		}
		i, _ := strconv.ParseInt(g.forced[6:], 16, 64)
		res = map[string]any{"map": gameMaps[i-1], "guid": g.forced, "forced": true, "cannot_play": misfits}
	}
	if message {
		res["message"] = "done"
	}
	return res
}

// perform answers the acts on the game's rules. ok is false for every other act.
func (g *game) perform(name string, in map[string]string) (res any, err error, ok bool) {
	var c *card
	if id := in["card"]; id != "" && (strings.HasPrefix(name, "card") || name == "match.set") {
		at := slices.IndexFunc(g.cards, func(v *card) bool { return v.id == id })
		if at < 0 {
			return nil, fmt.Errorf("no card %s", id), true
		}
		c = g.cards[at]
	}
	switch name {
	case "match":
		own := []map[string]any{}
		for _, c := range g.cards {
			if c.players > 0 || c.fill {
				own = append(own, c.row(""))
			}
		}
		return map[string]any{"players_to_start": g.players, "cards": own}, nil, true
	case "match.set":
		n, err := strconv.Atoi(in["players"])
		if err != nil || n < 0 || n > 64 {
			return nil, fmt.Errorf("players is %q, not a whole number from 0 to 64", in["players"]), true
		}
		if c == nil {
			g.players = n
			return map[string]any{"players_to_start": n, "cards": []any{}, "message": "done"}, nil, true
		}
		if in["fill"] == "" { // as the agent does
			return nil, fmt.Errorf("the act %q needs fill, on or off, with a card", name), true
		}
		c.players, c.fill = n, in["fill"] == "on"
		return map[string]any{"card": c.id, "name": c.name, "players_to_start": n, "fill_running": c.fill, "message": "done"}, nil, true
	case "card":
		if c != nil {
			return map[string]any{"card": c.row(""), "pairs": c.pairs}, nil, true
		}
		rows := []map[string]any{}
		for _, c := range g.cards {
			rows = append(rows, c.row(in["fields"]))
		}
		return map[string]any{"cards": rows}, nil, true
	case "card.maps", "card.only":
		n, state := 0, in["state"]
		for _, p := range c.pairs {
			if in["mode"] != "" && p.Mode != in["mode"] {
				continue
			}
			switch {
			case name == "card.only":
				p.On = p.Map == in["map"]
				state = "on"
			case in["map"] == "all" && p.Why == "" || p.Map == in["map"]:
				if p.Why != "" && state == "on" {
					return nil, fmt.Errorf("%s cannot be switched on: %s", p.MapName, p.Why), true
				}
				p.On = state == "on"
			default:
				continue
			}
			n++
		}
		if n == 0 {
			return nil, fmt.Errorf("the card has no such map"), true
		}
		if name == "card.only" {
			return map[string]any{"card": c.id, "on": true, "message": c.name + " plays one map"}, nil, true
		}
		return map[string]any{"card": c.id, "on": state == "on", "message": fmt.Sprintf("%s: %d maps switched %s", c.name, n, state)}, nil, true
	case "card.reset":
		for i, p := range c.pairs {
			p.On = c.usual[i]
		}
		return map[string]any{"card": c.id, "on": false, "message": c.name + " plays its own maps again"}, nil, true
	case "maps":
		rows := []map[string]any{{"guid": "0x0800000000000FFF", "name": "A menu", "modes": []any{}}}
		for i, m := range gameMaps {
			rows = append(rows, map[string]any{"guid": mapID(i), "name": m, "modes": []map[string]string{{"mode": modeID(0), "name": "Mode 1"}}})
		}
		return map[string]any{"maps": rows}, nil, true
	case "map":
		return g.force(false), nil, true
	case "map.set":
		if g.forced = in["map"]; g.forced == "none" {
			g.forced = ""
		}
		return g.force(true), nil, true
	case "arcade":
		return g.arcade(), nil, true
	case "arcade.set":
		n, _ := strconv.Atoi(in["slot"])
		name := ""
		if in["group"] == g.cards[0].id || in["group"] == g.cards[1].id {
			return nil, fmt.Errorf("this card has a place of its own beside the Arcade's slots"), true
		}
		for _, c := range g.cards {
			if c.id == in["group"] {
				name = c.name
			}
		}
		if g.slots[n] = in["group"]; in["group"] == "none" {
			g.slots[n] = ""
		}
		return map[string]any{"slot": n, "name": name, "pushed": 3, "message": "done"}, nil, true
	case "arcade.reset":
		if n, _ := strconv.Atoi(in["slot"]); n > 0 {
			delete(g.slots, n)
		} else {
			clear(g.slots)
		}
		return map[string]any{"message": "done"}, nil, true
	case "season":
		choices := []map[string]any{}
		for n := 28; n <= 34; n++ {
			record := "data"
			if n > 32 {
				record = "none"
			}
			choices = append(choices, map[string]any{"season": n, "name": fmt.Sprintf("Season %d", n), "record": record, "current": n == g.season})
		}
		return map[string]any{"season": map[string]any{"season": g.season, "card": map[string]string{"card": g.cards[1].id}, "plays": true}, "default": 32, "choices": choices}, nil, true
	case "season.set":
		n, _ := strconv.Atoi(in["season"])
		if n < 28 || n > 32 {
			return nil, fmt.Errorf("season %d cannot be chosen", n), true
		}
		g.season = n
		return map[string]any{"message": "done"}, nil, true
	case "economy.status", "economy.set":
		if in["mode"] != "" {
			g.mode = in["mode"]
		}
		if in["xp_multiplier"] != "" {
			g.xp, _ = strconv.ParseFloat(in["xp_multiplier"], 64)
		}
		return map[string]any{"mode": g.mode, "xp_multiplier": g.xp}, nil, true
	case "reward.code.list":
		return map[string]any{"codes": g.codes}, nil, true
	case "reward.code.create":
		n := func(key string) int { v, _ := strconv.Atoi(in[key]); return v }
		for _, c := range g.codes {
			if c["code"] == in["code"] {
				return nil, fmt.Errorf("the reward code already exists"), true
			}
		}
		made := map[string]any{"code": in["code"], "label": in["label"], "status": "active", "uses": 0, "max_uses": n("max_uses"), "per_account_limit": n("per_account_limit"),
			"grants": map[string]any{"credits": n("credits"), "comp_points": n("comp_points"), "league_tokens": n("league_tokens")}}
		if b := n("boxes"); b > 0 {
			made["grants"].(map[string]any)["boxes"] = map[string]int{"Standard": b}
		}
		g.codes = append(g.codes, made)
		return made, nil, true
	case "reward.code.revoke":
		for _, c := range g.codes {
			if c["code"] == in["code"] {
				c["status"] = "revoked"
				return c, nil, true
			}
		}
		return nil, fmt.Errorf("there is no such code"), true
	case "queue.accuracy":
		return map[string]any{"queue_accuracy": []map[string]any{{"card": g.cards[1].id, "card_name": "Ranked", "pick": "tank", "pass": false, "players": 34, "shown_s": 150, "waited_s": 210, "bias_s": 60}}}, nil, true
	}
	return nil, nil, false
}

// arcade has two slots of the game's own, and five empty ones.
func (g *game) arcade() map[string]any {
	usual := map[int]*card{1: g.cards[3], 2: g.cards[4]}
	slots, at := []map[string]any{}, map[string]int{}
	for n := 1; n <= 7; n++ {
		own, row := usual[n], map[string]any{"slot": n, "why": "none", "plays": false}
		show := func(id string) {
			for _, c := range g.cards {
				if c.id == id {
					row["group"], row["name"], row["plays"] = c.id, c.name, true
					at[id] = n
				}
			}
		}
		if own != nil {
			row["why"] = "daily-rotating"
		}
		if id, chosen := g.slots[n]; chosen {
			row["why"] = "operator"
			if own != nil {
				row["own"] = map[string]string{"card": own.id, "name": own.name}
			}
			show(id)
		} else if own != nil {
			show(own.id)
		}
		slots = append(slots, row)
	}
	can := []map[string]any{}
	for _, c := range g.cards[2:] { // the first two have places of their own in the menu
		can = append(can, map[string]any{"group": c.id, "name": c.name, "source": "card", "available": c.name != "", "why": "", "slot": at[c.id], "plays": true})
	}
	return map[string]any{"account": "template", "event": "off", "capacity": 7, "slots": slots, "candidates": can}
}

// changes gives what differs from a new server.
func (g *game) changes(settings map[string]string, limit int) map[string]any {
	var forced any
	if g.forced != "" {
		f := g.force(false)
		forced = map[string]any{"map": g.forced, "name": f["map"], "cannot_play": f["cannot_play"]}
	}
	cards, arcade, set := []map[string]any{}, []map[string]any{}, []map[string]any{}
	for _, c := range g.cards {
		if row := c.row(""); c.players > 0 || c.fill || row["changed"] == true {
			row["pairs_changed"] = row["changed"]
			cards = append(cards, row)
		}
	}
	for n := 1; n <= 7; n++ {
		if id, ok := g.slots[n]; ok {
			row := map[string]any{"slot": n}
			for _, c := range g.cards {
				if c.id == id {
					row["name"] = c.name
				}
			}
			arcade = append(arcade, row)
		}
	}
	for k, v := range settings {
		if v != "" {
			set = append(set, map[string]any{"name": k, "value": v})
		}
	}
	season := g.season
	if season == 32 {
		season = 0
	}
	return map[string]any{"forced_map": forced, "players_to_start": g.players, "settings": set, "cards": cards, "arcade": arcade, "competitive_season": season, "login_limit": limit}
}

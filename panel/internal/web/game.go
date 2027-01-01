package web

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"github.com/aethyriion/aethyrwatch/panel/internal/hub"
	"github.com/aethyriion/aethyrwatch/panel/internal/store"
	"github.com/aethyriion/aethyrwatch/panel/internal/wire"
)

// What players can play: the queues of the Play menu, their maps, and how many players start a match.

// maxPlayers is the most that the server takes as the number of players who start a match.
const maxPlayers = 64

var (
	objectID    = regexp.MustCompile(`^0x[0-9A-Fa-f]{16}$`)
	errOldRules = errors.New("this game server's agent is too old for this: the server needs agent 0.4.0 first")
)

// old refuses what an agent from before 0.4.0 would refuse with a text that helps nobody.
func old(v *hub.View) error {
	if !v.Game && v.State != hub.Offline && v.State != hub.TooNew {
		return errOldRules
	}
	return nil
}

// rules wraps the actions on the game's rules.
func rules(build func(*input) (*call, error)) action {
	return action{wire.Admin, func(in *input, v *hub.View) (*call, error) {
		if err := old(v); err != nil {
			return nil, err
		}
		return build(in)
	}}
}

// game wraps the pages that only read.
func (s *Server) game(read func(w http.ResponseWriter, r *http.Request, who *store.Session) error) signedIn {
	return func(w http.ResponseWriter, r *http.Request, who *store.Session) error {
		v, err := s.view(r, who.Role)
		if err != nil {
			return err
		}
		if err := old(v); err != nil {
			return problem{http.StatusConflict, err.Error()}
		}
		return read(w, r, who)
	}
}

// queue is a card of the Play menu.
type queue struct {
	Card           string `json:"card"`
	Name           string `json:"name"`
	PlayersToStart int    `json:"players_to_start"` // 0: the server-wide number counts
	FillRunning    bool   `json:"fill_running"`
	PairsOn        int    `json:"pairs_on"`
	Pairs          int    `json:"pairs"`
	Changed        bool   `json:"changed"`
	Competitive    bool   `json:"competitive"`
	Shown          string `json:"shown"`  // in the Arcade: always, daily, event:NAMES or never
	Season         bool   `json:"season"` // it is the competitive queue of the season that runs, which has its own place in the menu
	Modes          wire.Handful[struct {
		Mode      string            `json:"mode"`
		Name      string            `json:"name"`
		TeamSizes wire.Handful[int] `json:"team_sizes"`
	}] `json:"modes"`
}

type starts struct {
	PlayersToStart int `json:"players_to_start"`
	Cards          wire.Table[struct {
		Card           string `json:"card"`
		PlayersToStart int    `json:"players_to_start"`
		FillRunning    bool   `json:"fill_running"`
	}] `json:"cards"`
}

type forced struct {
	Map        string `json:"map"` // a name, or none
	GUID       string `json:"guid"`
	Forced     bool   `json:"forced"`
	CannotPlay wire.Table[struct {
		Card string `json:"card"`
		Name string `json:"name"`
	}] `json:"cannot_play"`
}

var withMisfits = map[string]string{"fields": "cannot_play"}

func (s *Server) queues(w http.ResponseWriter, r *http.Request, who *store.Session) error {
	var all starts
	var cards struct {
		Cards wire.Table[queue] `json:"cards"`
	}
	var maps struct {
		Maps wire.Table[struct {
			GUID  string `json:"guid"`
			Name  string `json:"name"`
			Modes wire.Handful[struct {
				Name string `json:"name"`
			}] `json:"modes"`
		}] `json:"maps"`
	}
	var now forced
	var waits struct {
		Rows wire.Table[struct {
			Card    string `json:"card"`
			Name    string `json:"card_name"`
			Pick    string `json:"pick"`
			Pass    bool   `json:"pass"`
			Players int    `json:"players"`
			Shown   int    `json:"shown_s"`
			Waited  int    `json:"waited_s"`
		}] `json:"queue_accuracy"`
	}
	for _, q := range []struct {
		act  string
		args map[string]string
		into any
	}{
		{"match", nil, &all},
		{"card", map[string]string{"fields": "modes,competitive,shown"}, &cards},
		{"maps", map[string]string{"fields": "modes"}, &maps},
		{"map", withMisfits, &now},
		{"queue.accuracy", nil, &waits},
	} {
		if err := s.ask(r, who, q.act, q.args, q.into); err != nil {
			return err
		}
	}
	// Without the season the page is still good, only the competitive queues are then among the others.
	var season seasons
	_ = s.ask(r, who, "season", nil, &season)
	for i := range cards.Cards {
		c := &cards.Cards[i]
		c.Season = c.Card != "" && (c.Card == season.Season.Card.Card || c.Card == season.Season.Open.Card)
	}
	type place struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	can := []place{} // a map that no queue plays, such as a menu's background, would be refused
	for _, m := range maps.Maps {
		if len(m.Modes) > 0 {
			can = append(can, place{m.GUID, m.Name})
		}
	}
	return reply(w, map[string]any{"players_to_start": all.PlayersToStart, "queues": cards.Cards, "maps": can, "forced": now, "waits": waits.Rows})
}

func (s *Server) queueMaps(w http.ResponseWriter, r *http.Request, who *store.Session) error {
	card := r.PathValue("card")
	if !objectID.MatchString(card) {
		return problem{http.StatusNotFound, "there is no such queue"}
	}
	var got struct {
		Pairs wire.Table[struct {
			Map        string `json:"map"`
			MapName    string `json:"map_name"`
			Mode       string `json:"mode"`
			ModeName   string `json:"mode_name"`
			On         bool   `json:"on"`
			Unplayable bool   `json:"unplayable"`
			Why        string `json:"why"`
		}] `json:"pairs"`
	}
	if err := s.ask(r, who, "card", map[string]string{"card": card}, &got); err != nil {
		return err
	}
	return reply(w, map[string]any{"pairs": got.Pairs})
}

func players(n int) string {
	if n == 0 {
		return "full teams"
	}
	return strconv.Itoa(n)
}

func onOff(on bool) string {
	if on {
		return "on"
	}
	return "off"
}

// setPlayers sets how many players who wait start a match: for every queue, or for one of them.
func setPlayers(in *input) (*call, error) {
	if in.Players == nil {
		return nil, errors.New("the number of players is missing")
	}
	n := *in.Players
	bad := number("players", n, 0, maxPlayers)
	args := map[string]string{"players": strconv.Itoa(n)}
	if in.Card == "" {
		c := act("match.set", args, "Set the players who start a match to "+players(n), "")
		c.look = func(read reader) func(json.RawMessage) string {
			var was starts
			if read.act("match", nil, &was) != nil {
				return nil
			}
			return func(json.RawMessage) string {
				return "Changed the players who start a match from " + players(was.PlayersToStart) + " to " + players(n)
			}
		}
		return c, bad
	}
	if !objectID.MatchString(in.Card) {
		return nil, errors.New("there is no such queue")
	}
	// Without fill the server would turn that rule off.
	args["card"], args["fill"] = in.Card, onOff(in.On)
	say := func(n int) string {
		if n == 0 {
			return "the server's number"
		}
		return strconv.Itoa(n)
	}
	c := act("match.set", args, "Set the players who start a match in one queue to "+say(n), "")
	c.look = func(read reader) func(json.RawMessage) string {
		var all starts
		if read.act("match", nil, &all) != nil {
			return nil
		}
		was, fill := 0, false // a queue that is not listed has nothing of its own
		for _, v := range all.Cards {
			if strings.EqualFold(v.Card, in.Card) {
				was, fill = v.PlayersToStart, v.FillRunning
			}
		}
		return func(raw json.RawMessage) string {
			return fmt.Sprintf("Changed the queue %s: players who start a match from %s to %s, joining running matches from %s to %s", named(raw, in.Card), say(was), say(n), onOff(fill), onOff(in.On))
		}
	}
	return c, bad
}

// named takes the name of a queue from the server's answer. Some have none.
func named(raw json.RawMessage, otherwise string) string {
	var v struct {
		Name string `json:"name"`
	}
	if json.Unmarshal(raw, &v) != nil || v.Name == "" {
		return otherwise
	}
	return wire.Clip(v.Name, 100)
}

// told takes the sentence in which the server says what it changed.
func told(raw json.RawMessage) string {
	var v struct {
		Message string `json:"message"`
	}
	_ = json.Unmarshal(raw, &v)
	return wire.Clip(v.Message, 300)
}

// onQueue is for the acts on one queue's maps.
func onQueue(in *input, name, text string, args map[string]string) (*call, error) {
	if !objectID.MatchString(in.Card) {
		return nil, errors.New("there is no such queue")
	}
	args["card"] = in.Card
	if in.Mode != "" {
		if !objectID.MatchString(in.Mode) {
			return nil, errors.New("there is no such game mode")
		}
		args["mode"] = in.Mode
	}
	c := act(name, args, text, "")
	c.done = told
	return c, nil
}

func switchMaps(in *input) (*call, error) {
	if in.Map != "all" && !objectID.MatchString(in.Map) {
		return nil, errors.New("there is no such map")
	}
	return onQueue(in, "card.maps", "Switched maps of a queue "+onOff(in.On), map[string]string{"map": in.Map, "state": onOff(in.On)})
}

func onlyMap(in *input) (*call, error) {
	if !objectID.MatchString(in.Map) {
		return nil, errors.New("there is no such map")
	}
	return onQueue(in, "card.only", "Left a queue one map", map[string]string{"map": in.Map})
}

func resetMaps(in *input) (*call, error) {
	in.Mode = ""
	return onQueue(in, "card.reset", "Gave a queue its own maps again", map[string]string{})
}

// forceMap makes every queue play one map, or none again.
func forceMap(in *input) (*call, error) {
	text := "Forced one map on every queue"
	if in.Map == "none" {
		text = "Let every queue play its own maps again"
	} else if !objectID.MatchString(in.Map) {
		return nil, errors.New("there is no such map")
	}
	c := act("map.set", map[string]string{"map": in.Map, "fields": "cannot_play"}, text, "")
	c.done = func(raw json.RawMessage) string {
		var is forced
		if json.Unmarshal(raw, &is) != nil || !is.Forced {
			return ""
		}
		return "Forced the map " + wire.Clip(is.Map, 100) + " on every queue that can play it"
	}
	return c, nil
}

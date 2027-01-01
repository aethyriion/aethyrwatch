package web

import (
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/aethyriion/aethyrwatch/panel/internal/hub"
	"github.com/aethyriion/aethyrwatch/panel/internal/store"
	"github.com/aethyriion/aethyrwatch/panel/internal/wire"
)

// What reaches every player at once: levels and ranks of all accounts, and the server's own switches.

// choice is what a switch can be, and how the audit log says it.
type choice struct {
	Value string `json:"value"` // empty: the server's default
	Text  string `json:"text"`
}

// toggle is a switch of the game server that the panel offers. The agent has the same list (agent/internal/policy) and refuses
// the others: they log what players do, name files and addresses, or let shots go where nobody aimed.
type toggle struct {
	Name    string   `json:"name"`
	Title   string   `json:"title"`
	Text    string   `json:"text"`
	Test    bool     `json:"test"` // it spoils real matches
	Choices []choice `json:"choices"`
}

func onOffSwitch(name, title, text string, test bool) toggle {
	return toggle{name, title, text, test, []choice{{"", "off"}, {"on", "on"}}}
}

var toggles = []toggle{
	onOffSwitch("OW174_GOD_MODE", "Players cannot be hurt", "No player's hero takes damage. Bots do.", true),
	onOffSwitch("OW174_NO_DAMAGE", "Hits do no damage", "Hits count, but nobody loses health.", true),
	onOffSwitch("OW174_NO_COMBAT_MODS", "No boosts or reductions", "Nothing raises or lowers damage and healing.", true),
	onOffSwitch("OW174_NO_COMMS", "No communication wheel", "No wheel, no voice lines and no loadout in a match.", true),
	onOffSwitch("OW174_NO_REPLAYS", "No replays", "Matches that are made while it is on have no replay.", false),
	onOffSwitch("OW174_FOG", "Hide enemies from wallhacks", "A game is not told where an enemy is that its player can neither see nor hear. OpenWatch calls this an experiment.", false),
	{"OW174_REWIND_CAP", "Help for slow connections", "How far back a shot may look for where the target was on the shooter's screen.", false, []choice{{"", "the usual 250 ms"}, {"150", "150 ms"}, {"200", "200 ms"}, {"off", "no limit"}}},
	{"OW174_COMMAND_LEAD", "Wait for late input", "Frames that a player's input is kept, so that an uneven connection moves evenly.", false, []choice{{"", "none"}, {"1", "1 frame"}, {"2", "2 frames"}}},
	{"OW174_SHOWN_DELAY", "Smooth other players", "Frames that the others are shown late, so that they do not stutter.", false, []choice{{"", "the usual"}, {"0", "none"}, {"1", "1 frame"}, {"2", "2 frames"}, {"3", "3 frames"}}},
	{"OW174_RESTART", "Restart of a custom game", "Whether the players load again.", false, []choice{{"", "the usual"}, {"leave:500", "load again, half a second later"}, {"inplace", "no loading"}}},
	{"OW174_WORKSHOP_FETCH", "Workshop codes from the internet", "Whether Import Code asks workshop.codes.", false, []choice{{"", "allowed"}, {"off", "not allowed"}}},
}

func (s *Server) switches(w http.ResponseWriter, r *http.Request, who *store.Session) error {
	var all struct {
		Settings wire.Few[struct{ Name, Value string }] `json:"settings"`
	}
	if err := s.ask(r, who, "settings", nil, &all); err != nil {
		return err
	}
	value := map[string]string{}
	for _, v := range all.Settings {
		value[v.Name] = v.Value
	}
	type row struct {
		toggle
		Now string `json:"now"`
	}
	list := make([]row, len(toggles))
	for i, t := range toggles {
		list[i] = row{t, wire.Clip(value[t.Name], 100)}
	}
	return reply(w, map[string]any{"switches": list})
}

func setSwitch(in *input) (*call, error) {
	i := slices.IndexFunc(toggles, func(t toggle) bool { return t.Name == in.Kind })
	if i < 0 {
		return nil, errors.New("there is no such switch")
	}
	t := toggles[i]
	n := slices.IndexFunc(t.Choices, func(c choice) bool { return c.Value == in.Value })
	if n < 0 {
		return nil, errors.New("that is not one of the choices")
	}
	return setting(t.Name, in.Value, "Set the switch “"+t.Title+"” to "+t.Choices[n].Text), nil
}

// forAll wraps the acts that overwrite a value of every account. The old values are lost, so a backup comes first, and the admin
// has typed the server's name. The agent refuses them without a fresh backup too.
func forAll(build func(*input) (*call, error)) action {
	return action{wire.Admin, func(in *input, v *hub.View) (*call, error) {
		if err := errors.Join(old(v), idle(v)); err != nil {
			return nil, err
		}
		if !strings.EqualFold(strings.TrimSpace(in.To), v.Label) {
			return nil, errors.New("type the server's name, " + v.Label + ", to confirm")
		}
		c, err := build(in)
		if c != nil {
			c.backup, c.wait = true, 5*time.Minute
		}
		return c, err
	}}
}

func levelAll(in *input) (*call, error) {
	if in.Level == nil {
		return nil, errors.New("the level is missing")
	}
	return act("level.all", map[string]string{"level": strconv.Itoa(*in.Level)}, fmt.Sprintf("Set the level of every account to %d, after a backup", *in.Level), ""), number("level", *in.Level, 1, maxLevel)
}

func rankAll(in *input) (*call, error) {
	if in.Queue != "all" && !slices.Contains(queues, in.Queue) {
		return nil, errors.New("there is no such queue")
	}
	which := in.Queue
	if which == "all" {
		which = "every queue"
	}
	return act("sr.all", map[string]string{"queue": in.Queue, "sr": strconv.Itoa(in.SR)}, fmt.Sprintf("Set the SR of every account in %s to %d, after a backup", which, in.SR), ""), number("SR", in.SR, 1, maxSR)
}

var actName = regexp.MustCompile(`^[a-z][a-z0-9.-]{0,60}$`)

// gameAudit gives the end of the game server's own audit log. It has what admins did inside the game, and what the panel asked for.
// Of an act's arguments only the account goes on: others can be a code, an address or a text.
func (s *Server) gameAudit(w http.ResponseWriter, r *http.Request, who *store.Session) error {
	var log struct {
		Total   int `json:"total"`
		Entries wire.Table[struct {
			Seq   int            `json:"seq"`
			Time  string         `json:"time"`
			Actor string         `json:"actor"`
			Act   string         `json:"act"`
			Args  map[string]any `json:"args"`
		}] `json:"entries"`
	}
	if err := s.ask(r, who, "audit.list", map[string]string{"limit": "200"}, &log); err != nil {
		return err
	}
	type row struct {
		Seq     int    `json:"seq"`
		Time    string `json:"time"`
		Actor   string `json:"actor"`
		Act     string `json:"act"`
		Account string `json:"account"`
	}
	list := make([]row, 0, len(log.Entries))
	for _, e := range slices.Backward(log.Entries) {
		v := row{Seq: e.Seq, Time: wire.Clip(e.Time, 40), Actor: wire.Clip(e.Actor, 100), Act: e.Act}
		if !actName.MatchString(v.Act) {
			v.Act = "?"
		}
		key := "account"
		if strings.HasPrefix(v.Act, "account.") {
			key = "name" // elsewhere a name is a setting's
		}
		if name, ok := e.Args[key].(string); ok && account(name) == nil {
			v.Account = name
		}
		list = append(list, v)
	}
	return reply(w, map[string]any{"total": log.Total, "entries": list})
}

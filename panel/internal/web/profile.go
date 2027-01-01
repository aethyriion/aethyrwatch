package web

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/aethyriion/aethyrwatch/panel/internal/hub"
	"github.com/aethyriion/aethyrwatch/panel/internal/store"
	"github.com/aethyriion/aethyrwatch/panel/internal/wire"
)

// What a player has: the level, balances, loot boxes, ratings, items and the event. OpenWatch's docs/ADMIN-PROTOCOL.md has the
// acts and their limits.

const (
	maxLevel   = 9999
	maxBalance = 1<<31 - 1
	maxBoxes   = 1000 // in one act
	maxSR      = 5000
)

type boxType struct {
	ID   int    `json:"id"`
	Name string `json:"name"`
}

// boxTypes are the server's (server/internal/catalog/boxes.go).
var boxTypes = []boxType{{0, "Standard"}, {1, "Summer Games"}, {2, "Halloween Terror"}, {3, "Winter Wonderland"}, {4, "Lunar New Year"}, {5, "Archives"},
	{6, "Anniversary"}, {7, "Golden"}, {9, "Legendary Anniversary"}, {10, "Wrecking Ball"}, {12, "Legendary"}}

// itemKinds are the kinds of items, as the acts take them, and what the audit log calls them.
var itemKinds = map[string]string{"skin": "skins", "weapon-skin": "weapon skins", "highlight-intro": "highlight intros", "victory-pose": "victory poses", "emote": "emotes",
	"voice-line": "voice lines", "spray": "sprays", "icon": "icons", "frame": "frames"}

var queues = []string{"tank", "damage", "support", "open"}

type balance struct {
	Level        int `json:"level"`
	Credits      int `json:"credits"`
	CompPoints   int `json:"comp_points"`
	LeagueTokens int `json:"league_tokens"`
	Boxes        wire.Handful[struct {
		Type  int    `json:"type"`
		Name  string `json:"name"`
		Count int    `json:"count"`
	}] `json:"boxes"`
}

func (b *balance) boxes(id int) int {
	for _, v := range b.Boxes {
		if v.Type == id {
			return v.Count
		}
	}
	return 0
}

type rank struct {
	Season  int            `json:"season"`
	Ratings map[string]int `json:"ratings"`
}

// reader asks the agent for something, for the person who changes it.
type reader func(action string, args, into any) error

func (read reader) act(name string, args map[string]string, into any) error {
	return read("act", wire.Act{Act: name, Args: args}, into)
}

var errGone = errors.New("the server has no account with that name")

// has reads what an account has and its event. The act gives all accounts, and there is none for a single one.
func (read reader) has(name string) (*balance, string, error) {
	var list wire.Few[struct {
		Name    string          `json:"name"`
		Event   string          `json:"event"`
		Balance json.RawMessage `json:"balance"` // read for the one account only
	}]
	if err := read.act("accounts", map[string]string{"fields": "balance,event"}, &list); err != nil {
		return nil, "", err
	}
	for _, v := range list {
		if v.Name == name {
			var has *balance
			if err := json.Unmarshal(v.Balance, &has); err != nil || has == nil {
				return nil, "", errors.New("the server does not say what this account has")
			}
			return has, v.Event, nil
		}
	}
	return nil, "", errGone
}

func (read reader) rank(name string) (r rank, err error) {
	err = read("account.rank", map[string]string{"name": name}, &r)
	return r, err
}

func (s *Server) profile(w http.ResponseWriter, r *http.Request, who *store.Session) error {
	v, err := s.view(r, who.Role)
	if err != nil {
		return err
	}
	name := r.PathValue("name")
	if err := account(name); err != nil {
		return problem{http.StatusBadRequest, err.Error()}
	}
	if v.State != hub.Offline && v.State != hub.TooNew && !v.Profiles {
		return problem{http.StatusConflict, errOldAgent.Error()}
	}
	read := s.reader(r.Context(), v.Name, who, 20*time.Second)
	var (
		has    *balance
		event  string
		sr     rank
		heroes struct {
			Heroes wire.Few[struct {
				GUID string `json:"guid"`
				Name string `json:"name"`
			}] `json:"heroes"`
		}
		events wire.Few[struct {
			Name      string `json:"name"`
			Available bool   `json:"available"`
		}]
		errs [4]error
		wg   sync.WaitGroup
	)
	wg.Go(func() { has, event, errs[0] = read.has(name) })
	wg.Go(func() { sr, errs[1] = read.rank(name) })
	wg.Go(func() { errs[2] = read.act("heroes", nil, &heroes) })
	wg.Go(func() { errs[3] = read.act("events", nil, &events) })
	wg.Wait()
	for _, err := range errs {
		if errors.Is(err, errGone) {
			return problem{http.StatusNotFound, err.Error()}
		}
		if err != nil {
			return refusal(err)
		}
	}
	ratings := map[string]int{}
	for _, q := range queues {
		if n := sr.Ratings[q]; n > 0 {
			ratings[q] = n
		}
	}
	// The robots are heroes too, and some share a name. The server takes no name that fits two heroes, so those go by their GUID.
	type hero struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	named := map[string]int{}
	for _, h := range heroes.Heroes {
		named[h.Name]++
	}
	all, can := []hero{}, []string{}
	for _, h := range heroes.Heroes {
		if named[h.Name] > 1 {
			all = append(all, hero{h.GUID, h.Name + " (" + h.GUID[max(0, len(h.GUID)-3):] + ")"})
		} else {
			all = append(all, hero{h.Name, h.Name})
		}
	}
	slices.SortFunc(all, func(a, b hero) int { return strings.Compare(a.Name, b.Name) })
	for _, e := range events {
		if e.Available {
			can = append(can, e.Name)
		}
	}
	return reply(w, map[string]any{"has": has, "event": event, "season": sr.Season, "ratings": ratings, "heroes": all, "events": can, "box_types": boxTypes})
}

var errOldAgent = errors.New("this game server's agent is too old to edit profiles: the server needs a new machine first")

// edit wraps the actions on a profile: an older agent would refuse them with a text that helps nobody.
func edit(build func(*input) (*call, error)) action {
	return action{wire.Admin, func(in *input, v *hub.View) (*call, error) {
		if err := account(in.Name); err != nil {
			return nil, err
		}
		if !v.Profiles && v.State != hub.Offline && v.State != hub.TooNew {
			return nil, errOldAgent
		}
		return build(in)
	}}
}

func number(what string, n, low, high int) error {
	if n < low || n > high {
		return fmt.Errorf("the %s must be a number from %d to %d", what, low, high)
	}
	return nil
}

// editBalance sets the numbers that were sent, and leaves the others alone: the player may have earned something meanwhile.
func editBalance(in *input) (*call, error) {
	args := map[string]string{"name": in.Name}
	var now []string
	var errs []error
	fields := []struct {
		arg, title string
		to         *int
		low, high  int
		of         func(*balance) int
	}{
		{"level", "level", in.Level, 1, maxLevel, func(b *balance) int { return b.Level }},
		{"credits", "credits", in.Credits, 0, maxBalance, func(b *balance) int { return b.Credits }},
		{"comp_points", "competitive points", in.CompPoints, 0, maxBalance, func(b *balance) int { return b.CompPoints }},
		{"league_tokens", "league tokens", in.LeagueTokens, 0, maxBalance, func(b *balance) int { return b.LeagueTokens }},
	}
	for _, f := range fields {
		if f.to != nil {
			errs = append(errs, number(f.title, *f.to, f.low, f.high))
			args[f.arg] = strconv.Itoa(*f.to)
			now = append(now, fmt.Sprintf("%s to %d", f.title, *f.to))
		}
	}
	if len(now) == 0 {
		return nil, errors.New("nothing was changed")
	}
	c := act("account.balance", args, "Set "+in.Name+": "+strings.Join(now, ", "), "")
	c.look = func(read reader) func(json.RawMessage) string {
		was, _, err := read.has(in.Name)
		if err != nil {
			return nil
		}
		return func(raw json.RawMessage) string {
			var is balance
			if json.Unmarshal(raw, &is) != nil {
				return ""
			}
			var parts []string
			for _, f := range fields {
				if f.to != nil {
					parts = append(parts, fmt.Sprintf("%s %d to %d", f.title, f.of(was), f.of(&is)))
				}
			}
			return "Changed " + in.Name + ": " + strings.Join(parts, ", ")
		}
	}
	return c, errors.Join(errs...)
}

func editBoxes(in *input) (*call, error) {
	at := slices.IndexFunc(boxTypes, func(b boxType) bool { return b.ID == in.BoxType })
	if at < 0 {
		return nil, errors.New("there is no such loot box")
	}
	if in.Boxes == 0 || in.Boxes < -maxBoxes || in.Boxes > maxBoxes {
		return nil, fmt.Errorf("the boxes must be a number from 1 to %d, to add or to take away", maxBoxes)
	}
	box, n := boxTypes[at], in.Boxes
	text := "Gave " + in.Name + " " + boxes(n, box.Name)
	if n < 0 {
		text = "Took " + boxes(-n, box.Name) + " from " + in.Name
	}
	// Always with a sign: a bare number would set the count.
	c := act("account.balance", map[string]string{"name": in.Name, "boxes": fmt.Sprintf("%+d", n), "box_type": strconv.Itoa(box.ID)}, text, "")
	c.done = func(raw json.RawMessage) string {
		var is balance
		if json.Unmarshal(raw, &is) != nil {
			return ""
		}
		return fmt.Sprintf("%s: %d to %d", text, is.boxes(box.ID)-n, is.boxes(box.ID))
	}
	return c, nil
}

func boxes(n int, name string) string {
	if name = strings.ToLower(name); n == 1 {
		return "1 " + name + " loot box"
	}
	return strconv.Itoa(n) + " " + name + " loot boxes"
}

func editRank(in *input) (*call, error) {
	if in.Queue != "all" && !slices.Contains(queues, in.Queue) {
		return nil, errors.New("there is no such queue")
	}
	which := in.Queue
	if which == "all" {
		which = "every queue"
	}
	c := act("account.sr", map[string]string{"name": in.Name, "queue": in.Queue, "sr": strconv.Itoa(in.SR)}, fmt.Sprintf("Set the SR of %s in %s to %d", in.Name, which, in.SR), "")
	c.look = func(read reader) func(json.RawMessage) string {
		was, err := read.rank(in.Name)
		if err != nil {
			return nil
		}
		var parts []string
		for _, q := range queues {
			if in.Queue == "all" || in.Queue == q {
				old := "none"
				if n := was.Ratings[q]; n > 0 {
					old = strconv.Itoa(n)
				}
				parts = append(parts, fmt.Sprintf("%s %s to %d", q, old, in.SR))
			}
		}
		return func(json.RawMessage) string { return "Changed the SR of " + in.Name + ": " + strings.Join(parts, ", ") }
	}
	return c, number("SR", in.SR, 1, maxSR)
}

func editBorder(in *input) (*call, error) {
	if in.Value == "off" {
		return act("account.border", map[string]string{"name": in.Name, "level": "off"}, "Gave "+in.Name+" the border of their own level", ""), nil
	}
	n, err := strconv.Atoi(in.Value)
	if err != nil {
		return nil, errors.New("the border must be a level or off")
	}
	return act("account.border", map[string]string{"name": in.Name, "level": strconv.Itoa(n)}, fmt.Sprintf("Gave %s the border of level %d", in.Name, n), ""), number("border", n, 1, maxLevel)
}

// editItems unlocks or takes away all items of a hero, of a kind, or of both.
func editItems(in *input) (*call, error) {
	args := map[string]string{"name": in.Name, "items": "all"}
	what := "every item"
	if in.Kind != "" {
		kind, ok := itemKinds[in.Kind]
		if !ok {
			return nil, errors.New("there is no such kind of item")
		}
		args["kind"], what = in.Kind, "all "+kind
	}
	switch in.Hero {
	case "":
	case "none":
		args["hero"] = "none"
		what += " outside the heroes' lists"
	default:
		if err := need("hero", in.Hero, 64); err != nil {
			return nil, err
		}
		args["hero"] = in.Hero
		what += " of " + in.Hero
	}
	name, text, did := "account.take", "Take "+what+" from "+in.Name, "Took "+what+" from "+in.Name
	if in.On {
		name, text, did = "account.give", "Unlock "+what+" for "+in.Name, "Unlocked "+what+" for "+in.Name
	}
	c := act(name, args, text, "")
	c.done = func(raw json.RawMessage) string {
		var res struct {
			Changed *int `json:"changed"`
		}
		if json.Unmarshal(raw, &res) != nil || res.Changed == nil {
			return did
		}
		return did + ": " + count(*res.Changed, "item")
	}
	return c, nil
}

func editEvent(in *input) (*call, error) {
	if in.Event == "off" {
		return act("event.set", map[string]string{"account": in.Name, "event": "off"}, "Turned the event off for "+in.Name, ""), nil
	}
	return act("event.set", map[string]string{"account": in.Name, "event": in.Event}, "Turned on the event "+in.Event+" for "+in.Name, ""), need("event", in.Event, 100)
}

func suspendRanked(in *input) (*call, error) {
	text := "for the rest of the season"
	if in.Until != "season" {
		length, err := duration(in.Until)
		if err != nil {
			return nil, err
		}
		text = "for " + length
	}
	return act("account.comp-suspend", map[string]string{"name": in.Name, "until": in.Until}, "Suspended "+in.Name+" from competitive play "+text, ""), nil
}

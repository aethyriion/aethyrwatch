package web

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"strings"
	"time"

	"github.com/aethyriion/aethyrwatch/panel/internal/hub"
	"github.com/aethyriion/aethyrwatch/panel/internal/store"
	"github.com/aethyriion/aethyrwatch/panel/internal/wire"
)

// What staff can do for one player, beside sanctions and the profile.

// letters are the texts that the game itself has, and what the audit log calls them.
var letters = map[string]string{
	"thanks": "a thank-you: a player they reported was punished", "thanks-several": "a thank-you: several players they reported were punished",
	"thanks-cheating": "a thank-you: a player they reported for cheating was punished", "chat": "a warning about abusive chat",
	"sabotage": "a warning about inactivity or sabotage", "avoid": "a warning that many players avoid them",
}

type avoid struct {
	Name  string  `json:"name"`
	Until float64 `json:"until"` // Unix time
}

// suspects are the players whose aim looks like a cheat's. Nothing happens to them by itself.
func (s *Server) suspects(w http.ResponseWriter, r *http.Request, who *store.Session) error {
	var is struct {
		Suspects wire.Table[struct {
			Name    string               `json:"name"`
			Strong  bool                 `json:"strong"`
			Signs   wire.Handful[string] `json:"signs"`
			Matches int                  `json:"matches"`
			Range   int                  `json:"range"`
			Banned  bool                 `json:"banned"`
			InLobby bool                 `json:"in_lobby"`
		}] `json:"suspects"`
	}
	if err := s.ask(r, who, "suspects", nil, &is); err != nil {
		return err
	}
	return reply(w, is)
}

func (s *Server) avoids(w http.ResponseWriter, r *http.Request, who *store.Session) error {
	name := r.PathValue("name")
	if err := account(name); err != nil {
		return problem{http.StatusBadRequest, err.Error()}
	}
	var is struct {
		Avoids wire.Handful[avoid] `json:"avoids"`
		By     wire.Table[avoid]   `json:"avoided_by"`
	}
	if err := s.ask(r, who, "account.avoids", map[string]string{"name": name}, &is); err != nil {
		return err
	}
	return reply(w, is)
}

// options gives what can be chosen for a player's challenge and side, and the maps that can be started for them.
func (s *Server) options(w http.ResponseWriter, r *http.Request, who *store.Session) error {
	var challenges wire.Table[struct {
		Name  string `json:"name"`
		Title string `json:"title"`
		Event string `json:"event"`
	}]
	var maps struct {
		Maps wire.Table[struct {
			GUID  string `json:"guid"`
			Name  string `json:"name"`
			Modes wire.Handful[struct {
				Mode string `json:"mode"`
				Name string `json:"name"`
			}] `json:"modes"`
		}] `json:"maps"`
	}
	if err := errors.Join(s.ask(r, who, "challenges", nil, &challenges), s.ask(r, who, "maps", map[string]string{"fields": "modes"}, &maps)); err != nil {
		return err
	}
	can := maps.Maps[:0]
	for _, m := range maps.Maps {
		if len(m.Modes) > 0 {
			can = append(can, m)
		}
	}
	return reply(w, map[string]any{"challenges": challenges, "maps": can})
}

// tell sends one player a line, in the chat or as a notice. Any agent knows these acts.
func tell(in *input, _ *hub.View) (*call, error) {
	name, how := "account.notice", "a notice"
	if in.Kind == "chat" {
		name, how = "account.say", "a chat line"
	} else if in.Kind != "notice" {
		return nil, errors.New("that is not one of the choices")
	}
	return act(name, map[string]string{"name": in.Name, "text": in.Text}, "Sent "+in.Name+" "+how+": "+in.Text, ""), errors.Join(account(in.Name), need("text", in.Text, 512))
}

func letter(in *input, _ *hub.View) (*call, error) {
	what, ok := letters[in.Kind]
	if !ok {
		return nil, errors.New("there is no such letter")
	}
	return act("account.letter", map[string]string{"name": in.Name, "type": in.Kind}, "Gave "+in.Name+" "+what, ""), account(in.Name)
}

func unavoid(in *input, _ *hub.View) (*call, error) {
	if in.To == "" {
		return act("account.unavoid", map[string]string{"name": in.Name}, "Ended everyone that "+in.Name+" avoids as a teammate", ""), account(in.Name)
	}
	return act("account.unavoid", map[string]string{"name": in.Name, "player": in.To}, in.Name+" no longer avoids "+in.To+" as a teammate", ""), errors.Join(account(in.Name), account(in.To))
}

// banAddresses bans, and keeps everybody out who comes from where the player signed in lately.
func banAddresses(in *input, _ *hub.View) (*call, error) {
	c := act("account.ban-ip", map[string]string{"name": in.Name, "reason": in.Reason}, "Banned "+in.Name+" and their addresses", in.Reason)
	c.done = func(raw json.RawMessage) string {
		var text string
		if json.Unmarshal(raw, &text) != nil {
			return ""
		}
		at := strings.LastIndex(text, "; ") // the sentence ends with how many addresses there were
		return "Banned " + in.Name + " and their addresses: " + wire.Clip(strings.TrimPrefix(text[max(0, at):], "; "), 100)
	}
	return c, errors.Join(account(in.Name), line("reason", in.Reason, 500, true))
}

// banAddress bars one more address of somebody who is banned. Nothing keeps the address itself, as on the game server.
func banAddress(in *input, _ *hub.View) (*call, error) {
	if _, err := netip.ParseAddr(in.Value); err != nil {
		return nil, errors.New("that is not an IP address")
	}
	return act("account.ban-address", map[string]string{"name": in.Name, "address": in.Value}, "Barred one more address of "+in.Name, ""), account(in.Name)
}

func setChallenge(in *input) (*call, error) {
	text := "Gave " + in.Name + " the hero challenge " + in.Value
	if in.Value == "off" {
		text = "Took the hero challenge of " + in.Name
	}
	return act("challenge.set", map[string]string{"account": in.Name, "challenge": in.Value}, text, ""), errors.Join(account(in.Name), need("challenge", in.Value, 100))
}

func setSide(in *input) (*call, error) {
	text, ok := map[string]string{"attack": in.Name + " always attacks now", "defend": in.Name + " always defends now", "none": in.Name + " plays either side again"}[in.Value]
	if !ok {
		return nil, errors.New("that is not one of the choices")
	}
	return act("team.set", map[string]string{"account": in.Name, "side": in.Value}, text, ""), account(in.Name)
}

// startFor starts something for one player who is in no match.
func startFor(in *input) (*call, error) {
	args := map[string]string{"account": in.Name, "what": in.Map}
	var errs []error
	text := "Started a map for " + in.Name
	switch {
	case in.Map == "practice":
		text = "Started the Practice Range for " + in.Name
	case in.Map == "tutorial":
		text = "Started the Tutorial for " + in.Name
	case !objectID.MatchString(in.Map):
		return nil, errors.New("there is no such map")
	default:
		if in.Mode != "" {
			if !objectID.MatchString(in.Mode) {
				return nil, errors.New("there is no such game mode")
			}
			args["mode"] = in.Mode
		}
		if in.Players != nil {
			errs = append(errs, number("players of a team", *in.Players, 1, 12))
			args["players"] = fmt.Sprint(*in.Players)
		}
	}
	c := act("start", args, text, "")
	c.wait = 50 * time.Second // a map that nobody played yet is read first
	return c, errors.Join(append(errs, account(in.Name))...)
}

// items lists one hero's items, or those of no hero, and which of them a player has. All heroes at once would be thousands.
func (s *Server) items(w http.ResponseWriter, r *http.Request, who *store.Session) error {
	name, hero, kind := r.PathValue("name"), r.PathValue("hero"), r.URL.Query().Get("kind")
	if err := errors.Join(account(name), need("hero", hero, 64)); err != nil {
		return problem{http.StatusBadRequest, err.Error()}
	}
	args := map[string]string{"account": name, "hero": hero}
	if kind != "" {
		if itemKinds[kind] == "" {
			return problem{http.StatusBadRequest, "there is no such kind of item"}
		}
		args["kind"] = kind
	}
	type item struct {
		GUID   string `json:"guid"`
		Name   string `json:"name"` // empty on a server without the game's files
		Rarity string `json:"rarity"`
		Owned  bool   `json:"owned"`
	}
	var is struct {
		Groups wire.Handful[struct {
			Kinds wire.Handful[struct {
				Kind  string           `json:"kind"`
				Items wire.Table[item] `json:"items"`
			}] `json:"kinds"`
		}] `json:"groups"`
	}
	if err := s.ask(r, who, "items", args, &is); err != nil {
		return err
	}
	type row struct {
		item
		Kind string `json:"kind"`
	}
	list := []row{}
	for _, g := range is.Groups {
		for _, k := range g.Kinds {
			for _, v := range k.Items {
				list = append(list, row{v, k.Kind})
			}
		}
	}
	return reply(w, map[string]any{"items": list})
}

// oneItem gives or takes a single item.
func oneItem(in *input) (*call, error) {
	if !objectID.MatchString(in.Value) {
		return nil, errors.New("there is no such item")
	}
	name, text := "account.take", "Took the item "+in.Value+" from "+in.Name
	if in.On {
		name, text = "account.give", "Gave "+in.Name+" the item "+in.Value
	}
	return act(name, map[string]string{"name": in.Name, "items": in.Value}, text, ""), account(in.Name)
}

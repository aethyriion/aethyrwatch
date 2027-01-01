package web

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/aethyriion/aethyrwatch/panel/internal/store"
	"github.com/aethyriion/aethyrwatch/panel/internal/wire"
)

// The Arcade, the season, what players earn, and what differs from a fresh server.

const arcadeSlots = 7

var rewardCode = regexp.MustCompile(`^[A-Z0-9][A-Z0-9-]{2,63}$`)

func (s *Server) arcade(w http.ResponseWriter, r *http.Request, who *store.Session) error {
	var is struct {
		Slots wire.Handful[struct {
			Slot  int    `json:"slot"`
			Group string `json:"group"`
			Name  string `json:"name"`
			Why   string `json:"why"`
			Event string `json:"event"`
			Own   *struct {
				Name string `json:"name"`
			} `json:"own"`
			Plays    bool   `json:"plays"`
			PlaysWhy string `json:"plays_why"`
		}] `json:"slots"`
		Candidates wire.Table[struct {
			Group     string `json:"group"`
			Name      string `json:"name"`
			Source    string `json:"source"`
			Available bool   `json:"available"`
			Why       string `json:"why"`
			Slot      int    `json:"slot"`
			Plays     bool   `json:"plays"`
		}] `json:"candidates"`
	}
	if err := s.ask(r, who, "arcade", nil, &is); err != nil {
		return err
	}
	return reply(w, is)
}

type seasons struct {
	Season struct {
		Season int `json:"season"`
		Card   struct {
			Card string `json:"card"`
		} `json:"card"`
		Open struct {
			Card string `json:"card"`
		} `json:"open"`
		Plays    bool   `json:"plays"`
		PlaysWhy string `json:"plays_why"`
	} `json:"season"`
	Default int `json:"default"`
	Choices wire.Table[struct {
		Season  int    `json:"season"`
		Name    string `json:"name"`
		Record  string `json:"record"` // none: it cannot be chosen
		Current bool   `json:"current"`
	}] `json:"choices"`
}

func (s *Server) season(w http.ResponseWriter, r *http.Request, who *store.Session) error {
	var is seasons
	if err := s.ask(r, who, "season", nil, &is); err != nil {
		return err
	}
	return reply(w, is)
}

type economy struct {
	Mode       string  `json:"mode"` // sandbox or progression
	Multiplier float64 `json:"xp_multiplier"`
}

func (s *Server) rewards(w http.ResponseWriter, r *http.Request, who *store.Session) error {
	var is economy
	var codes struct {
		Codes wire.Table[struct {
			Code       string `json:"code"`
			Label      string `json:"label"`
			Status     string `json:"status"` // active, expired, exhausted or revoked
			Uses       int    `json:"uses"`
			MaxUses    int    `json:"max_uses"` // 0: no limit
			PerAccount int    `json:"per_account_limit"`
			ExpiresAt  string `json:"expires_at,omitempty"`
			Grants     struct {
				Credits      int                `json:"credits"`
				CompPoints   int                `json:"comp_points"`
				LeagueTokens int                `json:"league_tokens"`
				Boxes        map[string]int     `json:"boxes"`
				Items        wire.Table[string] `json:"items"`
			} `json:"grants"`
		}] `json:"codes"`
	}
	if err := errors.Join(s.ask(r, who, "economy.status", nil, &is), s.ask(r, who, "reward.code.list", nil, &codes)); err != nil {
		return err
	}
	return reply(w, map[string]any{"economy": is, "codes": codes.Codes, "box_types": boxTypes})
}

// changed gives what staff changed and a restart keeps.
func (s *Server) changed(w http.ResponseWriter, r *http.Request, who *store.Session) error {
	var is struct {
		ForcedMap *struct {
			Name string `json:"name"`
		} `json:"forced_map"`
		PlayersToStart int `json:"players_to_start"`
		Settings       wire.Table[struct {
			Name string `json:"name"` // never the value: some are secrets
		}] `json:"settings"`
		Cards wire.Table[struct {
			Name           string `json:"name"`
			PlayersToStart int    `json:"players_to_start"`
			FillRunning    bool   `json:"fill_running"`
			PairsChanged   bool   `json:"pairs_changed"`
		}] `json:"cards"`
		Arcade wire.Handful[struct {
			Slot int    `json:"slot"`
			Name string `json:"name"`
		}] `json:"arcade"`
		Season int  `json:"competitive_season"` // 0: the default
		Limit  *int `json:"login_limit"`
	}
	if err := s.ask(r, who, "changes", nil, &is); err != nil {
		return err
	}
	return reply(w, is)
}

func setSlot(in *input) (*call, error) {
	bad := number("slot", in.Slot, 1, arcadeSlots)
	text := fmt.Sprintf("Emptied slot %d of the Arcade", in.Slot)
	if in.Card != "none" {
		if !objectID.MatchString(in.Card) {
			return nil, errors.New("there is no such group")
		}
		text = fmt.Sprintf("Changed slot %d of the Arcade", in.Slot)
	}
	c := act("arcade.set", map[string]string{"slot": strconv.Itoa(in.Slot), "group": in.Card}, text, "")
	if in.Card != "none" {
		c.done = func(raw json.RawMessage) string {
			return fmt.Sprintf("Put %s into slot %d of the Arcade", named(raw, in.Card), in.Slot)
		}
	}
	return c, bad
}

// resetSlots gives a slot back to the game, or all of them.
func resetSlots(in *input) (*call, error) {
	if in.Slot == 0 {
		return act("arcade.reset", map[string]string{}, "Gave every slot of the Arcade back to the game", ""), nil
	}
	return act("arcade.reset", map[string]string{"slot": strconv.Itoa(in.Slot)}, fmt.Sprintf("Gave slot %d of the Arcade back to the game", in.Slot), ""), number("slot", in.Slot, 1, arcadeSlots)
}

func setSeason(in *input) (*call, error) {
	c := act("season.set", map[string]string{"season": strconv.Itoa(in.Season)}, fmt.Sprintf("Set the competitive season to %d", in.Season), "")
	c.wait = 50 * time.Second // the server may have to open the game's data first
	c.look = func(read reader) func(json.RawMessage) string {
		var was seasons
		if read.act("season", nil, &was) != nil {
			return nil
		}
		return func(json.RawMessage) string {
			return fmt.Sprintf("Changed the competitive season from %d to %d", was.Season.Season, in.Season)
		}
	}
	return c, number("season", in.Season, 1, 999)
}

func setEconomy(in *input) (*call, error) {
	args := map[string]string{}
	var now []string
	if in.Value != "" {
		if in.Value != "sandbox" && in.Value != "progression" {
			return nil, errors.New("that is not one of the choices")
		}
		args["mode"] = in.Value
		now = append(now, "loot boxes to "+in.Value)
	}
	if in.XP != nil {
		if *in.XP < 0.5 || *in.XP > 10 {
			return nil, errors.New("the XP must be from 0.5 to 10 times the usual")
		}
		args["xp_multiplier"] = strconv.FormatFloat(*in.XP, 'f', -1, 64)
		now = append(now, "XP to "+args["xp_multiplier"]+" times the usual")
	}
	if len(now) == 0 {
		return nil, errors.New("nothing was changed")
	}
	return act("economy.set", args, "Set "+strings.Join(now, ", "), "until the server restarts"), nil
}

func createCode(in *input) (*call, error) {
	code := strings.ToUpper(strings.TrimSpace(in.Code))
	if !rewardCode.MatchString(code) {
		return nil, errors.New("the code must be 3 to 64 letters, digits or hyphens, and begin with a letter or a digit")
	}
	args := map[string]string{"code": code}
	errs := []error{line("note", in.Label, 100, true), number("uses", in.Uses, 0, 1_000_000), number("uses of one player", in.PerAccount, 1, 1000)}
	args["max_uses"], args["per_account_limit"] = strconv.Itoa(in.Uses), strconv.Itoa(in.PerAccount)
	if in.Label != "" {
		args["label"] = in.Label
	}
	detail := "no end"
	if in.Until != "" {
		length, err := duration(in.Until)
		errs = append(errs, err)
		args["expires_in"], detail = in.Until, "for "+length
	}
	var gives []string
	for _, g := range []struct {
		arg, title string
		n          *int
	}{{"credits", "credits", in.Credits}, {"comp_points", "competitive points", in.CompPoints}, {"league_tokens", "league tokens", in.LeagueTokens}} {
		if g.n != nil && *g.n != 0 {
			errs = append(errs, number(g.title, *g.n, 1, maxBalance))
			args[g.arg] = strconv.Itoa(*g.n)
			gives = append(gives, fmt.Sprintf("%d %s", *g.n, g.title))
		}
	}
	if in.Boxes != 0 {
		name := ""
		for _, b := range boxTypes {
			if b.ID == in.BoxType {
				name = b.Name
			}
		}
		if name == "" {
			return nil, errors.New("there is no such loot box")
		}
		errs = append(errs, number("boxes", in.Boxes, 1, maxBoxes))
		args["boxes"], args["box_type"] = strconv.Itoa(in.Boxes), strconv.Itoa(in.BoxType)
		gives = append(gives, boxes(in.Boxes, name))
	}
	if len(gives) == 0 {
		return nil, errors.New("the code gives nothing yet")
	}
	return act("reward.code.create", args, "Made the reward code "+code+": "+strings.Join(gives, ", "), detail), errors.Join(errs...)
}

func revokeCode(in *input) (*call, error) {
	if !rewardCode.MatchString(in.Code) {
		return nil, errors.New("there is no such code")
	}
	return act("reward.code.revoke", map[string]string{"code": in.Code}, "Ended the reward code "+in.Code, ""), nil
}

package web

import (
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"github.com/aethyriion/aethyrwatch/panel/internal/store"
	"github.com/aethyriion/aethyrwatch/panel/internal/wire"
)

// One running match: who plays what, and the tools that change it. OpenWatch calls them developer tests. They can spoil a match,
// so they are for admins, and the page says what they do before it shows them.

const ticksPerSecond = 62.5

var (
	entityID = regexp.MustCompile(`^0x[0-9A-Fa-f]{8}$`)
	place    = regexp.MustCompile(`^-?\d{1,5}(\.\d{1,4})?(,-?\d{1,5}(\.\d{1,4})?){2}$`) // X,Y,Z in metres
)

// buttons are what a bot can be told to hold: the bits of the game's own command.
var buttons = map[string]struct{ bits, text string }{
	"fire": {"0x01", "fire"}, "second": {"0x02", "use its second fire"}, "ability1": {"0x08", "use its first ability"}, "ability2": {"0x10", "use its second ability"},
	"ultimate": {"0x20", "use its ultimate"}, "jump": {"0x40", "jump"}, "crouch": {"0x80", "crouch"}, "melee": {"0x800", "hit"},
}

// stances are how a bot behaves, as the act takes them.
var stances = map[string]string{"enemy": "an enemy bot", "ally": "an allied bot", "ally,follow": "an allied bot that follows them", "passive": "an enemy bot that only stands", "ally,passive": "an allied bot that only stands"}

func (s *Server) match(w http.ResponseWriter, r *http.Request, who *store.Session) error {
	id := r.PathValue("match")
	if !matchID.MatchString(id) {
		return problem{http.StatusBadRequest, "that is not a match"}
	}
	type match struct {
		ID      string `json:"id"`
		Label   string `json:"label"`
		Queue   string `json:"card_name"`
		Map     string `json:"map"`
		Mode    string `json:"mode"`
		Phase   string `json:"phase"`
		Elapsed int64  `json:"elapsed_s"`
		Players wire.Handful[struct {
			Account string `json:"account"`
			Name    string `json:"name"`
			Hero    string `json:"hero"`
			Team    int    `json:"team"`
			State   string `json:"state"`
		}] `json:"players"`
	}
	var is struct {
		Matches wire.Table[match] `json:"matches"`
	}
	if err := s.ask(r, who, "matches", nil, &is); err != nil {
		return err
	}
	for _, m := range is.Matches {
		if strings.EqualFold(m.ID, id) {
			return reply(w, m)
		}
	}
	return problem{http.StatusNotFound, "this match is over"}
}

// tools gives what the match tools choose from: the bots, where everybody stands, and what a bot can be.
func (s *Server) tools(w http.ResponseWriter, r *http.Request, who *store.Session) error {
	id := r.PathValue("match")
	if !matchID.MatchString(id) {
		return problem{http.StatusBadRequest, "that is not a match"}
	}
	type bot struct {
		Account string `json:"account"` // who it was added for
		Name    string `json:"name"`
		Hero    string `json:"hero"`
		Match   string `json:"match"`
		Entity  string `json:"entity"`
	}
	var bots struct {
		Bots wire.Table[bot] `json:"bots"`
	}
	var now struct {
		Entities wire.Table[struct {
			ID       string     `json:"id"`
			Kind     string     `json:"kind"`
			Account  string     `json:"account"`
			Team     int        `json:"team"` // from 0
			Position [3]float64 `json:"position"`
			Alive    bool       `json:"alive"`
			Health   *float64   `json:"health"`
		}] `json:"entities"`
	}
	var bodies struct {
		Bodies wire.Table[struct {
			GUID string `json:"guid"`
			Name string `json:"name"`
			Role string `json:"role"`
			NPC  bool   `json:"npc"`
		}] `json:"bodies"`
	}
	if err := errors.Join(s.ask(r, who, "bots", nil, &bots), s.ask(r, who, "match.snapshot", map[string]string{"match": id}, &now), s.ask(r, who, "bodies", nil, &bodies)); err != nil {
		return err
	}
	mine := []bot{}
	for _, b := range bots.Bots {
		if strings.EqualFold(b.Match, id) {
			b.Entity = "0x" + strings.TrimPrefix(b.Entity, "0x") // as the acts take it, and as the snapshot has it
			mine = append(mine, b)
		}
	}
	stand := now.Entities[:0]
	for _, e := range now.Entities {
		if e.Kind == "player" || e.Kind == "bot" {
			stand = append(stand, e)
		}
	}
	return reply(w, map[string]any{"bots": mine, "entities": stand, "bodies": bodies.Bodies})
}

// share is a percentage as the acts want it: 50 is 0.5.
func share(percent *int) (string, int, error) {
	if percent == nil {
		return "", 0, errors.New("the percentage is missing")
	}
	return strconv.FormatFloat(float64(*percent)/100, 'f', -1, 64), *percent, number("percentage", *percent, 0, 100)
}

func where(at string) error {
	if !place.MatchString(at) {
		return errors.New("a place is three numbers in metres, such as 12.5,0,-20")
	}
	return nil
}

func botOf(in *input) error {
	if !entityID.MatchString(in.Bot) {
		return errors.New("there is no such bot")
	}
	return account(in.Name)
}

func addBot(in *input) (*call, error) {
	what, ok := stances[in.Value]
	if !ok {
		return nil, errors.New("that is not one of the choices")
	}
	if !objectID.MatchString(in.Hero) {
		return nil, errors.New("there is no such hero")
	}
	return act("bot", map[string]string{"account": in.Name, "hero": in.Hero, "mode": in.Value}, "Added "+what+" to the match of "+in.Name, ""), account(in.Name)
}

func changeBot(in *input) (*call, error) {
	part, n, err := share(in.Percent)
	if err != nil {
		return nil, err
	}
	did, ok := map[string][2]string{"heal": {"player.heal", "Healed a bot of %s to %d%%"}, "hurt": {"bot.hurt", "Hurt a bot of %s down to %d%%"}, "ult": {"bot.ult", "Charged the ultimate of a bot of %s by %d%%"}}[in.Kind]
	if !ok {
		return nil, errors.New("that is not one of the choices")
	}
	return act(did[0], map[string]string{"account": in.Name, "bot": in.Bot, "share": part}, fmt.Sprintf(did[1], in.Name, n), ""), botOf(in)
}

func moveBot(in *input) (*call, error) {
	return act("bot.teleport", map[string]string{"account": in.Name, "bot": in.Bot, "at": in.At}, "Moved a bot of "+in.Name+" to "+in.At, ""), errors.Join(botOf(in), where(in.At))
}

func pressBot(in *input) (*call, error) {
	b, ok := buttons[in.Kind]
	if !ok {
		return nil, errors.New("there is no such button")
	}
	ticks := strconv.Itoa(int(float64(in.Seconds) * ticksPerSecond))
	return act("bot.press", map[string]string{"account": in.Name, "bot": in.Bot, "buttons": b.bits, "ticks": ticks}, fmt.Sprintf("Made a bot of %s %s for %s", in.Name, b.text, count(in.Seconds, "second")), ""),
		errors.Join(botOf(in), number("seconds", in.Seconds, 1, 50))
}

func pickHero(in *input) (*call, error) {
	if !objectID.MatchString(in.Hero) {
		return nil, errors.New("there is no such hero")
	}
	return act("hero", map[string]string{"account": in.Name, "hero": in.Hero}, "Changed the hero of "+in.Name+" to "+in.Hero, ""), account(in.Name)
}

func movePlayer(in *input) (*call, error) {
	return act("teleport", map[string]string{"account": in.Name, "at": in.At}, "Moved "+in.Name+" to "+in.At+" in their match", ""), errors.Join(account(in.Name), where(in.At))
}

func turnPlayer(in *input) (*call, error) {
	return act("player.face", map[string]string{"account": in.Name, "at": in.At}, "Turned the view of "+in.Name+" to "+in.At, ""), errors.Join(account(in.Name), where(in.At))
}

func healPlayer(in *input) (*call, error) {
	part, n, err := share(in.Percent)
	return act("player.heal", map[string]string{"account": in.Name, "share": part}, fmt.Sprintf("Healed %s to %d%%", in.Name, n), ""), errors.Join(err, account(in.Name))
}

func chargePlayer(in *input) (*call, error) {
	part, n, err := share(in.Percent)
	return act("ult", map[string]string{"account": in.Name, "share": part}, fmt.Sprintf("Charged the ultimate of %s by %d%%", in.Name, n), ""), errors.Join(err, account(in.Name))
}

func setTime(in *input) (*call, error) {
	return act("phase-time", map[string]string{"account": in.Name, "seconds": strconv.Itoa(in.Seconds)}, fmt.Sprintf("Set the time left in the match of %s to %s", in.Name, count(in.Seconds, "second")), ""),
		errors.Join(account(in.Name), number("seconds", in.Seconds, 1, 3600))
}

// joinMatch puts a player into the match that another one is in. Team 1 is the act's 0.
func joinMatch(in *input) (*call, error) {
	return act("match.join", map[string]string{"account": in.Name, "with": in.To, "team": strconv.Itoa(in.Team - 1)}, fmt.Sprintf("Put %s into the match of %s, on team %d", in.Name, in.To, in.Team), ""),
		errors.Join(account(in.Name), account(in.To), number("team", in.Team, 1, 2))
}

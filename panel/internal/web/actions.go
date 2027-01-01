package web

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/aethyriion/aethyrwatch/panel/internal/hub"
	"github.com/aethyriion/aethyrwatch/panel/internal/images"
	"github.com/aethyriion/aethyrwatch/panel/internal/wire"
)

// input is what a browser may send with an action. Each action takes some of it.
type input struct {
	Name     string `json:"name"`     // an account
	Reason   string `json:"reason"`   //
	Until    string `json:"until"`    // 7d, 12h, 90m or permanent
	To       string `json:"to"`       // a new name
	On       bool   `json:"on"`       //
	ID       string `json:"id"`       // a match
	Label    string `json:"label"`    // and what the panel calls it
	Password string `json:"password"` //
	Text     string `json:"text"`     // an announcement
	Value    string `json:"value"`    // a setting
	Event    string `json:"event"`    //
	Limit    int    `json:"limit"`    //
	Now      bool   `json:"now"`      // a restart that waits for nobody
	Digest   string `json:"digest"`   // the version the admin saw
	Launcher bool   `json:"launcher"` // the admin confirmed that players can get the launcher they need

	// What a player has. A number that was not sent stays as it is.
	Level        *int   `json:"level"`
	Credits      *int   `json:"credits"`
	CompPoints   *int   `json:"comp_points"`
	LeagueTokens *int   `json:"league_tokens"`
	Boxes        int    `json:"boxes"` // how many more, or fewer
	BoxType      int    `json:"box_type"`
	Queue        string `json:"queue"` // tank, damage, support, open or all
	SR           int    `json:"sr"`
	Hero         string `json:"hero"` // a name; none: the items of no hero
	Kind         string `json:"kind"` // of items

	// The game's rules. A queue, a map and a mode are GUIDs.
	Card    string `json:"card"`    // none: every queue
	Map     string `json:"map"`     // or all, or none
	Mode    string `json:"mode"`    // none: every mode
	Players *int   `json:"players"` // who start a match; 0: full teams
	Slot    int    `json:"slot"`    // of the Arcade; 0: every one
	Season  int    `json:"season"`

	// What players earn.
	XP         *float64 `json:"xp"`
	Code       string   `json:"code"`
	Uses       int      `json:"uses"` // 0: no limit
	PerAccount int      `json:"per_account"`

	// A running match.
	Bot     string `json:"bot"`     // its entity
	At      string `json:"at"`      // X,Y,Z in metres
	Percent *int   `json:"percent"` //
	Seconds int    `json:"seconds"` //
	Team    int    `json:"team"`    // 1 or 2
}

// call is what an action asks the agent, and what the audit log says about it.
type call struct {
	action string
	args   any
	text   string
	detail string
	wait   time.Duration
	// backup is made first. Without it nothing else is asked.
	backup bool
	// done improves the text from the agent's answer.
	done func(result json.RawMessage) string
	// look reads how things are before the change, and gives a done that can say it. nil: it could not be read.
	look func(read reader) func(result json.RawMessage) string
}

type action struct {
	role  wire.Role
	build func(in *input, v *hub.View) (*call, error)
}

// Settings of the game server that the panel changes.
const (
	setCode    = "OW174_SIGNUP_CODE"
	setBlock   = "OW174_CHAT_BLOCK"
	setStar    = "OW174_CHAT_STAR"
	setPerCore = "OW174_MATCHES_PER_CORE"
)

// actions is everything that staff can change on a server. The key is the last part of the address:
// POST /api/servers/{server}/actions/{action}.
var actions = map[string]action{
	"kick":      {wire.Moderator, onAccount("account.kick", "Kicked %s")},
	"unsilence": {wire.Moderator, onAccount("account.unsilence", "Lifted the silence of %s")},
	"unsuspend": {wire.Moderator, onAccount("account.unsuspend", "Lifted the suspension of %s")},
	"unban":     {wire.Moderator, onAccount("account.unban", "Lifted the ban of %s")},
	"ban": {wire.Moderator, func(in *input, _ *hub.View) (*call, error) {
		args := map[string]string{"name": in.Name, "reason": in.Reason}
		return act("account.ban", args, "Banned "+in.Name, in.Reason), errors.Join(account(in.Name), line("reason", in.Reason, 500, true))
	}},
	"suspend": {wire.Moderator, func(in *input, _ *hub.View) (*call, error) {
		length, err := duration(in.Until)
		args := map[string]string{"name": in.Name, "until": in.Until, "reason": in.Reason}
		return act("account.suspend", args, "Suspended "+in.Name+" for "+length, in.Reason), errors.Join(account(in.Name), err, line("reason", in.Reason, 500, true))
	}},
	"silence": {wire.Moderator, func(in *input, _ *hub.View) (*call, error) {
		length, err := "good", error(nil)
		if in.Until != "permanent" {
			length, err = duration(in.Until)
		}
		args := map[string]string{"name": in.Name, "until": in.Until, "reason": in.Reason}
		return act("account.silence", args, "Silenced "+in.Name+" for "+length, in.Reason), errors.Join(account(in.Name), err, line("reason", in.Reason, 500, true))
	}},
	"end-match": {wire.Moderator, func(in *input, v *hub.View) (*call, error) {
		if !matchID.MatchString(in.ID) {
			return nil, errors.New("that is not a match")
		}
		label := "a match" // the name comes from what the server said, not from the browser
		for _, m := range v.MatchList {
			if m.ID == in.ID {
				label = m.Label
			}
		}
		c := act("match.end", map[string]string{"id": in.ID}, "Ended "+label, "")
		c.done = func(raw json.RawMessage) string {
			var res struct {
				SentHome *int `json:"sent_home"`
			}
			if json.Unmarshal(raw, &res) != nil || res.SentHome == nil {
				return ""
			}
			return "Ended " + label + ", " + count(*res.SentHome, "player") + " sent home"
		}
		return c, nil
	}},

	"message":       {wire.Moderator, tell},
	"letter":        {wire.Moderator, letter},
	"unavoid":       {wire.Moderator, unavoid},
	"ban-addresses": {wire.Admin, banAddresses},
	"ban-address":   {wire.Admin, banAddress},

	"rename": {wire.Admin, func(in *input, _ *hub.View) (*call, error) {
		if !newName.MatchString(in.To) {
			return nil, errName
		}
		return act("account.rename", map[string]string{"name": in.Name, "to": in.To}, "Renamed "+in.Name+" to "+in.To, ""), account(in.Name)
	}},
	"game-admin": {wire.Admin, func(in *input, _ *hub.View) (*call, error) {
		text := "Took the game admin rights of " + in.Name
		if in.On {
			text = "Made " + in.Name + " a game admin"
		}
		return act("account.admin", map[string]string{"name": in.Name, "on": strconv.FormatBool(in.On)}, text, ""), account(in.Name)
	}},
	"delete-account": {wire.Admin, func(in *input, v *hub.View) (*call, error) {
		if v.Operation != nil { // the agent refuses it too: a rollback would bring the account back
			return nil, fmt.Errorf("the %s is still running, and no account can be deleted until it is over", v.Operation.Kind)
		}
		return onAccount("account.delete", "Deleted the account %s")(in, v)
	}},
	"create-account": {wire.Admin, func(in *input, _ *hub.View) (*call, error) {
		if !newName.MatchString(in.Name) {
			return nil, errName
		}
		return &call{action: "account.create", args: map[string]string{"name": in.Name, "password": in.Password}, text: "Created the account " + in.Name}, password(in.Password)
	}},
	"password": {wire.Admin, func(in *input, _ *hub.View) (*call, error) {
		return &call{action: "account.password", args: map[string]string{"name": in.Name, "password": in.Password}, text: "Set a new password for " + in.Name},
			errors.Join(account(in.Name), password(in.Password))
	}},

	"balance":        edit(editBalance),
	"boxes":          edit(editBoxes),
	"rank":           edit(editRank),
	"border":         edit(editBorder),
	"items":          edit(editItems),
	"player-event":   edit(editEvent),
	"comp-suspend":   edit(suspendRanked),
	"comp-unsuspend": {wire.Admin, onAccount("account.comp-unsuspend", "Lifted the competitive suspension of %s")},

	"players-to-start": rules(setPlayers),
	"queue-maps":       rules(switchMaps),
	"queue-only":       rules(onlyMap),
	"queue-reset":      rules(resetMaps),
	"force-map":        rules(forceMap),
	"arcade-slot":      rules(setSlot),
	"arcade-reset":     rules(resetSlots),
	"season":           rules(setSeason),
	"economy":          rules(setEconomy),
	"reward-create":    rules(createCode),
	"reward-revoke":    rules(revokeCode),

	"challenge": rules(setChallenge),
	"greet": rules(func(in *input) (*call, error) {
		return act("event.greet", map[string]string{"account": in.Name}, "Let the event greet "+in.Name+" again", ""), account(in.Name)
	}),
	"item": rules(oneItem),
	"side": rules(setSide),
	"test-ban": rules(func(in *input) (*call, error) {
		return act("account.testban", map[string]string{"name": in.Name}, "Tried a ban out on "+in.Name, ""), account(in.Name)
	}),
	"start": rules(startFor),

	"level-all": forAll(levelAll),
	"rank-all":  forAll(rankAll),
	"switch":    rules(setSwitch),
	"signins-clear": rules(func(*input) (*call, error) {
		return act("signins.clear", nil, "Cleared the old sign-ins", ""), nil
	}),

	"bot-add":    rules(addBot),
	"bot-change": rules(changeBot),
	"bot-move":   rules(moveBot),
	"bot-press":  rules(pressBot),
	"bots-remove": rules(func(in *input) (*call, error) {
		return act("bots.remove", map[string]string{"account": in.Name}, "Took the bots of "+in.Name+" out of their match", ""), account(in.Name)
	}),
	"player-hero": rules(pickHero),
	"player-move": rules(movePlayer),
	"player-face": rules(turnPlayer),
	"player-heal": rules(healPlayer),
	"player-ult":  rules(chargePlayer),
	"player-cooldowns": rules(func(in *input) (*call, error) {
		return act("player.cooldown", map[string]string{"account": in.Name}, "Reset the cooldowns of "+in.Name, ""), account(in.Name)
	}),
	"time-left":  rules(setTime),
	"join-match": rules(joinMatch),

	"limit": {wire.Admin, func(in *input, v *hub.View) (*call, error) {
		if in.Limit < 0 || in.Limit > 100000 {
			return nil, errors.New("the limit must be a number from 0 to 100000")
		}
		say := func(n int) string {
			if n == 0 {
				return "none"
			}
			return strconv.Itoa(n)
		}
		return act("login.set", map[string]string{"limit": strconv.Itoa(in.Limit)}, "Set the sign-in limit from "+say(v.Limit)+" to "+say(in.Limit), ""), nil
	}},
	"matches-per-core": {wire.Admin, func(in *input, _ *hub.View) (*call, error) {
		if !slices.Contains([]string{"1", "1.25", "1.5", "1.75", "2"}, in.Value) {
			return nil, errors.New("that is not one of the choices")
		}
		return setting(setPerCore, in.Value, "Set the matches per CPU core to "+in.Value), nil
	}},
	"chat-block": {wire.Admin, words(setBlock, "Changed the chat words that are not sent")},
	"chat-stars": {wire.Admin, words(setStar, "Changed the chat words that are shown as stars")},
	"replace-invite": {wire.Admin, func(in *input, _ *hub.View) (*call, error) {
		if !inviteCode.MatchString(in.Value) {
			return nil, errors.New("the code must be 6 to 64 letters, digits, - or _")
		}
		return setting(setCode, in.Value, "Replaced the invite code"), nil // never the code itself
	}},
	"event": {wire.Admin, func(in *input, _ *hub.View) (*call, error) {
		if in.Event == "off" {
			return act("event.all", map[string]string{"event": "off"}, "Turned the event off", ""), nil
		}
		return act("event.all", map[string]string{"event": in.Event}, "Turned on the event "+in.Event, ""), need("event", in.Event, 100)
	}},
	"announce": {wire.Admin, func(in *input, _ *hub.View) (*call, error) {
		return act("notice.all", map[string]string{"text": in.Text}, "Announcement: "+in.Text, ""), need("text", in.Text, 512)
	}},

	"backup": {wire.Admin, func(_ *input, v *hub.View) (*call, error) {
		return &call{action: "backup", text: "Backed up " + v.Label, wait: 10 * time.Minute}, idle(v)
	}},
	"restart": {wire.Admin, func(in *input, v *hub.View) (*call, error) {
		text := "Started a restart"
		if in.Now {
			text = "Restarted at once, without a warning"
		}
		return &call{action: "server.restart", args: map[string]bool{"now": in.Now}, text: text}, idle(v)
	}},
	"update": {wire.Admin, func(in *input, v *hub.View) (*call, error) {
		if err := idle(v); err != nil {
			return nil, err
		}
		if b := v.Broken; b != nil && in.Digest == b.Digest {
			return &call{action: "server.update", args: map[string]string{"digest": b.Digest}, text: "Started going back to " + b.ID}, nil
		}
		u := v.Update
		switch {
		case u == nil || in.Digest != u.Digest:
			return nil, errors.New("that version is not the newest any more: look at the summary again")
		case !u.Usable:
			return nil, errors.New("this version has no summary that the panel can read, so it cannot be installed from here")
		case u.Blocked != "":
			return nil, errors.New("this version needs a new data pack first")
		case u.Launcher == images.LauncherNew && !in.Launcher:
			return nil, errors.New("confirm first that players can get the new launcher")
		}
		return &call{action: "server.update", args: map[string]string{"digest": u.Digest}, text: "Started the update to " + u.ID}, nil
	}},
	"cancel": {wire.Admin, func(_ *input, v *hub.View) (*call, error) {
		if v.Operation == nil {
			return nil, errors.New("nothing is running")
		}
		return &call{action: "operation.cancel", text: "Cancelled the " + v.Operation.Kind}, nil
	}},
}

var (
	newName    = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9]{2,11}$`)
	matchID    = regexp.MustCompile(`^[0-9A-Fa-f]{16}-[0-9A-Fa-f]{16}$`)
	inviteCode = regexp.MustCompile(`^[A-Za-z0-9_-]{6,64}$`)
	length     = regexp.MustCompile(`^(?:([1-9]\d{0,3})d|(?:([1-9]\d{0,3})h)?(?:([1-9]\d{0,3})m)?)$`)
	errName    = errors.New("a name has 3 to 12 letters and digits, and begins with a letter")
)

func act(name string, args map[string]string, text, detail string) *call {
	return &call{action: "act", args: wire.Act{Act: name, Args: args}, text: text, detail: detail}
}

func setting(name, value, text string) *call {
	return act("setting.set", map[string]string{"name": name, "value": value}, text, "")
}

// onAccount is for the acts that take a name and nothing else.
func onAccount(name, text string) func(*input, *hub.View) (*call, error) {
	return func(in *input, _ *hub.View) (*call, error) {
		return act(name, map[string]string{"name": in.Name}, fmt.Sprintf(text, in.Name), ""), account(in.Name)
	}
}

func words(name, text string) func(*input, *hub.View) (*call, error) {
	return func(in *input, _ *hub.View) (*call, error) {
		return setting(name, in.Value, text), line("list", in.Value, 6000, true)
	}
}

func idle(v *hub.View) error {
	if v.Operation != nil {
		return errors.New("an operation is running: this is refused until it is over")
	}
	return nil
}

func account(name string) error { return need("name", name, 64) }

func need(what, s string, limit int) error { return line(what, s, limit, false) }

// line checks a text of one line, as the agent wants it.
func line(what, s string, limit int, empty bool) error {
	switch {
	case !empty && strings.TrimSpace(s) == "":
		return fmt.Errorf("the %s is empty", what)
	case !utf8.ValidString(s) || strings.ContainsFunc(s, unicode.IsControl):
		return fmt.Errorf("the %s must be one line of text", what)
	case utf8.RuneCountInString(s) > limit:
		return fmt.Errorf("the %s is longer than %d characters", what, limit)
	}
	return nil
}

func password(p string) error {
	if len(p) < 8 || len(p) > 1024 {
		return errors.New("the password must have at least 8 characters")
	}
	return line("password", p, 1024, false)
}

// duration checks a time such as 7d or 1h30m and says it in words.
func duration(s string) (string, error) {
	m := length.FindStringSubmatch(s)
	if s == "" || m == nil {
		return "", errors.New("the time must look like 7d, 12h or 90m")
	}
	var parts []string
	for i, unit := range []string{"day", "hour", "minute"} {
		if n, _ := strconv.Atoi(m[i+1]); n > 0 {
			parts = append(parts, count(n, unit))
		}
	}
	return strings.Join(parts, " and "), nil
}

func count(n int, what string) string {
	if n == 1 {
		return "1 " + what
	}
	return strconv.Itoa(n) + " " + what + "s"
}

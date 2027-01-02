// Package policy says which OpenWatch admin acts the agent passes on, and for whom. What is not listed is refused.
package policy

import (
	"fmt"
	"slices"
	"strings"
)

// Role is a staff member's role, as the panel gives it.
type Role string

const (
	Moderator Role = "moderator"
	Admin     Role = "admin" // may do all a moderator may
)

// Valid reports whether r is a known role.
func (r Role) Valid() bool { return r == Moderator || r == Admin }

// May reports whether r has at least the role needed.
func (r Role) May(needed Role) bool { return r == Admin || r == needed && r.Valid() }

type act struct {
	role Role
	args []string
}

// acts is the whole list. What the server has beside it is in Refused, with the reason.
var acts = map[string]act{
	"server.info": {Moderator, nil},
	"players":     {Moderator, []string{"fields"}},
	"matches":     {Moderator, nil},
	"accounts":    {Moderator, []string{"fields"}},
	"suspects":    {Moderator, nil},
	"login":       {Moderator, nil},

	"match.end":              {Moderator, []string{"id"}},
	"account.kick":           {Moderator, []string{"name"}},
	"account.ban":            {Moderator, []string{"name", "reason"}},
	"account.unban":          {Moderator, []string{"name"}},
	"account.suspend":        {Moderator, []string{"name", "until", "reason"}},
	"account.unsuspend":      {Moderator, []string{"name"}},
	"account.silence":        {Moderator, []string{"name", "until", "reason"}},
	"account.unsilence":      {Moderator, []string{"name"}},
	"account.comp-suspend":   {Moderator, []string{"name", "until"}},
	"account.comp-unsuspend": {Moderator, []string{"name"}},
	"account.say":            {Moderator, []string{"name", "text"}},
	"account.notice":         {Moderator, []string{"name", "text"}},
	"account.letter":         {Moderator, []string{"name", "type"}},
	"account.avoids":         {Moderator, []string{"name"}},
	"account.unavoid":        {Moderator, []string{"name", "player"}},
	"account.rename":         {Admin, []string{"name", "to"}},

	"account.balance": {Admin, []string{"name", "credits", "comp_points", "league_tokens", "level", "boxes", "box_type"}},
	"account.sr":      {Admin, []string{"name", "queue", "sr"}},
	"account.border":  {Admin, []string{"name", "level"}},
	"account.give":    {Admin, []string{"name", "items", "hero", "kind"}},
	"account.take":    {Admin, []string{"name", "items", "hero", "kind"}},
	"heroes":          {Admin, nil},

	"account.ban-ip":      {Admin, []string{"name", "reason"}},
	"account.ban-address": {Admin, []string{"name", "address"}},
	"account.delete":      {Admin, []string{"name"}},
	"account.admin":       {Admin, []string{"name", "on"}},
	"notice.all":          {Admin, []string{"text"}},
	"signins.clear":       {Admin, nil},
	"login.set":           {Admin, []string{"limit"}},
	"events":              {Admin, []string{"fields"}},
	"event.set":           {Admin, []string{"account", "event", "week"}},
	"event.all":           {Admin, []string{"event", "week"}},
	"changes":             {Admin, nil},
	"settings":            {Admin, nil},
	"setting.set":         {Admin, []string{"name", "value"}},
	"log.tail":            {Admin, []string{"limit", "level"}},
	"audit.list":          {Admin, []string{"limit", "after"}},
	"audit.verify":        {Admin, nil},

	// The Play menu, the Arcade, the season and what players can earn.
	"match":              {Admin, nil},
	"match.set":          {Admin, []string{"card", "players", "fill"}},
	"card":               {Admin, []string{"card", "fields"}},
	"card.maps":          {Admin, []string{"card", "state", "map", "mode"}},
	"card.only":          {Admin, []string{"card", "map", "mode"}},
	"card.reset":         {Admin, []string{"card"}},
	"maps":               {Admin, []string{"fields"}},
	"map":                {Admin, []string{"fields"}},
	"map.set":            {Admin, []string{"map", "fields"}},
	"queue.accuracy":     {Admin, nil},
	"arcade":             {Admin, []string{"account"}},
	"arcade.set":         {Admin, []string{"slot", "group"}},
	"arcade.reset":       {Admin, []string{"slot"}},
	"season":             {Admin, nil},
	"season.set":         {Admin, []string{"season"}},
	"economy.status":     {Admin, nil},
	"economy.set":        {Admin, []string{"mode", "xp_multiplier"}},
	"reward.code.list":   {Admin, nil},
	"reward.code.create": {Admin, []string{"code", "label", "max_uses", "per_account_limit", "expires_in", "credits", "comp_points", "league_tokens", "boxes", "box_type", "items"}},
	"reward.code.revoke": {Admin, []string{"code"}},

	// More for one player.
	"items":           {Admin, []string{"account", "hero", "kind"}},
	"challenges":      {Admin, nil},
	"challenge.set":   {Admin, []string{"account", "challenge"}},
	"event.greet":     {Admin, []string{"account"}},
	"team.set":        {Admin, []string{"account", "side"}},
	"account.testban": {Admin, []string{"name"}},
	"start":           {Admin, []string{"account", "what", "mode", "players", "card"}},

	// Tools in a running match. They can spoil it, so the panel asks first.
	"bodies":          {Admin, []string{"kind"}},
	"bots":            {Admin, []string{"account"}},
	"match.snapshot":  {Admin, []string{"match"}},
	"match.join":      {Admin, []string{"account", "with", "team"}},
	"bot":             {Admin, []string{"account", "hero", "mode", "place"}},
	"bot.press":       {Admin, []string{"account", "buttons", "ticks", "bot", "face", "walk"}},
	"bot.ult":         {Admin, []string{"account", "bot", "share"}},
	"bot.hurt":        {Admin, []string{"account", "share", "bot"}},
	"bot.teleport":    {Admin, []string{"account", "bot", "at"}},
	"bots.remove":     {Admin, []string{"account"}},
	"hero":            {Admin, []string{"account", "hero"}},
	"ult":             {Admin, []string{"account", "share"}},
	"phase-time":      {Admin, []string{"account", "seconds", "phase"}},
	"teleport":        {Admin, []string{"account", "at"}},
	"player.face":     {Admin, []string{"account", "yaw", "pitch", "at"}},
	"player.heal":     {Admin, []string{"account", "share", "bot"}},
	"player.cooldown": {Admin, []string{"account", "button"}},

	// Every account at once. The agent wants a fresh backup first: see ForAll.
	"level.all": {Admin, []string{"level"}},
	"sr.all":    {Admin, []string{"queue", "sr"}},
}

// Refused are the server's other acts, and why none of them passes. A test compares both lists with the server's source, so that a
// new version brings no act that nobody looked at.
var Refused = map[string]string{
	"acts":                 "the agent's own list says what the panel may do",
	"account.create":       "passwords go through the agent's own account actions",
	"account.password":     "passwords go through the agent's own account actions",
	"account.set":          "passwords go through the agent's own account actions",
	"switch.set":           "setting.set does the same and checks the value",
	"switches":             "settings shows the same and more",
	"audit.head":           "audit.list has it",
	"mode-var":             "writes into the running mode's script by number, and a wrong one breaks the match",
	"mode-state":           "writes into the running mode's script by number, and a wrong one breaks the match",
	"mode-pass":            "writes into the running mode's script by number, and a wrong one breaks the match",
	"map.collision":        "raw geometry for a map viewer",
	"map.objects":          "raw geometry for a map viewer",
	"map.routes":           "raw geometry for a map viewer",
	"map.volumes":          "raw geometry for a map viewer",
	"games":                "is about games that run on the server's own machine",
	"game.add":             "is about games that run on the server's own machine",
	"game.remove":          "is about games that run on the server's own machine",
	"addons":               "add-ons are programs, and the image has none",
	"addon.on":             "starts a program on the server",
	"addon.off":            "add-ons are programs, and the image has none",
	"integrity.status":     "is about what players' own computers report: the privacy notice comes first",
	"integrity.sessions":   "is about what players' own computers report: the privacy notice comes first",
	"integrity.detections": "is about what players' own computers report: the privacy notice comes first",
	"aimstats.recent":      "has each player's statistics from single matches: the privacy notice comes first",
	"anticheat.status":     "is about what players' own computers report: the privacy notice comes first", // since v1.0.25
	"banfeed.export":       "gives out fingerprints of banned players' computers for other servers",       // since v1.0.25
}

// ForAll reports whether an act changes every account at once and for good.
func ForAll(name string) bool { return name == "level.all" || name == "sr.all" }

// settable are the switches the panel may set, and what each may be. nil: any text. Every one may be empty, which is the default. The
// others log what players do, name files or addresses, or are tests of the network code; one lets shots go where nobody aimed.
var settable = map[string][]string{
	"OW174_SIGNUP_CODE":      nil,
	"OW174_CHAT_BLOCK":       nil,
	"OW174_CHAT_STAR":        nil,
	"OW174_MATCHES_PER_CORE": nil,
	"OW174_NO_REPLAYS":       {"on"},
	"OW174_NO_COMMS":         {"on"},
	"OW174_NO_DAMAGE":        {"on"},
	"OW174_GOD_MODE":         {"on"},
	"OW174_NO_COMBAT_MODS":   {"on"},
	"OW174_FOG":              {"on"},
	"OW174_REWIND_CAP":       {"150", "200", "250", "off"},
	"OW174_COMMAND_LEAD":     {"0", "1", "2"},
	"OW174_SHOWN_DELAY":      {"0", "1", "2", "3"},
	"OW174_RESTART":          {"leave:500", "inplace"},
	"OW174_WORKSHOP_FETCH":   {"off"},
}

const maxArgs = 8 << 10

// Check returns why role may not run the act with these arguments, or nil.
func Check(role Role, name string, args map[string]string) error {
	a, ok := acts[name]
	if !ok {
		return fmt.Errorf("the act %q is not on the agent's list", name)
	}
	if !role.May(a.role) {
		return fmt.Errorf("the act %q needs the role %s", name, a.role)
	}
	size := 0
	for k, v := range args {
		if !slices.Contains(a.args, k) {
			return fmt.Errorf("the act %q takes no argument %q", name, k)
		}
		if strings.ContainsAny(v, "\r\n\x00") {
			return fmt.Errorf("the argument %q must be one line", k)
		}
		size += len(k) + len(v)
	}
	if size > maxArgs {
		return fmt.Errorf("the arguments are over %d bytes", maxArgs)
	}
	switch name {
	case "setting.set":
		choices, ok := settable[args["name"]]
		if !ok {
			return fmt.Errorf("the setting %q cannot be set from the panel", args["name"])
		}
		if v := args["value"]; choices != nil && v != "" && !slices.Contains(choices, v) {
			return fmt.Errorf("the setting %q cannot be %q", args["name"], v)
		}
	case "match.set":
		// Without fill the server turns the card's rule off and says nothing.
		if args["card"] != "" && args["fill"] != "on" && args["fill"] != "off" {
			return fmt.Errorf("the act %q needs fill, on or off, with a card", name)
		}
	}
	return nil
}

// Acts lists the acts role may run, sorted, for the hello message.
func Acts(role Role) []string {
	var list []string
	for name, a := range acts {
		if role.May(a.role) {
			list = append(list, name)
		}
	}
	slices.Sort(list)
	return list
}

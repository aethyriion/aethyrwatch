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

// acts is the whole list. account.create, account.password and account.set are left out on purpose: passwords go through the
// agent's own account actions. So are the test acts, the add-on acts, switch.set, and level.all and sr.all, where one mistake hits
// every player.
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
}

// settable are the switches the panel may set. The others are for developers, and some of them change the game for everyone.
var settable = []string{"OW174_SIGNUP_CODE", "OW174_CHAT_BLOCK", "OW174_CHAT_STAR", "OW174_MATCHES_PER_CORE"}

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
	if name == "setting.set" && !slices.Contains(settable, args["name"]) {
		return fmt.Errorf("the setting %q cannot be set from the panel", args["name"])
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

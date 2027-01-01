package policy

import "testing"

func TestCheck(t *testing.T) {
	type m = map[string]string
	for _, c := range []struct {
		role Role
		act  string
		args m
		ok   bool
	}{
		{Moderator, "account.kick", m{"name": "Alpha"}, true},
		{Moderator, "match.end", m{"id": "1"}, true},
		{Admin, "account.kick", m{"name": "Alpha"}, true},
		{Moderator, "settings", nil, false},
		{Moderator, "log.tail", nil, false},
		{Moderator, "login.set", m{"limit": "0"}, false},
		{"", "players", nil, false},
		{"owner", "players", nil, false},
		{Admin, "setting.set", m{"name": "OW174_SIGNUP_CODE", "value": "x"}, true},
		{Admin, "setting.set", m{"name": "OW174_GOD_MODE", "value": "on"}, false},
		{Admin, "switch.set", m{"name": "OW174_SIGNUP_CODE", "value": "x"}, false},
		{Admin, "account.create", m{"name": "Alpha", "password": "x"}, false},
		{Admin, "account.password", m{"name": "Alpha", "password": "x"}, false},
		{Admin, "account.set", nil, false},
		{Admin, "addon.on", m{"name": "x"}, false},
		{Admin, "game.add", nil, false},
		{Admin, "account.ban", m{"name": "Alpha", "extra": "x"}, false},
		{Admin, "account.balance", m{"name": "Alpha", "level": "50", "boxes": "+5", "box_type": "0"}, true},
		{Admin, "account.balance", m{"name": "Alpha", "experience": "5"}, false},
		{Admin, "account.sr", m{"name": "Alpha", "queue": "tank", "sr": "2500"}, true},
		{Admin, "account.border", m{"name": "Alpha", "level": "off"}, true},
		{Admin, "account.give", m{"name": "Alpha", "items": "all"}, true},
		{Admin, "account.take", m{"name": "Alpha", "items": "all", "kind": "spray"}, true},
		{Moderator, "account.balance", m{"name": "Alpha", "level": "50"}, false},
		{Moderator, "account.sr", m{"name": "Alpha", "queue": "tank", "sr": "2500"}, false},
		{Moderator, "account.border", m{"name": "Alpha", "level": "off"}, false},
		{Moderator, "account.give", m{"name": "Alpha", "items": "all"}, false},
		{Moderator, "account.take", m{"name": "Alpha", "items": "all"}, false},
		{Moderator, "heroes", nil, false},
		{Admin, "level.all", m{"level": "50"}, false},
		{Admin, "sr.all", m{"queue": "all", "sr": "2500"}, false},
		{Admin, "account.say", m{"name": "Alpha", "text": "a\nb"}, false},
		{Admin, "account.say", m{"name": "Alpha", "text": string(make([]byte, 9000))}, false},
	} {
		if err := Check(c.role, c.act, c.args); (err == nil) != c.ok {
			t.Errorf("%s %s: %v", c.role, c.act, err)
		}
	}
	if a, m := len(Acts(Admin)), len(Acts(Moderator)); a != len(acts) || m >= a || m == 0 {
		t.Errorf("%d acts for admins, %d for moderators, %d in all", a, m, len(acts))
	}
}

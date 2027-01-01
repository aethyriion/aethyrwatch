package web_test

import (
	"encoding/json"
	"strings"
	"testing"
)

// Catches: every level overwritten without a backup or without the name, a switch that is not on the list, and a code from the
// game server's audit log in a browser.
func TestEverybody(t *testing.T) {
	p := start(t)
	a := p.agent("chicago")
	mira := p.signIn("mira")
	for _, bad := range []struct{ action, body string }{
		{"level-all", `{"level":50}`}, {"level-all", `{"level":50,"to":"tokyo"}`}, {"level-all", `{"to":"Chicago"}`}, {"level-all", `{"level":10000,"to":"Chicago"}`},
		{"rank-all", `{"queue":"tank","sr":2500}`}, {"rank-all", `{"queue":"mystery","sr":2500,"to":"Chicago"}`}, {"rank-all", `{"queue":"all","sr":0,"to":"Chicago"}`},
		{"switch", `{"kind":"OW174_CLICK_CHECK","value":"off"}`}, {"switch", `{"kind":"OW174_SIGNUP_CODE","value":""}`}, {"switch", `{"kind":"OW174_GOD_MODE","value":"yes"}`},
	} {
		if code, text := mira.post("/api/servers/chicago/actions/"+bad.action, bad.body); code != 400 {
			t.Errorf("%s %s: %d %s", bad.action, bad.body, code, text)
		}
	}
	if n := len(a.Asked("backup")); n != 0 || lastAct(a, "level.all") != nil || lastAct(a, "sr.all") != nil || lastAct(a, "setting.set") != nil {
		t.Fatal("a refused change reached the agent")
	}
	for i, v := range []struct{ action, body, act, want, log string }{
		{"level-all", `{"level":50,"to":"chicago"}`, "level.all", `{"level":"50"}`, "Set the level of every account to 50, after a backup"},
		{"rank-all", `{"queue":"all","sr":2500,"to":"Chicago"}`, "sr.all", `{"queue":"all","sr":"2500"}`, "Set the SR of every account in every queue to 2500, after a backup"},
		{"switch", `{"kind":"OW174_GOD_MODE","value":"on"}`, "setting.set", `{"name":"OW174_GOD_MODE","value":"on"}`, "Set the switch “Players cannot be hurt” to on"},
		{"signins-clear", `{}`, "signins.clear", `null`, "Cleared the old sign-ins"},
	} {
		if code, text := mira.post("/api/servers/chicago/actions/"+v.action, v.body); code != 200 {
			t.Fatal(v.action, code, text)
		}
		if raw, _ := json.Marshal(lastAct(a, v.act)); string(raw) != v.want {
			t.Errorf("%s: the agent was asked %s", v.action, raw)
		}
		if _, text := mira.get("/api/audit"); !strings.Contains(text, v.log) {
			t.Errorf("%s: the audit log does not have %q", v.action, v.log)
		}
		if n := len(a.Asked("backup")); n != min(i+1, 2) {
			t.Errorf("%s: %d backups", v.action, n)
		}
	}
	if code, text := mira.get("/api/servers/chicago/switches"); code != 200 || !strings.Contains(text, `"now":"on"`) || strings.Contains(text, "otter") || strings.Contains(text, "SIGNUP") {
		t.Error(code, text)
	}
	code, text := mira.get("/api/servers/chicago/game-audit")
	if code != 200 || !strings.Contains(text, `"actor":"chat admin halden","act":"account.kick","account":"pike"`) || !strings.Contains(text, `"act":"setting.set","account":""`) {
		t.Error(code, text)
	}
	if strings.Contains(text, "otter") || strings.Contains(text, "203.0.113") {
		t.Error("the game server's audit log shows a code or an address:", text)
	}
}

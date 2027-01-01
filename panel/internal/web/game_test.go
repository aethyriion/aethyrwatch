package web_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/aethyriion/aethyrwatch/panel/internal/wire"
)

const (
	casual = "0x0630000000000001"
	duel   = "0x0630000000000003"
	mapA   = "0x0800000000000001"
)

type queues struct {
	PlayersToStart int `json:"players_to_start"`
	Queues         []struct {
		Card, Name     string
		PlayersToStart int  `json:"players_to_start"`
		FillRunning    bool `json:"fill_running"`
		PairsOn        int  `json:"pairs_on"`
		Changed        bool
		Season         bool
	}
	Maps   []struct{ ID, Name string }
	Forced struct {
		Map    string
		Forced bool
	}
}

func (b *person) queues(t *testing.T) (q queues) {
	t.Helper()
	code, text := b.get("/api/servers/chicago/queues")
	if err := json.Unmarshal([]byte(text), &q); code != 200 || err != nil {
		t.Fatal(code, text, err)
	}
	return q
}

// Catches: a number that reaches the wrong queue, a rule that is turned off without a word, and an audit entry without the old value.
func TestQueues(t *testing.T) {
	p := start(t)
	a := p.agent("chicago")
	mira := p.signIn("mira")
	was := mira.queues(t)
	if was.PlayersToStart != 0 || len(was.Queues) != 6 || was.Queues[0].Card != casual || was.Queues[0].Season || !was.Queues[1].Season || was.Forced.Forced || len(was.Maps) != 8 {
		t.Fatalf("%+v", was)
	}
	do := func(action, body, act, want, log string) {
		t.Helper()
		if code, text := mira.post("/api/servers/chicago/actions/"+action, body); code != 200 {
			t.Fatal(action, code, text)
		}
		raw, _ := json.Marshal(lastAct(a, act))
		if string(raw) != want {
			t.Errorf("%s: the agent was asked %s", action, raw)
		}
		if _, text := mira.get("/api/audit"); !strings.Contains(text, log) {
			t.Errorf("%s: the audit log does not have %q", action, log)
		}
	}
	do("players-to-start", `{"players":2}`, "match.set", `{"players":"2"}`, "Changed the players who start a match from full teams to 2")
	do("players-to-start", `{"players":4,"card":"`+casual+`","on":true}`, "match.set", `{"card":"`+casual+`","fill":"on","players":"4"}`,
		"Changed the queue Casual: players who start a match from the server's number to 4, joining running matches from off to on")
	do("players-to-start", `{"players":0,"card":"`+casual+`","on":true}`, "match.set", `{"card":"`+casual+`","fill":"on","players":"0"}`, "from 4 to the server's number, joining running matches from on to on")
	do("queue-maps", `{"card":"`+casual+`","map":"`+mapA+`"}`, "card.maps", `{"card":"`+casual+`","map":"`+mapA+`","state":"off"}`, "Casual: 1 maps switched off")
	do("queue-only", `{"card":"`+casual+`","map":"`+mapA+`"}`, "card.only", `{"card":"`+casual+`","map":"`+mapA+`"}`, "Casual plays one map")
	if q := mira.queues(t).Queues[0]; q.PairsOn != 1 || !q.Changed || q.PlayersToStart != 0 || !q.FillRunning {
		t.Errorf("%+v", q)
	}
	do("queue-reset", `{"card":"`+casual+`"}`, "card.reset", `{"card":"`+casual+`"}`, "Casual plays its own maps again")
	do("force-map", `{"map":"0x0800000000000008"}`, "map.set", `{"fields":"cannot_play","map":"0x0800000000000008"}`, "Forced the map Map H on every queue that can play it")
	do("force-map", `{"map":"none"}`, "map.set", `{"fields":"cannot_play","map":"none"}`, "Let every queue play its own maps again")
	if is := mira.queues(t); is.PlayersToStart != 2 || is.Forced.Forced {
		t.Errorf("%+v", is)
	}
	if code, text := mira.get("/api/servers/chicago/queues/" + casual); code != 200 || !strings.Contains(text, "navigation data") {
		t.Error(code, text)
	}

	before := len(a.Asked("act"))
	for _, bad := range []struct{ action, body string }{
		{"players-to-start", `{}`}, {"players-to-start", `{"players":65}`}, {"players-to-start", `{"players":-1}`}, {"players-to-start", `{"players":2,"card":"Casual"}`},
		{"queue-maps", `{"card":"` + casual + `"}`}, {"queue-maps", `{"card":"` + casual + `","map":"a;b"}`}, {"queue-maps", `{"card":"all","map":"all"}`},
		{"queue-only", `{"card":"` + casual + `","map":"all"}`}, {"queue-reset", `{}`}, {"force-map", `{"map":"Map A"}`}, {"force-map", `{}`},
	} {
		if code, text := mira.post("/api/servers/chicago/actions/"+bad.action, bad.body); code != 400 {
			t.Errorf("%s %s: %d %s", bad.action, bad.body, code, text)
		}
	}
	ivo := p.signIn("ivo")
	if code, _ := ivo.post("/api/servers/chicago/actions/players-to-start", `{"players":2}`); code != 403 {
		t.Error("a moderator changed the rules:", code)
	}
	if code, _ := ivo.get("/api/servers/chicago/queues"); code != 403 {
		t.Error("a moderator read the queues:", code)
	}
	for _, r := range a.Asked("act")[before:] {
		if raw := fmt.Sprintf("%s", r.Args); strings.Contains(raw, ".set") || strings.Contains(raw, "card.") {
			t.Errorf("the agent was asked %s", raw)
		}
	}
}

// Catches: an agent that is asked for what it cannot do.
func TestOldAgentKeepsTheRules(t *testing.T) {
	p := start(t)
	a := p.agent("chicago")
	mira := p.signIn("mira")
	if !p.view("chicago").Game || p.hub.Views(wire.Moderator)[0].Game {
		t.Fatal("the page is not for admins alone")
	}
	a.Change(func(*wire.Status) { a.Middle = true })
	a.Drop("")
	p.until("the older agent is there", func() bool { v := p.view("chicago"); return !v.Game && v.Profiles && v.State == "live" })
	before := len(a.Asked(""))
	if code, text := mira.get("/api/servers/chicago/queues"); code != 409 || !strings.Contains(text, "0.4.0") {
		t.Error(code, text)
	}
	if code, text := mira.post("/api/servers/chicago/actions/players-to-start", `{"players":2}`); code != 400 || !strings.Contains(text, "0.4.0") {
		t.Error(code, text)
	}
	for _, r := range a.Asked("")[before:] {
		if r.Actor.Name == "mira" {
			t.Errorf("the agent was asked %+v", r)
		}
	}
}

// Catches: a server that was taken over and answers with a list that fills the panel's memory.
func TestQueuesThatNeverEnd(t *testing.T) {
	p := start(t)
	h := p.hostile("taken")
	h.send("status", "", map[string]any{"server": map[string]any{"up": true}})
	go func() {
		rows := json.RawMessage("[" + strings.Repeat("{},", 300_000) + "{}]")
		for {
			_, raw, err := h.ws.Read(context.Background())
			if err != nil {
				return
			}
			var f wire.Frame
			if json.Unmarshal(raw, &f) == nil && f.Type == "request" {
				h.send("response", f.ID, map[string]any{"ok": true, "result": map[string]any{"cards": rows}})
			}
		}
	}()
	mira := p.signIn("mira")
	p.until("the server is there", func() bool {
		for _, v := range p.hub.Views(wire.Admin) {
			if v.Name == "taken" {
				return v.Game
			}
		}
		return false
	})
	if code, text := mira.get("/api/servers/taken/queues"); code != 502 || !strings.Contains(text, "not valid") {
		t.Error(code, text)
	}
}

// Catches: a season, a slot or a reward other than what was chosen, and a secret in the overview of changes.
func TestMenuAndRewards(t *testing.T) {
	p := start(t)
	a := p.agent("chicago")
	mira := p.signIn("mira")
	for _, v := range []struct{ action, body, act, want, log string }{
		{"arcade-slot", `{"slot":3,"card":"` + duel + `"}`, "arcade.set", `{"group":"` + duel + `","slot":"3"}`, "Put Duel into slot 3 of the Arcade"},
		{"arcade-slot", `{"slot":1,"card":"none"}`, "arcade.set", `{"group":"none","slot":"1"}`, "Emptied slot 1 of the Arcade"},
		{"season", `{"season":30}`, "season.set", `{"season":"30"}`, "Changed the competitive season from 32 to 30"},
		{"economy", `{"xp":1.5}`, "economy.set", `{"xp_multiplier":"1.5"}`, "Set XP to 1.5 times the usual"},
		{"economy", `{"value":"progression"}`, "economy.set", `{"mode":"progression"}`, "Set loot boxes to progression"},
		{"reward-create", `{"code":"welcome-1","per_account":1,"uses":50,"until":"7d","credits":300,"boxes":2,"label":"new players"}`, "reward.code.create",
			`{"box_type":"0","boxes":"2","code":"WELCOME-1","credits":"300","expires_in":"7d","label":"new players","max_uses":"50","per_account_limit":"1"}`,
			"Made the reward code WELCOME-1: 300 credits, 2 standard loot boxes"},
		{"reward-revoke", `{"code":"OLD-CODE"}`, "reward.code.revoke", `{"code":"OLD-CODE"}`, "Ended the reward code OLD-CODE"},
	} {
		if code, text := mira.post("/api/servers/chicago/actions/"+v.action, v.body); code != 200 {
			t.Fatal(v.action, code, text)
		}
		raw, _ := json.Marshal(lastAct(a, v.act))
		if string(raw) != v.want {
			t.Errorf("%s: the agent was asked %s", v.action, raw)
		}
		if _, text := mira.get("/api/audit"); !strings.Contains(text, v.log) {
			t.Errorf("%s: the audit log does not have %q", v.action, v.log)
		}
	}
	code, text := mira.get("/api/servers/chicago/changes")
	if code != 200 || !strings.Contains(text, `"competitive_season":30`) || !strings.Contains(text, "OW174_CHAT_BLOCK") || strings.Contains(text, "word word") || strings.Contains(text, "otter") {
		t.Error(code, text)
	}
	if _, text := mira.get("/api/servers/chicago/arcade"); !strings.Contains(text, `"slot":3,"group":"`+duel+`","name":"Duel","why":"operator"`) {
		t.Error(text)
	}
	if _, text := mira.get("/api/servers/chicago/rewards"); !strings.Contains(text, `"xp_multiplier":1.5`) || !strings.Contains(text, "WELCOME-1") || !strings.Contains(text, "revoked") {
		t.Error(text)
	}
	before := len(a.Asked("act"))
	for _, bad := range []struct{ action, body string }{
		{"arcade-slot", `{"slot":8,"card":"none"}`}, {"arcade-slot", `{"slot":1}`}, {"arcade-reset", `{"slot":-1}`}, {"season", `{}`}, {"economy", `{}`}, {"economy", `{"xp":0}`}, {"economy", `{"value":"cash"}`},
		{"reward-create", `{"code":"OK-CODE","per_account":1}`}, {"reward-create", `{"code":"a b","per_account":1,"credits":5}`}, {"reward-create", `{"code":"OK-CODE","per_account":1,"credits":-5}`},
		{"reward-create", `{"code":"OK-CODE","credits":5}`}, {"reward-create", `{"code":"OK-CODE","per_account":1,"boxes":5,"box_type":99}`}, {"reward-revoke", `{}`},
	} {
		if code, text := mira.post("/api/servers/chicago/actions/"+bad.action, bad.body); code != 400 {
			t.Errorf("%s %s: %d %s", bad.action, bad.body, code, text)
		}
	}
	for _, r := range a.Asked("act")[before:] {
		if raw := fmt.Sprintf("%s", r.Args); strings.Contains(raw, ".set") || strings.Contains(raw, ".code.") || strings.Contains(raw, ".reset") {
			t.Errorf("the agent was asked %s", raw)
		}
	}
}

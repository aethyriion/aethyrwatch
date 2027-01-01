package web_test

import (
	"encoding/json"
	"strings"
	"testing"
)

// Catches: a tool that reaches another player, bot or team than the one on the page, and one that a moderator can use.
func TestMatchTools(t *testing.T) {
	p := start(t)
	a := p.agent("chicago")
	mira, ivo := p.signIn("mira"), p.signIn("ivo")
	match := p.view("chicago").MatchList[0]
	path := "/api/servers/chicago/matches/" + match.ID
	var is struct {
		Label   string
		Players []struct {
			Account string
			Team    int
		}
	}
	code, text := ivo.get(path)
	if err := json.Unmarshal([]byte(text), &is); code != 200 || err != nil || len(is.Players) != match.Players || is.Players[1].Team != 2 {
		t.Fatal(code, text, err)
	}
	name, other := is.Players[0].Account, is.Players[1].Account
	const hero, bot = "0x02E0000000000001", "0x00000101"
	on := func(s string) string {
		return strings.NewReplacer("NAME", name, "OTHER", other, "HERO", hero, "BOT", bot).Replace(s)
	}
	for _, v := range []struct{ action, body, act, want, log string }{
		{"bot-add", `{"name":"NAME","hero":"HERO","value":"ally,follow"}`, "bot", `{"account":"NAME","hero":"HERO","mode":"ally,follow"}`, "Added an allied bot that follows them to the match of NAME"},
		{"bot-change", `{"name":"NAME","bot":"BOT","kind":"hurt","percent":50}`, "bot.hurt", `{"account":"NAME","bot":"BOT","share":"0.5"}`, "Hurt a bot of NAME down to 50%"},
		{"bot-change", `{"name":"NAME","bot":"BOT","kind":"heal","percent":100}`, "player.heal", `{"account":"NAME","bot":"BOT","share":"1"}`, "Healed a bot of NAME to 100%"},
		{"bot-change", `{"name":"NAME","bot":"BOT","kind":"ult","percent":100}`, "bot.ult", `{"account":"NAME","bot":"BOT","share":"1"}`, "Charged the ultimate of a bot of NAME by 100%"},
		{"bot-move", `{"name":"NAME","bot":"BOT","at":"1.5,0,-20.25"}`, "bot.teleport", `{"account":"NAME","at":"1.5,0,-20.25","bot":"BOT"}`, "Moved a bot of NAME to 1.5,0,-20.25"},
		{"bot-press", `{"name":"NAME","bot":"BOT","kind":"ultimate","seconds":2}`, "bot.press", `{"account":"NAME","bot":"BOT","buttons":"0x20","ticks":"125"}`, "Made a bot of NAME use its ultimate for 2 seconds"},
		{"player-hero", `{"name":"NAME","hero":"HERO"}`, "hero", `{"account":"NAME","hero":"HERO"}`, "Changed the hero of NAME to HERO"},
		{"player-move", `{"name":"NAME","at":"1,2,3"}`, "teleport", `{"account":"NAME","at":"1,2,3"}`, "Moved NAME to 1,2,3 in their match"},
		{"player-face", `{"name":"NAME","at":"1,2,3"}`, "player.face", `{"account":"NAME","at":"1,2,3"}`, "Turned the view of NAME to 1,2,3"},
		{"player-heal", `{"name":"NAME","percent":100}`, "player.heal", `{"account":"NAME","share":"1"}`, "Healed NAME to 100%"},
		{"player-ult", `{"name":"NAME","percent":25}`, "ult", `{"account":"NAME","share":"0.25"}`, "Charged the ultimate of NAME by 25%"},
		{"player-cooldowns", `{"name":"NAME"}`, "player.cooldown", `{"account":"NAME"}`, "Reset the cooldowns of NAME"},
		{"time-left", `{"name":"NAME","seconds":90}`, "phase-time", `{"account":"NAME","seconds":"90"}`, "Set the time left in the match of NAME to 90 seconds"},
		{"join-match", `{"name":"dorn","to":"NAME","team":2}`, "match.join", `{"account":"dorn","team":"1","with":"NAME"}`, "Put dorn into the match of NAME, on team 2"},
	} {
		body := on(v.body)
		if code, text := ivo.post("/api/servers/chicago/actions/"+v.action, body); code != 403 {
			t.Errorf("%s as a moderator: %d %s", v.action, code, text)
		}
		if code, text := mira.post("/api/servers/chicago/actions/"+v.action, body); code != 200 {
			t.Fatal(v.action, code, text)
		}
		if raw, _ := json.Marshal(lastAct(a, v.act)); string(raw) != on(v.want) {
			t.Errorf("%s: the agent was asked %s", v.action, raw)
		}
		if _, text := mira.get("/api/audit"); !strings.Contains(text, on(v.log)) {
			t.Errorf("%s: the audit log does not have %q", v.action, on(v.log))
		}
	}
	// The bot is in this match's tools, with the id that the acts take, and not in another match's.
	if code, text := mira.get(path + "/tools"); code != 200 || !strings.Contains(text, `"entity":"`+bot+`"`) || !strings.Contains(text, `"position":[`) || !strings.Contains(text, hero) {
		t.Error(code, text)
	}
	if code, text := mira.get("/api/servers/chicago/matches/" + p.view("chicago").MatchList[1].ID + "/tools"); code != 200 || strings.Contains(text, `"entity"`) {
		t.Error(code, text)
	}
	if code, text := mira.post("/api/servers/chicago/actions/bots-remove", on(`{"name":"NAME"}`)); code != 200 {
		t.Error(code, text)
	}
	if code, _ := ivo.get(path + "/tools"); code != 403 {
		t.Error("a moderator reads the tools:", code)
	}
	if code, text := ivo.get("/api/servers/chicago/matches/0123456789ABCDEF-0123456789ABCDEF"); code != 404 {
		t.Error(code, text)
	}
	before := len(a.Asked("act"))
	for _, bad := range []struct{ action, body string }{
		{"bot-add", `{"name":"NAME","hero":"Hero A","value":"ally"}`}, {"bot-add", `{"name":"NAME","hero":"HERO","value":"god"}`}, {"bot-change", `{"name":"NAME","bot":"all","kind":"hurt","percent":0}`},
		{"bot-change", `{"name":"NAME","bot":"BOT","kind":"hurt"}`}, {"bot-change", `{"name":"NAME","bot":"BOT","kind":"hurt","percent":101}`}, {"bot-move", `{"name":"NAME","bot":"BOT","at":"1,2"}`},
		{"bot-press", `{"name":"NAME","bot":"BOT","kind":"fire"}`}, {"bot-press", `{"name":"NAME","bot":"BOT","kind":"0x01","seconds":1}`}, {"player-move", `{"name":"NAME","at":"NaN,0,0"}`}, {"player-heal", `{"name":"NAME"}`},
		{"time-left", `{"name":"NAME","seconds":0}`}, {"join-match", `{"name":"dorn","to":"NAME","team":0}`}, {"join-match", `{"name":"dorn","team":1}`}, {"bots-remove", `{}`},
	} {
		if code, text := mira.post("/api/servers/chicago/actions/"+bad.action, on(bad.body)); code != 400 {
			t.Errorf("%s %s: %d %s", bad.action, bad.body, code, text)
		}
	}
	for _, r := range a.Asked("act")[before:] {
		if r.Actor.Name == "mira" {
			t.Errorf("the agent was asked %s", r.Args)
		}
	}
}

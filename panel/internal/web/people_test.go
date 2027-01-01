package web_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/aethyriion/aethyrwatch/panel/internal/wire"
)

// Catches: a letter or a ban other than the one that was chosen, and an address that ends up in the audit log.
func TestOnePlayer(t *testing.T) {
	p := start(t)
	a := p.agent("chicago")
	mira, ivo := p.signIn("mira"), p.signIn("ivo")
	for _, v := range []struct {
		who                          *person
		action, body, act, want, log string
	}{
		{ivo, "message", `{"name":"pike","kind":"notice","text":"Please mind your words"}`, "account.notice", `{"name":"pike","text":"Please mind your words"}`, "Sent pike a notice: Please mind your words"},
		{ivo, "message", `{"name":"pike","kind":"chat","text":"Hello"}`, "account.say", `{"name":"pike","text":"Hello"}`, "Sent pike a chat line: Hello"},
		{ivo, "letter", `{"name":"pike","kind":"sabotage"}`, "account.letter", `{"name":"pike","type":"sabotage"}`, "Gave pike a warning about inactivity or sabotage"},
		{ivo, "unavoid", `{"name":"pike","to":"gorse"}`, "account.unavoid", `{"name":"pike","player":"gorse"}`, "pike no longer avoids gorse as a teammate"},
		{mira, "challenge", `{"name":"pike","value":"remix_a"}`, "challenge.set", `{"account":"pike","challenge":"remix_a"}`, "Gave pike the hero challenge remix_a"},
		{mira, "side", `{"name":"pike","value":"defend"}`, "team.set", `{"account":"pike","side":"defend"}`, "pike always defends now"},
		{mira, "item", `{"name":"pike","value":"0x0250000000000002","on":true}`, "account.give", `{"items":"0x0250000000000002","name":"pike"}`, "Gave pike the item 0x0250000000000002"},
		{mira, "greet", `{"name":"pike"}`, "event.greet", `{"account":"pike"}`, "Let the event greet pike again"},
		{mira, "start", `{"name":"pike","map":"` + mapA + `","mode":"0x0230000000000001","players":3}`, "start", `{"account":"pike","mode":"0x0230000000000001","players":"3","what":"` + mapA + `"}`, "Started a map for pike"},
		{mira, "start", `{"name":"pike","map":"practice"}`, "start", `{"account":"pike","what":"practice"}`, "Started the Practice Range for pike"},
		{mira, "test-ban", `{"name":"pike"}`, "account.testban", `{"name":"pike"}`, "Tried a ban out on pike"},
		{mira, "ban-addresses", `{"name":"pike","reason":"three accounts"}`, "account.ban-ip", `{"name":"pike","reason":"three accounts"}`, "Banned pike and their addresses: 2 addresses barred"},
		{mira, "ban-address", `{"name":"pike","value":"203.0.113.9"}`, "account.ban-address", `{"address":"203.0.113.9","name":"pike"}`, "Barred one more address of pike"},
	} {
		if code, text := v.who.post("/api/servers/chicago/actions/"+v.action, v.body); code != 200 {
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
	if _, text := mira.get("/api/audit"); strings.Contains(text, "203.0.113.9") {
		t.Error("the audit log has an address")
	}
	if code, text := ivo.get("/api/servers/chicago/accounts/pike/avoids"); code != 200 || !strings.Contains(text, "fenwick") || strings.Contains(text, "gorse") {
		t.Error(code, text)
	}
	if code, text := ivo.get("/api/servers/chicago/suspects"); code != 200 || !strings.Contains(text, "no mouse makes") {
		t.Error(code, text)
	}
	if code, text := mira.get("/api/servers/chicago/accounts/pike/items/Hero%20A?kind=skin"); code != 200 || !strings.Contains(text, `"guid":"0x0250000000000002","name":"","rarity":"Rare","owned":true,"kind":"skin"`) {
		t.Error(code, text)
	}
	if code, text := mira.get("/api/servers/chicago/accounts/pike/items/none?kind=everything"); code != 400 {
		t.Error(code, text)
	}
	before := len(a.Asked("act"))
	for _, bad := range []struct{ action, body string }{
		{"message", `{"name":"pike","text":"x"}`}, {"message", `{"name":"pike","kind":"chat","text":"a\nb"}`}, {"letter", `{"name":"pike","kind":"prize"}`}, {"letter", `{"kind":"chat"}`},
		{"side", `{"name":"pike","value":"left"}`}, {"challenge", `{"name":"pike"}`}, {"start", `{"name":"pike","map":"Map A"}`}, {"start", `{"name":"pike","map":"` + mapA + `","players":13}`},
		{"ban-address", `{"name":"pike","value":"pike.example"}`}, {"ban-addresses", `{}`}, {"test-ban", `{}`}, {"item", `{"name":"pike","value":"all","on":true}`}, {"item", `{"name":"pike","value":"0x01,0x02"}`},
	} {
		if code, text := mira.post("/api/servers/chicago/actions/"+bad.action, bad.body); code != 400 {
			t.Errorf("%s %s: %d %s", bad.action, bad.body, code, text)
		}
	}
	for _, r := range a.Asked("act")[before:] {
		if r.Actor.Name == "mira" {
			t.Errorf("the agent was asked %s", fmt.Sprintf("%s", r.Args))
		}
	}
	// What an older agent knows too goes on working with it.
	a.Change(func(*wire.Status) { a.Middle = true })
	a.Drop("")
	p.until("the older agent is there", func() bool { v := p.view("chicago"); return !v.Game && v.State == "live" })
	if code, text := ivo.post("/api/servers/chicago/actions/letter", `{"name":"kesk","kind":"chat"}`); code != 200 {
		t.Error(code, text)
	}
	if code, text := mira.post("/api/servers/chicago/actions/side", `{"name":"kesk","value":"attack"}`); code != 400 || !strings.Contains(text, "0.4.0") {
		t.Error(code, text)
	}
}

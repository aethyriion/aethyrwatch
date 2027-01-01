package web_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/aethyriion/aethyrwatch/panel/internal/fake"
	"github.com/aethyriion/aethyrwatch/panel/internal/wire"
)

type profile struct {
	Has struct {
		Level, Credits int
		CompPoints     int `json:"comp_points"`
		Boxes          []struct{ Type, Count int }
	}
	Event   string
	Ratings map[string]int
	Heroes  []struct{ ID, Name string }
}

func (b *person) profile(t *testing.T, name string) (p profile) {
	t.Helper()
	code, text := b.get("/api/servers/chicago/accounts/" + name + "/profile")
	if err := json.Unmarshal([]byte(text), &p); code != 200 || err != nil {
		t.Fatal(code, text, err)
	}
	return p
}

// lastAct gives the arguments of the newest request for an act.
func lastAct(a *fake.Agent, name string) map[string]string {
	var found map[string]string
	for _, r := range a.Asked("act") {
		raw, _ := json.Marshal(r.Args)
		var in wire.Act
		if json.Unmarshal(raw, &in) == nil && in.Act == name {
			found = in.Args
		}
	}
	return found
}

// Catches: a number that nobody changed sent back over what the player earned meanwhile, a box count that is set instead of
// added to, and an audit entry without the old value.
func TestEditProfile(t *testing.T) {
	p := start(t)
	a := p.agent("chicago")
	mira := p.signIn("mira")
	was := mira.profile(t, "pike")
	if was.Has.Level == 0 || was.Ratings["tank"] == 0 || was.Ratings["open"] != 0 || was.Event != "off" || fmt.Sprint(was.Heroes) != "[{Hero A Hero A} {Hero B Hero B} {Hero C Hero C} {0x02E0000000000A01 Training Bot (A01)} {0x02E0000000000A02 Training Bot (A02)}]" {
		t.Fatalf("%+v", was)
	}
	do := func(action, body, act, want, log string) {
		t.Helper()
		if code, text := mira.post("/api/servers/chicago/actions/"+action, body); code != 200 {
			t.Fatal(action, code, text)
		}
		got := lastAct(a, act)
		raw, _ := json.Marshal(got)
		if string(raw) != want {
			t.Errorf("%s: the agent was asked %s", action, raw)
		}
		if _, text := mira.get("/api/audit"); !strings.Contains(text, log) {
			t.Errorf("%s: the audit log does not have %q", action, log)
		}
	}
	n := func(v int) string { raw, _ := json.Marshal(v); return string(raw) }
	do("balance", `{"name":"pike","level":50,"credits":0}`, "account.balance", `{"credits":"0","level":"50","name":"pike"}`,
		"Changed pike: level "+n(was.Has.Level)+" to 50, credits "+n(was.Has.Credits)+" to 0")
	do("boxes", `{"name":"pike","boxes":5,"box_type":0}`, "account.balance", `{"box_type":"0","boxes":"+5","name":"pike"}`, "Gave pike 5 standard loot boxes: 3 to 8")
	do("boxes", `{"name":"pike","boxes":-1,"box_type":0}`, "account.balance", `{"box_type":"0","boxes":"-1","name":"pike"}`, "Took 1 standard loot box from pike: 8 to 7")
	do("rank", `{"name":"pike","queue":"tank","sr":2500}`, "account.sr", `{"name":"pike","queue":"tank","sr":"2500"}`, "Changed the SR of pike: tank "+n(was.Ratings["tank"])+" to 2500")
	do("rank", `{"name":"pike","queue":"all","sr":3000}`, "account.sr", `{"name":"pike","queue":"all","sr":"3000"}`, "tank 2500 to 3000, damage none to 3000")
	do("items", `{"name":"pike","hero":"Hero A","kind":"skin","on":true}`, "account.give", `{"hero":"Hero A","items":"all","kind":"skin","name":"pike"}`, "Unlocked all skins of Hero A for pike: 80 items")
	do("items", `{"name":"pike"}`, "account.take", `{"items":"all","name":"pike"}`, "Took every item from pike: 120 items")
	do("border", `{"name":"pike","value":"600"}`, "account.border", `{"level":"600","name":"pike"}`, "Gave pike the border of level 600")
	do("player-event", `{"name":"pike","event":"Event A"}`, "event.set", `{"account":"pike","event":"Event A"}`, "Turned on the event Event A for pike")
	do("comp-suspend", `{"name":"pike","until":"season"}`, "account.comp-suspend", `{"name":"pike","until":"season"}`, "for the rest of the season")

	is := mira.profile(t, "pike")
	if is.Has.Level != 50 || is.Has.Credits != 0 || is.Has.CompPoints != was.Has.CompPoints || is.Has.Boxes[0].Count != 7 || is.Ratings["open"] != 3000 || is.Event != "Event A" {
		t.Errorf("%+v", is)
	}
	if other := mira.profile(t, "kesk"); other.Has.Level == 50 {
		t.Error("somebody else was changed")
	}
	if code, text := mira.post("/api/servers/chicago/actions/boxes", `{"name":"pike","boxes":-8,"box_type":0}`); code != 409 || !strings.Contains(text, "cannot be changed") {
		t.Error("more boxes taken than there are:", code, text)
	}
	if code, _ := mira.get("/api/servers/chicago/accounts/nobody/profile"); code != 404 {
		t.Error("an unknown account:", code)
	}
}

// Catches: an edit sent to an agent that would refuse it, and a button that does not know.
func TestOldAgentCannotEdit(t *testing.T) {
	p := start(t)
	a := p.agent("chicago")
	mira := p.signIn("mira")
	if !p.view("chicago").Profiles {
		t.Fatal("a new agent cannot edit")
	}
	if p.hub.Views(wire.Moderator)[0].Profiles {
		t.Error("a moderator is offered the editor")
	}
	a.Change(func(*wire.Status) { a.Old = true })
	a.Drop("")
	p.until("the older agent is there", func() bool { return !p.view("chicago").Profiles && p.view("chicago").State == "live" })
	before := len(a.Asked(""))
	if code, text := mira.get("/api/servers/chicago/accounts/pike/profile"); code != 409 || !strings.Contains(text, "too old") {
		t.Error(code, text)
	}
	if code, text := mira.post("/api/servers/chicago/actions/balance", `{"name":"pike","level":50}`); code != 400 || !strings.Contains(text, "too old") {
		t.Error(code, text)
	}
	for _, r := range a.Asked("")[before:] {
		if r.Actor.Name == "mira" {
			t.Errorf("the agent was asked %+v", r)
		}
	}
}

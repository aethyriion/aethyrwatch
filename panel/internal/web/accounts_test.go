package web_test

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/aethyriion/aethyrwatch/panel/internal/fake"
	"github.com/aethyriion/aethyrwatch/panel/internal/hub"
	"github.com/aethyriion/aethyrwatch/panel/internal/images"
	"github.com/aethyriion/aethyrwatch/panel/internal/wire"
)

// Catches: an action on "Wren" that changes "wren", or a list that shows one of the two.
func TestNamesThatDifferInCapitals(t *testing.T) {
	p := start(t)
	a := p.agent("chicago")
	mira := p.signIn("mira")
	type account struct {
		Name   string
		Banned bool
		Admin  bool
	}
	list := func() map[string]account {
		t.Helper()
		_, text := mira.get("/api/servers/chicago/accounts")
		var all struct{ Accounts []account }
		if err := json.Unmarshal([]byte(text), &all); err != nil {
			t.Fatal(err, text)
		}
		m := map[string]account{}
		for _, v := range all.Accounts {
			m[v.Name] = v
		}
		return m
	}
	if v := list(); v["wren"].Name == "" || v["Wren"].Name == "" {
		t.Fatal("the list does not have both")
	}
	for _, step := range []struct{ action, body, act string }{
		{"game-admin", `{"name":"Wren","on":true}`, "account.admin"},
		{"password", `{"name":"Wren","password":"correct horse battery"}`, "account.password"},
		{"ban", `{"name":"Wren","reason":"x"}`, "account.ban"},
	} {
		if code, text := mira.post("/api/servers/chicago/actions/"+step.action, step.body); code != 200 {
			t.Fatal(step.action, code, text)
		}
		asked := a.Asked("")
		raw := ""
		for _, q := range asked {
			if r, _ := json.Marshal(q.Args); strings.Contains(string(r), step.act) || q.Action == step.act {
				raw = string(r)
			}
		}
		if !strings.Contains(raw, `"Wren"`) {
			t.Errorf("%s: the agent was asked %s", step.action, raw)
		}
	}
	if v := list(); !v["Wren"].Banned || !v["Wren"].Admin || v["wren"].Banned || v["wren"].Admin {
		t.Errorf("the wrong one was changed: %+v %+v", v["Wren"], v["wren"])
	}
	if code, text := mira.post("/api/servers/chicago/actions/delete-account", `{"name":"Wren"}`); code != 200 {
		t.Fatal(code, text)
	}
	if v := list(); v["Wren"].Name != "" || v["wren"].Name == "" {
		t.Error("the wrong one was deleted")
	}
	if code, text := mira.get("/api/audit"); code != 200 || !strings.Contains(text, "Deleted the account Wren") || strings.Contains(text, "Deleted the account wren") {
		t.Error("the audit log does not name the right one")
	}
}

// Catches: a deletion while an update runs, which a rollback would undo.
func TestNoDeletionWhileAnOperationRuns(t *testing.T) {
	p := start(t)
	a := p.agent("chicago")
	a.Stuck()
	mira := p.signIn("mira")
	if code, text := mira.post("/api/servers/chicago/actions/update", `{"digest":"`+fake.Digest("b7d03e1")+`"}`); code != 200 {
		t.Fatal(code, text)
	}
	p.until("the update runs", func() bool { return p.view("chicago").Operation != nil })
	code, text := mira.post("/api/servers/chicago/actions/delete-account", `{"name":"sable"}`)
	if code != 400 || !strings.Contains(text, "the update is still running, and no account can be deleted until it is over") {
		t.Error(code, text)
	}
	for _, q := range a.Asked("act") {
		if raw, _ := json.Marshal(q.Args); strings.Contains(string(raw), "account.delete") {
			t.Error("the agent was asked all the same")
		}
	}
}

// Catches: a 0 where an older agent says nothing, and a backup's size that is another backup's.
func TestOptionalStatusFields(t *testing.T) {
	p := start(t)
	a := p.agent("chicago")
	p.until("the players in matches are known", func() bool { v := p.view("chicago"); return v.InMatches != nil && *v.InMatches == 31 })
	day := time.Date(2026, 12, 30, 11, 0, 0, 0, time.UTC)
	later, size := day.Add(time.Hour), int64(48213)
	a.Change(func(st *wire.Status) { st.Backup = wire.Backup{Made: &day, Stored: &day, Size: &size} })
	p.until("the backup's size is the agent's", func() bool { return p.view("chicago").Backup.Size == size })
	a.Change(func(st *wire.Status) { st.Backup = wire.Backup{Made: &later, Stored: &day, Size: &size} })
	p.until("the size of one that is not stored is not shown", func() bool { return p.view("chicago").Backup.Size == 0 })

	older := p.agent("frankfurt")
	older.Change(func(st *wire.Status) { older.Old, st.Server.InMatches, st.Backup.Size = true, nil, nil })
	p.until("the older agent's status came", func() bool { return p.view("frankfurt").InMatches == nil })
	if v := p.view("frankfurt"); v.State != hub.Live || v.Players != 37 || v.Backup.Size != 0 {
		t.Errorf("%+v", v)
	}
	if code, text := p.signIn("mira").post("/api/servers/frankfurt/actions/backup", `{}`); code != 200 {
		t.Error(code, text)
	}
	p.until("its backup's size is the upload's", func() bool { return p.view("frankfurt").Backup.Size == 3_100_000 })
}

// Catches: a private registry that looks like "no new version", and its message in a moderator's view.
func TestRegistryRefuses(t *testing.T) {
	p := start(t)
	p.agent("chicago")
	mira, ivo := p.signIn("mira"), p.signIn("ivo")
	const why = "The registry refuses."
	p.registry.Refuse(images.Problem(why))
	if code, text := mira.post("/api/images/look", `{}`); code != 502 || !strings.Contains(text, why) {
		t.Error(code, text)
	}
	if code, _ := ivo.post("/api/images/look", `{}`); code != 403 {
		t.Error("a moderator looked:", code)
	}
	if v := p.hub.Views(wire.Admin)[0]; v.NoUpdates != why {
		t.Errorf("an admin reads %q", v.NoUpdates)
	}
	if v := p.hub.Views(wire.Moderator)[0]; v.NoUpdates != "" {
		t.Error("a moderator reads it")
	}
	p.registry.Publish("b7d03e1")
	if code, text := mira.post("/api/images/look", `{}`); code != 200 || p.hub.Views(wire.Admin)[0].NoUpdates != "" {
		t.Error("the message stays:", code, text)
	}
}

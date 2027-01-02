package store_test

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/aethyriion/aethyrwatch/panel/internal/store"
	"github.com/aethyriion/aethyrwatch/panel/internal/testdb"
	"github.com/aethyriion/aethyrwatch/panel/internal/wire"
)

var key = []byte("a key for the tests, of 32 bytes or more")

func open(t *testing.T, url string) *store.Store {
	t.Helper()
	s, err := store.Open(t.Context(), url, key)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	return s
}

func fill(t *testing.T, s *store.Store, n int) {
	t.Helper()
	for i := range n {
		if _, err := s.Audit.Add(t.Context(), store.Entry{Actor: "mira", Role: wire.Admin, Server: "chicago", Action: "kick", Text: fmt.Sprintf("Kicked p%d \x00 \xff ü", i), Result: store.OK}); err != nil {
			t.Fatal(err)
		}
	}
}

// Catches: a chain that breaks by itself, through what Postgres changes in a row, through a restart or through two writers.
func TestAuditHolds(t *testing.T) {
	url := testdb.New(t)
	s := open(t, url)
	fill(t, s, 3)
	s2 := open(t, url)
	var wg sync.WaitGroup
	for range 10 {
		wg.Go(func() { fill(t, s, 2) })
	}
	wg.Wait()
	if n, err := s.Audit.Verify(t.Context()); n != 23 || err != nil {
		t.Fatal(n, err)
	}
	fill(t, s2, 1) // it follows on the end that the other one wrote
	if n, err := s2.Audit.Verify(t.Context()); n != 24 || err != nil {
		t.Fatal(n, err)
	}
}

func TestAuditIsAppendOnly(t *testing.T) {
	url := testdb.New(t)
	s := open(t, url)
	fill(t, s, 3)
	db, err := pgx.Connect(t.Context(), url)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close(context.Background())
	for _, q := range []string{`UPDATE audit SET actor = 'ivo'`, `DELETE FROM audit`, `TRUNCATE audit`, `UPDATE audit SET actor = 'ivo' WHERE false`} {
		if _, err := db.Exec(t.Context(), q); err == nil {
			t.Errorf("%s worked", q)
		}
	}
}

// Catches: a change made by someone who rules the database, and so can take the trigger away.
func TestAuditShowsTampering(t *testing.T) {
	for name, q := range map[string]string{
		"changed":        `UPDATE audit SET actor = 'ivo' WHERE seq = 2`,
		"result changed": `UPDATE audit SET result = 'failed' WHERE seq = 5`,
		"removed":        `DELETE FROM audit WHERE seq = 3`,
		"cut off":        `DELETE FROM audit WHERE seq > 3`,
		"emptied":        `TRUNCATE audit`,
		"added":          `INSERT INTO audit SELECT 6, now(), actor, role, server, action, text, detail, result, request, mac FROM audit WHERE seq = 5`,
	} {
		t.Run(name, func(t *testing.T) {
			url := testdb.New(t)
			s := open(t, url)
			fill(t, s, 5)
			db, err := pgx.Connect(t.Context(), url)
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close(context.Background())
			if _, err := db.Exec(t.Context(), `ALTER TABLE audit DISABLE TRIGGER ALL; `+q); err != nil {
				t.Fatal(err)
			}
			if _, err := s.Audit.Verify(t.Context()); !errors.Is(err, store.ErrTampered) {
				t.Error("it was not noticed:", err)
			}
			fill(t, s, 1)
			if _, err := s.Audit.Verify(t.Context()); !errors.Is(err, store.ErrTampered) {
				t.Error("one more entry hides it:", err)
			}
		})
	}
}

func TestAuditList(t *testing.T) {
	s := open(t, testdb.New(t))
	add := func(e store.Entry) int64 {
		seq, err := s.Audit.Add(t.Context(), e)
		if err != nil {
			t.Fatal(err)
		}
		return seq
	}
	req := add(store.Entry{Actor: "ivo", Role: wire.Moderator, Server: "chicago", Action: "end-match", Text: "Ended Match 9", Result: store.Asked})
	add(store.Entry{Actor: "agent", Role: store.Agent, Server: "chicago", Action: "backup", Text: "Stored the daily backup", Result: store.OK})
	add(store.Entry{Actor: "ivo", Role: wire.Moderator, Server: "chicago", Action: "end-match", Text: "Ended Match 9, 8 players sent home", Result: store.OK, Request: req})
	list := func(f store.Filter) (texts []string) {
		f.Limit = 10
		all, err := s.Audit.List(t.Context(), f)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range all {
			texts = append(texts, e.Text+"/"+e.Result)
		}
		return texts
	}
	both := "[Stored the daily backup/ok Ended Match 9, 8 players sent home/ok]"
	for want, f := range map[string]store.Filter{both: {}, "[Stored the daily backup/ok]": {Who: "agent"}, "[Ended Match 9, 8 players sent home/ok]": {Who: "staff"}, "[]": {Text: "100%"}} {
		if got := fmt.Sprint(list(f)); got != want {
			t.Errorf("%+v: %s", f, got)
		}
	}
	if got := list(store.Filter{Text: "SENT HOME"}); len(got) != 1 {
		t.Error(got)
	}
	if got := list(store.Filter{Before: req + 1}); len(got) != 1 {
		t.Error(got)
	}
	if _, err := s.Audit.Add(t.Context(), store.Entry{Role: wire.Admin, Result: store.OK, Request: req}); err == nil {
		t.Error("a request got a second result")
	}
}

func TestSessions(t *testing.T) {
	s := open(t, testdb.New(t))
	add := func(cookie string, life time.Duration) {
		if err := s.AddSession(t.Context(), cookie, store.Session{Name: "mira", Role: wire.Admin, CSRF: "x", Expires: time.Now().Add(life), Token: []byte{1}}); err != nil {
			t.Fatal(err)
		}
	}
	add("good", time.Hour)
	add("over", -time.Second)
	if v, err := s.Session(t.Context(), "good", time.Hour); err != nil || v.Name != "mira" {
		t.Error(v, err)
	}
	if _, err := s.Session(t.Context(), "over", time.Hour); !errors.Is(err, store.ErrNone) {
		t.Error("a session outlived its end")
	}
	time.Sleep(20 * time.Millisecond)
	if _, err := s.Session(t.Context(), "good", 10*time.Millisecond); !errors.Is(err, store.ErrNone) {
		t.Error("an idle session goes on")
	}
	if err := s.EndSession(t.Context(), "good"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Session(t.Context(), "good", time.Hour); !errors.Is(err, store.ErrNone) {
		t.Error("a session outlived the sign-out")
	}
}

// Catches: a log from before there were subjects that looks tampered with, and a subject that somebody can change.
func TestAuditSubjects(t *testing.T) {
	url := testdb.New(t)
	s := open(t, url)
	fill(t, s, 3)
	db, err := pgx.Connect(t.Context(), url)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close(context.Background())
	old := `ALTER TABLE audit DROP COLUMN subject, DROP CONSTRAINT audit_role_check, ADD CONSTRAINT audit_role_check CHECK (role IN ('admin', 'moderator', 'agent')); ALTER TABLE servers DROP COLUMN public`
	if _, err := db.Exec(t.Context(), old); err != nil {
		t.Fatal(err)
	}
	s = open(t, url)
	if _, err := s.Audit.Add(t.Context(), store.Entry{Actor: "guest", Subject: "0f3a", Role: store.Visitor, Action: "sign-in", Text: "Tried to sign in", Result: store.Failed}); err != nil {
		t.Fatal(err)
	}
	if n, err := s.Audit.Verify(t.Context()); n != 4 || err != nil {
		t.Fatal(n, err)
	}
	if _, err := db.Exec(t.Context(), `ALTER TABLE audit DISABLE TRIGGER ALL; UPDATE audit SET subject = '' WHERE seq = 4`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Audit.Verify(t.Context()); !errors.Is(err, store.ErrTampered) {
		t.Error("a removed subject was not noticed:", err)
	}
}

// Catches: operations and backups that stay for ever, and a date on the public page that goes with them.
func TestTidy(t *testing.T) {
	s := open(t, testdb.New(t))
	began := time.Now().Add(-time.Hour).UTC().Truncate(time.Second)
	for _, server := range []string{"chicago", "frankfurt"} {
		if _, err := s.AddServer(t.Context(), server, server, []byte(server), false); err != nil {
			t.Fatal(err)
		}
	}
	save := func(server string, i int, kind string) {
		at := began.Add(time.Duration(i) * time.Second)
		op := &store.Operation{Operation: wire.Operation{ID: fmt.Sprint("op", i), Kind: kind, Phase: wire.Finished, OK: true, Began: at, Ended: at}}
		if _, err := s.SaveOperation(t.Context(), server, op); err != nil {
			t.Fatal(err)
		}
		if err := s.SaveBackup(t.Context(), server, wire.BackupFile{Name: fmt.Sprint("b", i), Size: 1, Created: at}); err != nil {
			t.Fatal(err)
		}
	}
	save("frankfurt", 0, wire.Restart)
	save("chicago", 0, wire.Update)
	for i := range 150 {
		save("chicago", i+1, wire.Restart)
	}
	if err := s.Tidy(t.Context()); err != nil {
		t.Fatal(err)
	}
	if at, err := s.LastUpdate(t.Context(), "chicago"); err != nil || !at.Equal(began) {
		t.Error("the last update is gone:", at, err)
	}
	if op, err := s.LastOperation(t.Context(), "frankfurt"); err != nil || op == nil {
		t.Error("the other server's operation is gone:", err)
	}
	for name, want := range map[string]bool{"b150": true, "b51": true, "b50": false} {
		if is, err := s.HasBackup(t.Context(), "chicago", name); is != want || err != nil {
			t.Error(name, is, err)
		}
	}
	if _, err := s.SaveOperation(t.Context(), "chicago", &store.Operation{Operation: wire.Operation{ID: "op130", Phase: wire.Finished}}); err != nil {
		t.Fatal(err)
	}
}

// Catches: an address of the panel that leads to another server, or nowhere, after a start of the panel or a new label.
func TestServerIDs(t *testing.T) {
	url := testdb.New(t)
	s, ids := open(t, url), map[string]string{}
	for _, name := range []string{"chicago", "chicago-2"} {
		id, err := s.AddServer(t.Context(), name, "Chicago", []byte(name), false)
		if err != nil || !regexp.MustCompile("^[0-9a-f]{12}$").MatchString(id) {
			t.Fatal(id, err)
		}
		ids[name] = id
	}
	if ids["chicago"] == ids["chicago-2"] {
		t.Fatal("two servers have one ID")
	}
	label, yes := "Chicago, big", true
	if err := s.Describe(t.Context(), "chicago", store.Describe{Label: &label}); err != nil {
		t.Fatal(err)
	}
	if err := s.Describe(t.Context(), "chicago", store.Describe{Temporary: &yes}); err != nil {
		t.Fatal(err)
	}
	if err := s.Describe(t.Context(), "nowhere", store.Describe{Label: &label}); !errors.Is(err, store.ErrNone) {
		t.Error("a server that is not there:", err)
	}
	list, err := open(t, url).Servers(t.Context()) // the schema runs again
	if err != nil || len(list) != 2 {
		t.Fatal(list, err)
	}
	for _, v := range list {
		if v.ID != ids[v.Name] {
			t.Errorf("%s had the ID %s and has %s", v.Name, ids[v.Name], v.ID)
		}
		if first := v.Name == "chicago"; (v.Label == label) != first || v.Temporary != first || v.Public {
			t.Errorf("%+v", v)
		}
	}
}

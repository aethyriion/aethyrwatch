package store_test

import (
	"context"
	"errors"
	"fmt"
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
			if name == "added" {
				fill(t, s, 1) // the forged row lies past the end that the panel knows, until the panel builds on it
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

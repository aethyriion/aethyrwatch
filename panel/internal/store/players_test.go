package store_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/aethyriion/aethyrwatch/panel/internal/store"
	"github.com/aethyriion/aethyrwatch/panel/internal/testdb"
	"github.com/aethyriion/aethyrwatch/panel/internal/wire"
)

func at(name string, level int64) wire.PlayerStats {
	return wire.PlayerStats{Account: name, Shown: name, LastOnline: 1_700_000_000, Stats: wire.Stats{Level: level, Ratings: map[string]int64{"tank": 2000 + level}}}
}

type history struct {
	*store.Store
	t  *testing.T
	db *pgx.Conn
}

func begin(t *testing.T) *history {
	url := testdb.New(t)
	db, err := pgx.Connect(t.Context(), url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close(context.Background()) })
	h := &history{open(t, url), t, db}
	for _, name := range []string{"chicago", "frankfurt"} {
		if _, err := h.AddServer(t.Context(), name, name, store.Hash("x"), false); err != nil {
			t.Fatal(err)
		}
	}
	return h
}

func (h *history) save(complete bool, deleted []string, list ...wire.PlayerStats) int64 {
	h.t.Helper()
	n, err := h.SaveProgress(h.t.Context(), "chicago", list, complete, deleted, 1000)
	if err != nil {
		h.t.Fatal(err)
	}
	return n
}

func (h *history) is(query string, want ...any) {
	h.t.Helper()
	var got string
	if err := h.db.QueryRow(h.t.Context(), query).Scan(&got); err != nil {
		h.t.Fatal(query, err)
	}
	if got != fmt.Sprint(want...) {
		h.t.Errorf("%s\n gives %s, want %s", query, got, fmt.Sprint(want...))
	}
}

func (h *history) do(query string) {
	h.t.Helper()
	if _, err := h.db.Exec(h.t.Context(), query); err != nil {
		h.t.Fatal(query, err)
	}
}

func TestProgress(t *testing.T) {
	h := begin(t)
	if n := h.save(true, nil, at("Alpha", 10), at("beta", 5)); n != 4 {
		t.Error("rows:", n)
	}
	h.is(`SELECT count(*)::text FROM stats.players WHERE first_seen IS NULL`, 2) // nobody knows since when they are there
	if n := h.save(true, nil, at("Alpha", 10), at("beta", 5)); n != 0 {
		t.Error("nothing changed, and rows were written:", n)
	}
	// Within the hour the last state counts, and an hour later a new row comes.
	h.save(true, nil, at("Alpha", 11), at("beta", 5))
	h.is(`SELECT string_agg(level::text, ',' ORDER BY at) FROM stats.history WHERE account = 'Alpha'`, 11)
	h.do(`UPDATE player_history SET hour = hour - interval '1 hour', at = at - interval '1 hour'`)
	h.save(true, nil, at("Alpha", 12), at("beta", 5))
	h.is(`SELECT string_agg(level::text || ':' || (ratings->>'tank'), ',' ORDER BY at) FROM stats.history WHERE account = 'Alpha'`, "11:2011,12:2012")
	h.is(`SELECT count(*)::text FROM stats.history WHERE account = 'beta'`, 1)
	// A new name to show is no new player.
	shown := at("Alpha", 12)
	shown.Shown = "Other"
	h.save(true, nil, shown, at("beta", 5), at("new", 1))
	h.is(`SELECT shown || (SELECT count(*) FROM stats.history x WHERE x.account = p.account) FROM stats.players p WHERE account = 'Alpha'`, "Other2")
	h.is(`SELECT string_agg(account, ',') FROM stats.players WHERE first_seen IS NOT NULL`, "new")
	// Another server with the same names has nothing to do with it.
	if _, err := h.SaveProgress(t.Context(), "frankfurt", []wire.PlayerStats{at("Alpha", 90)}, true, nil, 1000); err != nil {
		t.Fatal(err)
	}
	h.is(`SELECT count(*)::text FROM stats.players WHERE server = 'chicago'`, 3)
}

func TestForgetting(t *testing.T) {
	h := begin(t)
	names := `SELECT string_agg(account, ',' ORDER BY account COLLATE "C") FROM players`
	rest := `SELECT ((SELECT count(*) FROM player_history WHERE account = 'beta') + (SELECT count(*) FROM player_sessions WHERE account = 'beta') + (SELECT count(*) FROM player_edits WHERE account = 'beta'))::text`
	h.save(true, nil, at("Alpha", 1), at("beta", 1), at("gamma", 1))
	if _, _, err := h.SaveOnline(t.Context(), "chicago", []store.Online{{Account: "beta", State: "menu"}}, 10); err != nil {
		t.Fatal(err)
	}
	if err := h.SaveEdit(t.Context(), "chicago", "Beta", "Set"); err != nil {
		t.Fatal(err)
	}
	h.is(rest, 3)
	for range 5 { // an answer with a hole says nothing about who is missing
		h.save(false, []string{"beta"}, at("Alpha", 1))
	}
	h.is(names, "Alpha,beta,gamma")
	h.save(true, nil, at("Alpha", 1), at("gamma", 1))
	h.is(names, "Alpha,beta,gamma")
	h.save(true, nil, at("Alpha", 1), at("beta", 1), at("gamma", 1)) // it was there again: not twice in a row
	h.save(true, nil, at("Alpha", 1), at("gamma", 1))
	h.is(names, "Alpha,beta,gamma")
	h.save(true, nil, at("Alpha", 1), at("gamma", 1))
	h.is(names, "Alpha,gamma")
	h.is(rest, 0)
	// Staff deleted it: at once. But not while the profile is still there, as with two sign-ins of one player.
	h.save(true, []string{"GAMMA", "alpha"}, at("Alpha", 1))
	h.is(names, "Alpha")
}

func TestPlaySessions(t *testing.T) {
	h := begin(t)
	h.save(true, nil, at("Alpha", 1), at("beta", 1))
	online := func(want bool, list ...store.Online) {
		t.Helper()
		if _, unknown, err := h.SaveOnline(t.Context(), "chicago", list, 10); err != nil || unknown != want {
			t.Error(unknown, err)
		}
	}
	online(false, store.Online{Account: "alpha", State: "menu"}, store.Online{Account: "Alpha", State: "menu"}) // one player, two sign-ins
	h.do(`UPDATE player_sessions SET began = began - interval '2 minutes', seen = seen - interval '2 minutes'`)
	online(true, store.Online{Account: "Alpha", State: "match", Hero: "Hero"}, store.Online{Account: "stranger", State: "menu"})
	h.is(`SELECT count(*) || state || hero || (seen - began >= interval '2 minutes') || online FROM stats.sessions GROUP BY state, hero, seen, began, online`, "1matchHerotruetrue")
	h.do(`UPDATE player_sessions SET began = began - interval '1 hour', seen = seen - interval '1 hour'`)
	online(false, store.Online{Account: "Alpha", State: "queue"})
	h.is(`SELECT count(*) || ',' || count(*) FILTER (WHERE online) FROM stats.sessions`, "2,1")
	h.do(`UPDATE player_sessions SET began = began - interval '91 days', seen = seen - interval '91 days' WHERE state = 'match'`)
	if err := h.Tidy(t.Context()); err != nil {
		t.Fatal(err)
	}
	h.is(`SELECT string_agg(state, ',') FROM player_sessions`, "queue")
}

// Catches: a taken over game server that fills the database.
func TestProgressIsBounded(t *testing.T) {
	h := begin(t)
	many := func(from string) (list []wire.PlayerStats) {
		for i := range wire.MaxPlayers {
			list = append(list, at(fmt.Sprint(from, i), 1))
		}
		return list
	}
	if n, err := h.SaveProgress(t.Context(), "chicago", many("a"), false, nil, 300); err != nil || n != 300 {
		t.Error(n, err)
	}
	for _, from := range []string{"a", "b", "c"} {
		if _, err := h.SaveProgress(t.Context(), "chicago", many(from), false, nil, 100_000); err != nil {
			t.Fatal(err)
		}
	}
	h.is(`SELECT count(*)::text FROM players`, wire.MaxPlayers)
}

func TestGrafanaReadsOnlyTheViews(t *testing.T) {
	h := begin(t)
	h.do(`DO $$ BEGIN CREATE ROLE grafana; EXCEPTION WHEN duplicate_object OR unique_violation THEN END $$`)
	h.do(`DO $$ BEGIN EXECUTE format('REVOKE CONNECT ON DATABASE %I FROM PUBLIC', current_database()); END $$`) // as in the cluster
	open(t, h.db.Config().ConnString())                                                                         // the next start gives the rights
	h.is(`SELECT has_database_privilege('grafana', current_database(), 'CONNECT')::text`, true)
	h.do(`SET ROLE grafana`)
	for _, view := range []string{"players", "history", "sessions", "edits"} {
		h.do(`SELECT * FROM stats.` + view)
	}
	for _, q := range []string{`SELECT * FROM players`, `SELECT * FROM player_history`, `SELECT * FROM sessions`, `SELECT * FROM audit`, `SELECT * FROM servers`,
		`DELETE FROM stats.players`, `UPDATE stats.edits SET text = ''`, `CREATE TABLE stats.x (a int)`, `CREATE TABLE public.x (a int)`} {
		if _, err := h.db.Exec(t.Context(), q); err == nil {
			t.Errorf("%s worked", q)
		}
	}
}

func TestPlayersTrim(t *testing.T) {
	zero, one := 0, 1
	for name, c := range map[string]struct {
		in   wire.Players
		want bool
		left int
	}{
		"whole":        {wire.Players{Unread: &zero, Players: []wire.PlayerStats{at("a", 1)}}, true, 1},
		"a hole":       {wire.Players{Unread: &one, Players: []wire.PlayerStats{at("a", 1)}}, false, 1},
		"not said":     {wire.Players{Players: []wire.PlayerStats{at("a", 1)}}, false, 1},
		"an empty one": {wire.Players{Unread: &zero}, false, 0},
		"twice":        {wire.Players{Unread: &zero, Players: []wire.PlayerStats{at("a", 1), at("a", 2), at("", 1), at("x\x00", 1)}}, false, 1},
	} {
		if got := c.in.Trim(); got != c.want || len(c.in.Players) != c.left {
			t.Errorf("%s: %v %d", name, got, len(c.in.Players))
		}
	}
	p := wire.Players{Players: []wire.PlayerStats{at("a", 1)}}
	p.Players[0].LastOnline = 1 << 62
	if p.Trim(); p.Players[0].LastOnline != 0 {
		t.Errorf("%+v", p.Players[0])
	}
}

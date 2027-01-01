package web_test

import (
	"context"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/aethyriion/aethyrwatch/panel/internal/wire"
)

// Catches: a change or a deletion by staff that the players' history does not follow, and an agent's figures for moderators.
func TestPlayerHistory(t *testing.T) {
	p := start(t)
	a := p.agent("chicago")
	db, err := pgx.Connect(t.Context(), p.database)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close(context.Background()) })
	is := func(what, query string) {
		t.Helper()
		p.until(what, func() bool {
			var ok bool
			if err := db.QueryRow(t.Context(), query).Scan(&ok); err != nil {
				t.Fatal(query, err)
			}
			return ok
		})
	}
	is("everybody is in the history", `SELECT (SELECT count(*) FROM stats.players) = 212 AND (SELECT count(*) FROM stats.history) = 212`)
	for _, r := range a.Asked("players.stats") {
		if r.Actor.Role != wire.Admin || r.Actor.Name != "panel" {
			t.Errorf("%+v", r.Actor)
		}
	}
	mira := p.signIn("mira")
	if code, text := mira.post("/api/servers/chicago/actions/balance", `{"name":"pike","level":77}`); code != 200 {
		t.Fatal(code, text)
	}
	is("the change is in the history and marked", `SELECT EXISTS (SELECT FROM stats.history WHERE account = 'pike' AND level = 77) AND EXISTS (SELECT FROM stats.edits WHERE account = 'pike' AND text LIKE '%77%')`)
	if code, text := mira.post("/api/servers/chicago/actions/delete-account", `{"name":"pike"}`); code != 200 {
		t.Fatal(code, text)
	}
	is("the history has forgotten the account", `SELECT NOT EXISTS (SELECT FROM player_history WHERE account = 'pike') AND NOT EXISTS (SELECT FROM player_edits WHERE account = 'pike') AND (SELECT count(*) FROM players) = 211`)

	for who, want := range map[string]bool{"mira": true, "ivo": false} {
		p.web.Config.MetricsURL = "https://metrics.example"
		if _, text := p.signIn(who).get("/api/me"); strings.Contains(text, "metrics.example") != want {
			t.Error(who, text)
		}
	}
}

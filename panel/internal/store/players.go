package store

import (
	"context"
	"encoding/json"

	"github.com/jackc/pgx/v5"

	"github.com/aethyriion/aethyrwatch/panel/internal/wire"
)

// SaveProgress keeps how far the players of a server got. It writes at most the number of rows allowed, and tells how many it wrote.
// From a complete list the accounts that staff deleted are forgotten at once, and others when they are missing twice in a row.
func (s *Store) SaveProgress(ctx context.Context, server string, list []wire.PlayerStats, complete bool, deleted []string, most int) (rows int64, err error) {
	type row struct {
		Account    string     `json:"account"`
		Shown      string     `json:"shown"`
		LastOnline int64      `json:"last_online"`
		Stats      wire.Stats `json:"stats"`
	}
	all, names := make([]row, len(list)), make([]string, len(list))
	for i, p := range list {
		all[i], names[i] = row{p.Account, p.Shown, p.LastOnline, p.Stats}, p.Account
	}
	raw, err := json.Marshal(all)
	if err != nil {
		return 0, err
	}
	const given = `WITH given AS (SELECT account, shown, to_timestamp(nullif(last_online, 0)) AS last_online, stats
		FROM jsonb_to_recordset($2::jsonb) AS x (account text, shown text, last_online bigint, stats jsonb)) `
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, given+`UPDATE players p SET shown = g.shown, last_online = g.last_online, missing = 0 FROM given g
			WHERE p.server = $1 AND p.account = g.account AND (p.shown, p.last_online, p.missing) IS DISTINCT FROM (g.shown, g.last_online, 0)`, server, raw); err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, given+`INSERT INTO players (server, account, shown, last_online, first_seen)
			SELECT $1, account, shown, last_online, CASE WHEN EXISTS (SELECT FROM players WHERE server = $1) THEN now() END FROM given
			WHERE account NOT IN (SELECT account FROM players WHERE server = $1)
			LIMIT least($3, greatest(0, $4 - (SELECT count(*) FROM players WHERE server = $1)))`, server, raw, most, wire.MaxPlayers)
		if err != nil {
			return err
		}
		rows = tag.RowsAffected()
		tag, err = tx.Exec(ctx, given+`INSERT INTO player_history (server, account, hour, at, stats)
			SELECT p.server, p.account, date_trunc('hour', now()), now(), g.stats FROM given g JOIN players p ON p.server = $1 AND p.account = g.account
			LEFT JOIN LATERAL (SELECT stats FROM player_history h WHERE h.server = p.server AND h.account = p.account ORDER BY hour DESC LIMIT 1) last ON true
			WHERE last.stats IS DISTINCT FROM g.stats LIMIT $3
			ON CONFLICT (server, account, hour) DO UPDATE SET at = excluded.at, stats = excluded.stats`, server, raw, most-int(rows))
		if err != nil {
			return err
		}
		rows += tag.RowsAffected()
		if !complete {
			return nil
		}
		if _, err := tx.Exec(ctx, `UPDATE players SET missing = missing + 1 WHERE server = $1 AND account <> ALL($2)`, server, names); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `DELETE FROM players WHERE server = $1 AND account <> ALL($2)
			AND (missing >= 2 OR lower(account) IN (SELECT lower(x) FROM unnest($3::text[]) x))`, server, names, deleted)
		return err
	})
	return rows, err
}

// Online is a player who is connected now.
type Online struct {
	Account string `json:"account"`
	State   string `json:"state"`
	Hero    string `json:"hero"`
}

// SaveOnline keeps who plays. Somebody who was there in the last 3 minutes is in the same session still. New sessions are at most the
// number allowed. unknown tells that somebody plays who has no entry yet.
func (s *Store) SaveOnline(ctx context.Context, server string, list []Online, most int) (rows int64, unknown bool, err error) {
	raw, err := json.Marshal(list)
	if err != nil || len(list) == 0 {
		return 0, false, err
	}
	// Names that differ only in capitals are one player with one profile.
	const given = `WITH given AS (SELECT DISTINCT ON (p.account) p.account, x.state, x.hero FROM jsonb_to_recordset($2::jsonb) AS x (account text, state text, hero text)
		JOIN players p ON p.server = $1 AND lower(p.account) = lower(x.account) ORDER BY p.account) `
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, given+`UPDATE player_sessions s SET seen = now(), state = g.state, hero = g.hero FROM given g
			WHERE s.server = $1 AND s.account = g.account AND s.seen > now() - interval '3 minutes'`, server, raw); err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, given+`INSERT INTO player_sessions (server, account, began, seen, state, hero) SELECT $1, account, now(), now(), state, hero FROM given g
			WHERE NOT EXISTS (SELECT FROM player_sessions s WHERE s.server = $1 AND s.account = g.account AND s.seen > now() - interval '3 minutes') LIMIT $3`, server, raw, most)
		if err != nil {
			return err
		}
		rows = tag.RowsAffected()
		return tx.QueryRow(ctx, `SELECT EXISTS (SELECT FROM jsonb_to_recordset($2::jsonb) AS x (account text)
			WHERE lower(account) NOT IN (SELECT lower(account) FROM players WHERE server = $1))`, server, raw).Scan(&unknown)
	})
	return rows, unknown, err
}

// SaveEdit notes what staff changed on a player's progress. Of somebody without an entry there is nothing to mark.
func (s *Store) SaveEdit(ctx context.Context, server, account, text string) error {
	_, err := s.pool.Exec(ctx, `INSERT INTO player_edits (server, account, text) SELECT server, account, $3 FROM players WHERE server = $1 AND lower(account) = lower($2) LIMIT 1`,
		server, account, text)
	return err
}

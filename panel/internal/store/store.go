// Package store keeps the panel's state in Postgres.
package store

import (
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/aethyriion/aethyrwatch/panel/internal/wire"
)

//go:embed schema.sql
var schema string

// ErrNone means that there is no such row.
var ErrNone = errors.New("there is no such entry")

// ErrExists means that the name is taken.
var ErrExists = errors.New("there is one with that name already")

// The locks that Postgres holds for us, so that two panels never write the same thing at once.
const (
	lockSchema = 0x61770001
	lockAudit  = 0x61770002
)

// Store is the database.
type Store struct {
	pool  *pgxpool.Pool
	Audit *Audit
}

// Open connects and brings the schema up to date. auditKey keys the audit log's chain.
func Open(ctx context.Context, url string, auditKey []byte) (*Store, error) {
	c, err := pgxpool.ParseConfig(url)
	if err != nil {
		return nil, errors.New("DATABASE_URL is not valid") // the error itself can show the password
	}
	c.MaxConns = 5
	c.ConnConfig.ConnectTimeout = 5 * time.Second
	pool, err := pgxpool.NewWithConfig(ctx, c)
	if err != nil {
		return nil, errors.New("the database pool cannot be made")
	}
	s := &Store{pool: pool}
	err = pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, lockSchema); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, schema)
		return err
	})
	if err == nil {
		s.Audit = &Audit{pool: pool, key: auditKey}
		err = s.Audit.open(ctx)
	}
	if err != nil {
		pool.Close()
		return nil, fmt.Errorf("the database: %w", err)
	}
	return s, nil
}

// Close ends the connections.
func (s *Store) Close() { s.pool.Close() }

// Ping reports whether the database answers.
func (s *Store) Ping(ctx context.Context) error { return s.pool.Ping(ctx) }

// Hash is how tokens and session ids are kept. They are 32 random bytes, so a plain hash is enough.
func Hash(secret string) []byte {
	h := sha256.Sum256([]byte(secret))
	return h[:]
}

// Server is a game server as the panel knows it.
type Server struct {
	ID        string // in the panel's addresses; it never changes
	Name      string // what its agent signs in with, and what OTF, the backups and the metrics call it; it never changes either
	Label     string // what people see
	TokenHash []byte
	TokenMade time.Time
	Status    *wire.Status
	StatusAt  time.Time // zero: its agent never connected
	Accounts  *int
	Public    bool // on the public page
	Temporary bool // it comes and goes, as the test server
}

// Servers lists all servers by label.
func (s *Store) Servers(ctx context.Context) ([]Server, error) {
	rows, err := s.pool.Query(ctx, `SELECT id, name, label, token_hash, token_made, status, status_at, accounts, public, temporary FROM servers ORDER BY label, name`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (Server, error) {
		var v Server
		var raw []byte
		var at *time.Time
		if err := row.Scan(&v.ID, &v.Name, &v.Label, &v.TokenHash, &v.TokenMade, &raw, &at, &v.Accounts, &v.Public, &v.Temporary); err != nil {
			return v, err
		}
		if at != nil {
			v.StatusAt = *at
		}
		if raw != nil {
			v.Status = &wire.Status{}
			return v, json.Unmarshal(raw, v.Status)
		}
		return v, nil
	})
}

// AddServer makes a server that has not connected yet, and gives its ID.
func (s *Store) AddServer(ctx context.Context, name, label string, tokenHash []byte, temporary bool) (id string, err error) {
	err = s.pool.QueryRow(ctx, `INSERT INTO servers (name, label, token_hash, temporary) VALUES ($1, $2, $3, $4) RETURNING id`, name, label, tokenHash, temporary).Scan(&id)
	if e, ok := errors.AsType[*pgconn.PgError](err); ok && e.Code == "23505" {
		return "", ErrExists
	}
	return id, err
}

// SetToken replaces a server's token.
func (s *Store) SetToken(ctx context.Context, name string, tokenHash []byte) error {
	tag, err := s.pool.Exec(ctx, `UPDATE servers SET token_hash = $2, token_made = now() WHERE name = $1`, name, tokenHash)
	if err == nil && tag.RowsAffected() == 0 {
		return ErrNone
	}
	return err
}

// Describe changes what staff say of a server. nil leaves a thing as it is.
type Describe struct {
	Label     *string `json:"label"`
	Public    *bool   `json:"public"`
	Temporary *bool   `json:"temporary"`
}

// Describe changes a server's label, or whether it is public or temporary.
func (s *Store) Describe(ctx context.Context, name string, d Describe) error {
	tag, err := s.pool.Exec(ctx, `UPDATE servers SET label = coalesce($2, label), public = coalesce($3, public), temporary = coalesce($4, temporary) WHERE name = $1`,
		name, d.Label, d.Public, d.Temporary)
	if err == nil && tag.RowsAffected() == 0 {
		return ErrNone
	}
	return err
}

// Gain is what a server's counters gained in a minute.
type Gain struct {
	Minute                  time.Time
	Ticks, Skipped, Refused int64
}

// SaveStatus keeps a server's last status together with what its counters gained up to it, so that a panel that starts again
// neither loses nor counts anything twice.
func (s *Store) SaveStatus(ctx context.Context, name string, st *wire.Status, at time.Time, accounts *int, gains []Gain) error {
	raw, err := json.Marshal(st)
	if err != nil {
		return err
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE servers SET status = $2, status_at = $3, accounts = $4 WHERE name = $1`, name, raw, at, accounts); err != nil {
			return err
		}
		for _, g := range gains {
			if _, err := tx.Exec(ctx, `INSERT INTO gains (server, minute, ticks, skipped, refused) VALUES ($1, $2, $3, $4, $5)
				ON CONFLICT (server, minute) DO UPDATE SET ticks = excluded.ticks, skipped = excluded.skipped, refused = excluded.refused`,
				name, g.Minute, g.Ticks, g.Skipped, g.Refused); err != nil {
				return err
			}
		}
		return nil
	})
}

// Gains gives a server's gains since a time, oldest first.
func (s *Store) Gains(ctx context.Context, name string, since time.Time) ([]Gain, error) {
	rows, err := s.pool.Query(ctx, `SELECT minute, ticks, skipped, refused FROM gains WHERE server = $1 AND minute >= $2 ORDER BY minute`, name, since)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[Gain])
}

// Tidy removes what nobody can see any more. Of each server stay the newest operations and backups, and its last good update, which
// the public page tells.
func (s *Store) Tidy(ctx context.Context) error {
	for _, q := range []string{
		`DELETE FROM gains WHERE minute < now() - interval '8 days'`,
		`DELETE FROM sessions WHERE expires < now()`,
		`DELETE FROM player_sessions WHERE seen < now() - interval '90 days'`, // the privacy page says so
		`DELETE FROM operations WHERE (server, id) NOT IN (SELECT server, id FROM (SELECT server, id, row_number() OVER (PARTITION BY server ORDER BY began DESC) AS n FROM operations) x WHERE n <= 20)
			AND (server, id) NOT IN (SELECT DISTINCT ON (server) server, id FROM operations WHERE over AND record->>'kind' = 'update' AND record->>'ok' = 'true' ORDER BY server, began DESC)`,
		`DELETE FROM backups WHERE (server, name) NOT IN (SELECT server, name FROM (SELECT server, name, row_number() OVER (PARTITION BY server ORDER BY created DESC) AS n FROM backups) x WHERE n <= 100)`,
	} {
		if _, err := s.pool.Exec(ctx, q); err != nil {
			return err
		}
	}
	return nil
}

// Step is when an operation reached a part of its work.
type Step struct {
	Key string    `json:"key"`
	At  time.Time `json:"at"`
}

// Operation is an agent's operation with what the panel saw of it.
type Operation struct {
	wire.Operation
	Steps   []Step `json:"steps"`
	Matches int    `json:"matches"` // the most matches it waited for
	Waiting int    `json:"waiting"` // the matches it waits for now

	// Bad are the digests of the versions whose update ended, here and last time, with a server that did not run.
	Bad []string `json:"bad,omitempty"`
}

// SaveOperation keeps an operation. It reports whether this is the first time that it was seen to be over.
func (s *Store) SaveOperation(ctx context.Context, server string, op *Operation) (ended bool, err error) {
	raw, err := json.Marshal(op)
	if err != nil {
		return false, err
	}
	over := op.Phase == wire.Finished
	tag, err := s.pool.Exec(ctx, `INSERT INTO operations (server, id, began, over, record) VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT (server, id) DO UPDATE SET over = excluded.over, record = excluded.record WHERE NOT operations.over`, server, op.ID, op.Began, over, raw)
	return over && err == nil && tag.RowsAffected() == 1, err
}

// LastOperation gives the newest operation of a server, or nil.
func (s *Store) LastOperation(ctx context.Context, server string) (*Operation, error) {
	return s.operation(ctx, `SELECT record FROM operations WHERE server = $1 ORDER BY began DESC LIMIT 1`, server)
}

// LastUpdate gives when the version that runs was put in, or the zero time.
func (s *Store) LastUpdate(ctx context.Context, server string) (time.Time, error) {
	op, err := s.operation(ctx, `SELECT record FROM operations WHERE server = $1 AND over AND record->>'kind' = 'update' AND record->>'ok' = 'true' ORDER BY began DESC LIMIT 1`, server)
	if op == nil || err != nil {
		return time.Time{}, err
	}
	return op.Ended, nil
}

func (s *Store) operation(ctx context.Context, query, server string) (*Operation, error) {
	var raw []byte
	err := s.pool.QueryRow(ctx, query, server).Scan(&raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	op := &Operation{}
	return op, json.Unmarshal(raw, op)
}

// SaveBackup notes a backup that an agent is about to upload.
func (s *Store) SaveBackup(ctx context.Context, server string, f wire.BackupFile) error {
	_, err := s.pool.Exec(ctx, `INSERT INTO backups (server, name, size, sha256, created) VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT (server, name) DO UPDATE SET size = excluded.size, sha256 = excluded.sha256`, server, f.Name, f.Size, f.SHA256, f.Created)
	return err
}

// HasBackup reports whether an agent got an address for a backup of that name before.
func (s *Store) HasBackup(ctx context.Context, server, name string) (is bool, err error) {
	err = s.pool.QueryRow(ctx, `SELECT EXISTS (SELECT FROM backups WHERE server = $1 AND name = $2)`, server, name).Scan(&is)
	return is, err
}

// BackupSize gives the size of the backup made at a time, or 0. An agent reads the time back from the file's name, in whole seconds.
func (s *Store) BackupSize(ctx context.Context, server string, created time.Time) (int64, error) {
	var size int64
	err := s.pool.QueryRow(ctx, `SELECT size FROM backups WHERE server = $1 AND date_trunc('second', created) = date_trunc('second', $2::timestamptz)`, server, created).Scan(&size)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, nil
	}
	return size, err
}

// Image gives what is kept of an image.
func (s *Store) Image(ctx context.Context, digest string) (size int64, label string, err error) {
	err = s.pool.QueryRow(ctx, `SELECT size, label FROM images WHERE digest = $1`, digest).Scan(&size, &label)
	if errors.Is(err, pgx.ErrNoRows) {
		err = ErrNone
	}
	return size, label, err
}

// SaveImage keeps an image's label.
func (s *Store) SaveImage(ctx context.Context, digest string, size int64, label string) error {
	_, err := s.pool.Exec(ctx, `INSERT INTO images (digest, size, label) VALUES ($1, $2, $3) ON CONFLICT DO NOTHING`, digest, size, label)
	return err
}

// Session is a signed-in staff member.
type Session struct {
	Name    string
	Role    wire.Role
	CSRF    string
	Expires time.Time
	Subject string        // who it is to the sign-in service
	SID     string        // its session there
	Token   []byte        // the access token, sealed
	Age     time.Duration // since the sign-in service last confirmed it; AddSession ignores it
}

// AddSession keeps a session under the hash of its cookie.
func (s *Store) AddSession(ctx context.Context, cookie string, v Session) error {
	_, err := s.pool.Exec(ctx, `INSERT INTO sessions (id_hash, name, role, csrf, expires, subject, sid, token) VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`,
		Hash(cookie), v.Name, v.Role, v.CSRF, v.Expires, v.Subject, v.SID, v.Token)
	return err
}

// Session finds a session that is still good: not over, and used within the idle time.
func (s *Store) Session(ctx context.Context, cookie string, idle time.Duration) (*Session, error) {
	v := &Session{}
	err := s.pool.QueryRow(ctx, `UPDATE sessions SET seen = now() WHERE id_hash = $1 AND expires > now() AND seen > now() - $2::interval
		RETURNING name, role, csrf, expires, subject, sid, token, now() - checked`, Hash(cookie), idle).
		Scan(&v.Name, &v.Role, &v.CSRF, &v.Expires, &v.Subject, &v.SID, &v.Token, &v.Age)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNone
	}
	return v, err
}

// ConfirmSession keeps what the sign-in service says now about a session's person.
func (s *Store) ConfirmSession(ctx context.Context, cookie, name string, role wire.Role) error {
	_, err := s.pool.Exec(ctx, `UPDATE sessions SET name = $2, role = $3, checked = now() WHERE id_hash = $1`, Hash(cookie), name, role)
	return err
}

// EndSessions removes the sessions that belong to one session of the sign-in service, or all of a person's when sid is empty.
func (s *Store) EndSessions(ctx context.Context, subject, sid string) (int64, error) {
	tag, err := s.pool.Exec(ctx, `DELETE FROM sessions WHERE ($2 <> '' AND sid = $2) OR ($2 = '' AND $1 <> '' AND subject = $1)`, subject, sid)
	return tag.RowsAffected(), err
}

// EndSession removes a session.
func (s *Store) EndSession(ctx context.Context, cookie string) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM sessions WHERE id_hash = $1`, Hash(cookie))
	return err
}

package store

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/aethyriion/aethyrwatch/panel/internal/wire"
)

// The roles of entries that no staff member asked for.
const (
	Agent   wire.Role = "agent"
	Visitor wire.Role = "visitor" // somebody who can sign in to Authentik, but not here
)

// The results of an entry.
const (
	Asked   = "asked"
	OK      = "ok"
	Failed  = "failed"
	Unknown = "unknown"
)

// Entry is one row of the audit log.
type Entry struct {
	Seq     int64     `json:"seq"`
	At      time.Time `json:"at"`
	Actor   string    `json:"actor"`
	Subject string    `json:"subject,omitempty"` // who it is to the sign-in service: a name can change or be given to another person
	Role    wire.Role `json:"role"`
	Server  string    `json:"server"`
	Action  string    `json:"action"`
	Text    string    `json:"text"`
	Detail  string    `json:"detail"`
	Result  string    `json:"result"`
	Request int64     `json:"-"`
}

// Audit is the log of who did what. Rows are only ever added, and each carries a keyed hash of itself and the row before it:
// who changes a row in the database without the key breaks the chain from there on. Rows cut off the end break no hash, so
// the panel also remembers the last one it wrote.
type Audit struct {
	pool *pgxpool.Pool
	key  []byte

	mu   sync.Mutex
	last int64
	mac  []byte
}

// ErrTampered means that the log is not what the panel wrote.
var ErrTampered = errors.New("the audit log was changed outside the panel")

func (a *Audit) open(ctx context.Context) error {
	err := a.pool.QueryRow(ctx, `SELECT seq, mac FROM audit ORDER BY seq DESC LIMIT 1`).Scan(&a.last, &a.mac)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	return err
}

// Head gives the last entry's number and the start of its hash. In the panel's own log it shows later whether the end of the
// audit log was cut off while the panel did not run.
func (a *Audit) Head() (int64, string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.last, fmt.Sprintf("%x", a.mac[:min(8, len(a.mac))])
}

func (a *Audit) sum(before []byte, e *Entry) []byte {
	// JSON keeps the fields apart, whatever is in them.
	fields := []any{e.Seq, e.At.UTC().Format(time.RFC3339Nano), e.Actor, e.Role, e.Server, e.Action, e.Text, e.Detail, e.Result, e.Request}
	if e.Subject != "" { // one field more, so that entries from before there were subjects still fit
		fields = append(fields, e.Subject)
	}
	raw, err := json.Marshal(fields)
	if err != nil {
		panic(err) // strings and numbers always marshal
	}
	h := hmac.New(sha256.New, a.key)
	h.Write(before)
	h.Write(raw)
	return h.Sum(nil)
}

// Add appends an entry and returns its number.
func (a *Audit) Add(ctx context.Context, e Entry) (int64, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	e.At = time.Now().UTC().Truncate(time.Microsecond) // as exact as Postgres is
	// Without what Postgres and JSON would change, so that the hash still fits when the row is read again.
	e.Actor, e.Subject, e.Text, e.Detail = wire.Clip(e.Actor, 100), wire.Clip(e.Subject, 255), wire.Clip(e.Text, 600), wire.Clip(e.Detail, 1200)
	var mac []byte
	err := pgx.BeginFunc(ctx, a.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, lockAudit); err != nil {
			return err
		}
		var before []byte
		err := tx.QueryRow(ctx, `SELECT seq, mac FROM audit ORDER BY seq DESC LIMIT 1`).Scan(&e.Seq, &before)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if e.Seq < a.last { // the end was cut off: go on from what was there, so that the check shows the hole
			e.Seq, before = a.last, a.mac
		}
		e.Seq++
		mac = a.sum(before, &e)
		_, err = tx.Exec(ctx, `INSERT INTO audit (seq, at, actor, subject, role, server, action, text, detail, result, request, mac)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)`,
			e.Seq, e.At, e.Actor, e.Subject, e.Role, e.Server, e.Action, e.Text, e.Detail, e.Result, e.Request, mac)
		return err
	})
	if err != nil {
		return 0, fmt.Errorf("the audit log cannot be written: %w", err)
	}
	a.last, a.mac = e.Seq, mac
	return e.Seq, nil
}

// Verify reads the whole log and checks its chain. It returns how many entries there are.
func (a *Audit) Verify(ctx context.Context) (int64, error) {
	a.mu.Lock()
	last, head := a.last, a.mac
	a.mu.Unlock()
	rows, err := a.pool.Query(ctx, `SELECT seq, at, actor, subject, role, server, action, text, detail, result, request, mac FROM audit ORDER BY seq`)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	var n int64
	var before []byte
	for rows.Next() {
		var e Entry
		var mac []byte
		if err := rows.Scan(&e.Seq, &e.At, &e.Actor, &e.Subject, &e.Role, &e.Server, &e.Action, &e.Text, &e.Detail, &e.Result, &e.Request, &mac); err != nil {
			return n, err
		}
		n++
		if e.Seq != n || !hmac.Equal(mac, a.sum(before, &e)) {
			return n, fmt.Errorf("%w: entry %d does not fit the one before it", ErrTampered, n)
		}
		if n == last && !hmac.Equal(mac, head) {
			return n, fmt.Errorf("%w: entry %d is not the one that the panel wrote", ErrTampered, n)
		}
		before = mac
	}
	if err := rows.Err(); err != nil {
		return n, err
	}
	if n < last { // there may be more: entries that were added since, and they fit too
		return n, fmt.Errorf("%w: entries are missing after number %d", ErrTampered, n)
	}
	return n, nil
}

// Filter chooses entries.
type Filter struct {
	Who    string // "staff", "agent" or empty
	Text   string // what the text, the name or the server must contain
	Before int64  // only entries with a lower number; 0: from the newest
	Limit  int
}

// List gives entries, newest first. A request and its result are one entry.
func (a *Audit) List(ctx context.Context, f Filter) ([]Entry, error) {
	rows, err := a.pool.Query(ctx, `SELECT q.seq, q.at, q.actor, q.subject, q.role, q.server, q.action,
			coalesce(nullif(r.text, ''), q.text), coalesce(nullif(r.detail, ''), q.detail), coalesce(r.result, q.result), 0::bigint
		FROM audit q LEFT JOIN audit r ON r.request = q.seq
		WHERE q.request = 0 AND ($1 = 0 OR q.seq < $1)
			AND ($2 = '' OR ($2 = 'agent') = (q.role = 'agent'))
			AND ($3 = '' OR strpos(lower(concat_ws(' ', q.actor, q.subject, q.server, q.text, r.text, q.detail, r.detail)), lower($3)) > 0)
		ORDER BY q.seq DESC LIMIT $4`, f.Before, f.Who, f.Text, f.Limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[Entry])
}

package hub

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/aethyriion/aethyrwatch/panel/internal/limit"
	"github.com/aethyriion/aethyrwatch/panel/internal/store"
	"github.com/aethyriion/aethyrwatch/panel/internal/wire"
)

// What one agent may use. Whoever takes over a game server has its token, and must neither fill the database, which the sign-in
// service shares, nor the memory, nor the backup store, whose files cannot be deleted for 30 days. An honest agent stays far below
// all of these, and what it says too often is not lost: each status has the operation again.
var (
	messageRate   = limit.Rate{Most: 200, Every: 50 * time.Millisecond}        // it sends one in 10 s, and answers, which do not count
	bytesRate     = limit.Rate{Most: 16 << 20, Every: time.Second >> 20}       // 1 MiB/s
	operationRate = limit.Rate{Most: 10, Every: 5 * time.Minute}               // new operations
	stepRate      = limit.Rate{Most: 60, Every: 10 * time.Second}              // changes of operations, each a write
	entryRate     = limit.Rate{Most: 50, Every: 30 * time.Minute}              // entries in the audit log, which stay for ever
	askRate       = limit.Rate{Most: 10, Every: 2 * time.Minute}               // requests for an upload; an agent tries again every 5 minutes
	uploadRate    = limit.Rate{Most: 4, Every: 6 * time.Hour}                  // new files; it makes one a day
	historyRate   = limit.Rate{Most: wire.MaxPlayers, Every: 10 * time.Second} // rows of the players' history: 8640 a day
	sessionRate   = limit.Rate{Most: 1000, Every: 20 * time.Second}            // times that somebody came to play: 4320 a day
	lineRate      = limit.Rate{Most: 30, Every: time.Minute}                   // lines in the panel's own log
)

// use is what an agent used, over all its connections.
type use struct {
	messages, bytes, operations, steps, entries, asks, uploads, lines, history, sessions limit.Budget

	mu    sync.Mutex
	owed  int  // files that staff asked for, with a backup or an update, and that came or did not come yet
	muted bool // entries are left out
}

// pace holds an agent's next message back until its rate allows it.
func pace(ctx context.Context, b *limit.Budget, n float64, r limit.Rate) error {
	for {
		wait := b.Take(n, r)
		if wait == 0 {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(wait):
		}
	}
}

// owe makes room for one more file, so that the backup before an update is never refused.
func (u *use) owe() {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.owed = min(u.owed+1, 3)
}

func (u *use) owes() bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.owed == 0 {
		return false
	}
	u.owed--
	return true
}

// upload decides whether an agent may ask for the address of a file now. back undoes it when it got none. A file that it got an
// address for before is no new one: the store takes each name once.
func (h *Hub) upload(ctx context.Context, c *conn, name string) (back func(), err error) {
	back = func() {}
	known, err := h.Store.HasBackup(ctx, c.server, wire.Clip(name, 100))
	if err != nil {
		return back, errors.New("the panel's database does not answer")
	}
	if c.use.asks.Take(1, askRate) == 0 {
		if known {
			return back, nil
		}
		if c.use.uploads.Take(1, uploadRate) == 0 {
			return func() { c.use.uploads.Give(1) }, nil
		}
	}
	if c.use.owes() {
		return c.use.owe, nil
	}
	return back, errors.New("this server asked for too many uploads; the next try is possible later")
}

// warn writes a line that an agent caused to the panel's own log.
func (h *Hub) warn(u *use, text string, args ...any) {
	if u.lines.Take(1, lineRate) == 0 {
		h.Log.Warn(text, args...)
	}
}

// entry reports whether an agent may cause one more entry in the audit log. When it may not, the log says once that some are missing.
func (h *Hub) entry(ctx context.Context, server string, u *use) bool {
	ok := u.entries.Take(1, entryRate) == 0
	u.mu.Lock()
	tell := !ok && !u.muted
	u.muted = !ok
	u.mu.Unlock()
	if tell {
		h.log(ctx, store.Entry{Server: server, Action: "limit", Text: "Left out entries: this agent reports far more than a server does", Result: store.Failed})
	}
	return ok
}

// longest is how long the answer to a request may be.
func longest(action string, args any) int {
	if action == "players.stats" {
		return wire.MaxFromAgent
	}
	act, _ := args.(wire.Act)
	switch act.Act {
	case "accounts":
		return wire.MaxFromAgent
	case "players", "matches", "suspects": // the panel keeps these, and sends them to every open page
		return 512 << 10
	}
	return 2 << 20
}

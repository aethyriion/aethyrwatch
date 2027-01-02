package hub

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/aethyriion/aethyrwatch/panel/internal/limit"
	"github.com/aethyriion/aethyrwatch/panel/internal/store"
	"github.com/aethyriion/aethyrwatch/panel/internal/wire"
)

const (
	progressEvery = 5 * time.Minute
	progressSoon  = 30 * time.Second // after a failure, or when somebody new plays
	onlineEvery   = time.Minute
	listsEvery    = 30 * time.Second // while nobody looks
)

// keep has the players' history written for the servers that it is time for.
func (h *Hub) keep(now time.Time) {
	for _, s := range h.List() {
		if !s.answers(now) || !s.Status.Server.Up || !s.agent.Tells() || s.Temporary {
			continue
		}
		if now.Sub(s.listsAt) >= listsEvery {
			h.Refresh(s.Name)
		}
		if !now.Before(s.progressAt) && s.conn.progress.CompareAndSwap(false, true) {
			go func() {
				defer s.conn.progress.Store(false)
				err := h.progress(s.conn, s.Name)
				if err != nil && !errors.Is(err, ErrOffline) && !errors.Is(err, ErrUnknown) {
					h.warn(s.use, "the players' progress is not kept", "server", s.Name, "error", err)
				}
			}()
		}
	}
}

// progress reads how far everybody got, and keeps it.
func (h *Hub) progress(c *conn, name string) error {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	h.mu.Lock()
	s := h.servers[name]
	// Who was deleted before the question is surely not in the answer. Who is deleted from now on has to wait for the next one.
	gone := slices.Clone(s.gone)
	s.progressAt = time.Now().Add(progressSoon)
	asked := s.progressAt
	h.mu.Unlock()

	res, err := c.do(ctx, "players.stats", wire.Actor{Name: "panel", Role: wire.Admin}, nil, 30*time.Second)
	if err != nil {
		return err
	}
	var all wire.Players
	if err := json.Unmarshal(res.Result, &all); err != nil {
		return errors.New("the players' figures cannot be read")
	}
	complete := all.Trim()
	most := most(&c.use.history, historyRate)
	rows, err := h.Store.SaveProgress(ctx, name, all.Players, complete, gone, most)
	c.use.history.Give(float64(most) - float64(rows))
	if err != nil {
		return err
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if complete {
		s.gone = s.gone[min(len(gone), len(s.gone)):]
	}
	if s.progressAt.Equal(asked) { // else somebody asked for the next one meanwhile
		s.progressAt = time.Now().Add(progressEvery)
	}
	return nil
}

// online keeps who plays now.
func (h *Hub) online(ctx context.Context, c *conn, name string, players []Player) error {
	h.mu.Lock()
	s := h.servers[name]
	if !s.agent.Tells() || s.Temporary || time.Since(s.onlineAt) < onlineEvery-time.Second {
		h.mu.Unlock()
		return nil
	}
	s.onlineAt = time.Now()
	h.mu.Unlock()
	list := make([]store.Online, 0, len(players))
	for _, p := range players[:min(len(players), wire.MaxPlayers)] {
		list = append(list, store.Online{Account: wire.Clip(p.Account, 64), State: wire.Clip(p.State, 20), Hero: wire.Clip(p.Hero, 64)})
	}
	most := most(&c.use.sessions, sessionRate)
	rows, unknown, err := h.Store.SaveOnline(ctx, name, list, most)
	c.use.sessions.Give(float64(most) - float64(rows))
	if soon := time.Now().Add(progressSoon); unknown {
		h.mu.Lock()
		defer h.mu.Unlock()
		if s.progressAt.After(soon) {
			s.progressAt = soon
		}
	}
	return err
}

// Changed notes that staff changed a player's progress, or deleted the account, and has the figures read again.
func (h *Hub) Changed(ctx context.Context, name, account, text string, deleted bool) {
	h.mu.Lock()
	s := h.servers[name]
	if s == nil || s.Temporary {
		h.mu.Unlock()
		return
	}
	s.progressAt = time.Time{}
	if deleted {
		s.gone = append(s.gone, account)
	}
	h.mu.Unlock()
	if deleted {
		return
	}
	if err := h.Store.SaveEdit(ctx, name, account, text); err != nil {
		h.Log.Warn("a change is not marked in a player's history", "server", name, "error", err)
	}
}

// most takes as much of a rate as there is, roughly. What is not used has to be given back.
func most(b *limit.Budget, r limit.Rate) int {
	for n := int(r.Most); n > 0; n /= 2 {
		if b.Take(float64(n), r) == 0 {
			return n
		}
	}
	return 0
}

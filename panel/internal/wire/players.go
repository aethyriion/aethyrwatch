package wire

import (
	"bytes"
	"encoding/json"
	"errors"
	"slices"
)

// MaxPlayers is how many players of one server are kept.
const MaxPlayers = 5000

// Players is the answer to players.stats.
type Players struct {
	Players Everybody `json:"players"`
	Unread  *int      `json:"unread"` // profiles that could not be read. Only 0 makes the list complete.
}

// Everybody is a list of at most MaxPlayers. An agent sends no more: it says that there are too many.
type Everybody []PlayerStats

func (e *Everybody) UnmarshalJSON(raw []byte) (err error) {
	*e, err = list[PlayerStats](raw, MaxPlayers)
	return err
}

// Queues is a figure by queue: "tank", "open", "ctf", "qp:damage" and the like. What no game server writes is left out while it is
// read: a map takes far more memory than its text, and the history keeps all of it.
type Queues[V int64 | float64] map[string]V

const (
	maxQueues    = 20
	maxQueueName = 24
)

func (q *Queues[V]) UnmarshalJSON(raw []byte) error {
	out := Queues[V]{}
	*q = out
	if string(raw) == "null" {
		return nil
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	if t, err := d.Token(); err != nil || t != json.Delim('{') {
		return errors.New("these are no figures by queue")
	}
	for d.More() && len(out) < maxQueues {
		t, err := d.Token()
		if err != nil {
			return err
		}
		var v V
		if err := d.Decode(&v); err != nil {
			return err
		}
		if name, _ := t.(string); name == Clip(name, maxQueueName) {
			out[name] = v
		}
	}
	return nil
}

// PlayerStats is how far one player got.
type PlayerStats struct {
	Account    string `json:"account"`
	Shown      string `json:"shown"`
	LastOnline int64  `json:"last_online"` // Unix time, or 0
	Stats
}

// Stats is the part that the history keeps.
type Stats struct {
	Level            int64           `json:"level"`
	Experience       int64           `json:"experience"`
	Credits          int64           `json:"credits"`
	CompPoints       int64           `json:"comp_points"`
	LeagueTokens     int64           `json:"league_tokens"`
	Season           int64           `json:"season"`
	Ratings          Queues[int64]   `json:"ratings"`
	SeasonHigh       Queues[int64]   `json:"season_high"`
	Matches          Queues[int64]   `json:"matches"`
	Wins             Queues[int64]   `json:"wins"`
	Skill            Queues[float64] `json:"skill"`
	EndorsementScore float64         `json:"endorsement_score"`
	Achievements     int64           `json:"achievements"`
}

// Trim takes out what no agent sends, and reports whether the list is complete: then who is not in it has no account any more.
func (p *Players) Trim() (complete bool) {
	complete = p.Unread != nil && *p.Unread == 0 && len(p.Players) > 0 // an empty disk is no reason to forget everybody
	seen := map[string]bool{}
	n := len(p.Players)
	p.Players = slices.DeleteFunc(p.Players, func(v PlayerStats) bool {
		again := v.Account == "" || v.Account != Clip(v.Account, 64) || seen[v.Account]
		seen[v.Account] = true
		return again
	})
	for i := range p.Players {
		v := &p.Players[i]
		v.Shown = Clip(v.Shown, 64)
		if v.LastOnline < 0 || v.LastOnline > 1<<33 {
			v.LastOnline = 0
		}
		for _, q := range []*Queues[int64]{&v.Ratings, &v.SeasonHigh, &v.Matches, &v.Wins} {
			if *q == nil {
				*q = Queues[int64]{}
			}
		}
		if v.Skill == nil {
			v.Skill = Queues[float64]{}
		}
	}
	return complete && len(p.Players) == n
}

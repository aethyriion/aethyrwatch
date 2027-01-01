package wire

import "slices"

// MaxPlayers is how many players of one server are kept.
const MaxPlayers = 5000

// Players is the answer to players.stats.
type Players struct {
	Players Few[PlayerStats] `json:"players"`
	Unread  *int             `json:"unread"` // profiles that could not be read. Only 0 makes the list complete.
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
	Level            int64              `json:"level"`
	Experience       int64              `json:"experience"`
	Credits          int64              `json:"credits"`
	CompPoints       int64              `json:"comp_points"`
	LeagueTokens     int64              `json:"league_tokens"`
	Season           int64              `json:"season"`
	Ratings          map[string]int64   `json:"ratings"`
	SeasonHigh       map[string]int64   `json:"season_high"`
	Matches          map[string]int64   `json:"matches"`
	Wins             map[string]int64   `json:"wins"`
	Skill            map[string]float64 `json:"skill"`
	EndorsementScore float64            `json:"endorsement_score"`
	Achievements     int64              `json:"achievements"`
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
	if len(p.Players) > MaxPlayers {
		p.Players = p.Players[:MaxPlayers]
	}
	for i := range p.Players {
		v := &p.Players[i]
		v.Shown = Clip(v.Shown, 64)
		if v.LastOnline < 0 || v.LastOnline > 1<<33 {
			v.LastOnline = 0
		}
		v.Ratings, v.SeasonHigh, v.Matches, v.Wins, v.Skill = few(v.Ratings), few(v.SeasonHigh), few(v.Matches), few(v.Wins), few(v.Skill)
	}
	return complete && len(p.Players) == n
}

func few[V any](m map[string]V) map[string]V {
	out := map[string]V{}
	for k, v := range m {
		if len(out) < 20 && k == Clip(k, 64) {
			out[k] = v
		}
	}
	return out
}

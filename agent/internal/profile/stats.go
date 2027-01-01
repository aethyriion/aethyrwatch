package profile

import (
	"errors"
	"io/fs"
	"maps"
	"os"
	"slices"
	"strings"
	"sync"
	"time"
)

// Player is how far one player got. It has nothing about friends, settings, sanctions or addresses.
type Player struct {
	Account          string             `json:"account"`
	Shown            string             `json:"shown"` // the name other players see
	Level            int                `json:"level"`
	Experience       int                `json:"experience"` // within the level
	Credits          int                `json:"credits"`
	CompPoints       int                `json:"comp_points"`
	LeagueTokens     int                `json:"league_tokens"`
	Season           int                `json:"season"`
	Ratings          map[string]int     `json:"ratings"` // and the next three: by queue, this season
	SeasonHigh       map[string]int     `json:"season_high"`
	Matches          map[string]int     `json:"matches"`
	Wins             map[string]int     `json:"wins"`
	Skill            map[string]float64 `json:"skill"` // the hidden rating
	EndorsementScore float64            `json:"endorsement_score"`
	Achievements     int                `json:"achievements"`
	LastOnline       int64              `json:"last_online"` // Unix time
}

// Players is everybody with a saved profile. Unread is how many could not be read: then nobody may be taken for deleted.
type Players struct {
	Players []Player `json:"players"`
	Unread  int      `json:"unread"`
}

// MaxPlayers bounds the answer, which has to fit into one message.
const MaxPlayers = 5000

// Reader reads all profiles. It reads a file again only when it changed.
type Reader struct {
	Config string

	mu   sync.Mutex
	seen map[string]seen
}

type seen struct {
	at     time.Time
	size   int64
	player Player
}

// Stats reads how far everybody got, by account name.
func (r *Reader) Stats() (Players, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	all := Players{Players: []Player{}}
	root, err := os.OpenRoot(r.Config)
	if err != nil {
		return all, errRead
	}
	defer root.Close()
	entries, err := fs.ReadDir(root.FS(), folder)
	if err != nil { // also when there is no folder: that is no list of nobody
		return all, errRead
	}
	now := map[string]seen{}
	for _, e := range entries {
		name, ok := strings.CutSuffix(e.Name(), ".json")
		if !ok || !valid(name) {
			continue
		}
		if len(now) == MaxPlayers {
			return all, errors.New("too many players for one answer")
		}
		info, err := e.Info()
		if errors.Is(err, fs.ErrNotExist) {
			all.Unread++ // deleted or renamed just now; the next answer tells
			continue
		}
		old, known := r.seen[name]
		if err == nil && known && info.Mode().IsRegular() && info.ModTime().Equal(old.at) && info.Size() == old.size {
			now[name] = old
			continue
		}
		var p struct {
			Player
			Shown        string           `json:"player_name"`
			Season       int              `json:"rated_season"`
			Achievements map[string]int64 `json:"achievements"`
			Skill        map[string]struct {
				Mu    float64 `json:"mu"`
				Games int     `json:"games"`
			} `json:"skill"`
		}
		if info, err = read(root, e.Name(), &p); err != nil || max(len(p.Ratings), len(p.SeasonHigh), len(p.Matches), len(p.Wins), len(p.Skill)) > maxQueue {
			all.Unread++
			continue
		}
		v := p.Player
		v.Account, v.Shown, v.Season, v.Achievements, v.Skill = name, short(p.Shown), p.Season, len(p.Achievements), map[string]float64{}
		for key, s := range p.Skill {
			if s.Games > 0 {
				v.Skill[short(key)] = s.Mu
			}
		}
		for _, m := range []*map[string]int{&v.Ratings, &v.SeasonHigh, &v.Matches, &v.Wins} {
			*m = tidy(*m)
		}
		now[name] = seen{info.ModTime(), info.Size(), v}
	}
	r.seen = now
	for _, name := range slices.Sorted(maps.Keys(now)) {
		all.Players = append(all.Players, now[name].player)
	}
	return all, nil
}

// tidy drops the zeros, which mean "none", and bounds the keys: the file is the game server's.
func tidy(m map[string]int) map[string]int {
	out := map[string]int{}
	for k, v := range m {
		if v != 0 {
			out[short(k)] = v
		}
	}
	return out
}

func short(s string) string {
	if r := []rune(strings.ToValidUTF8(s, "?")); len(r) > maxName {
		return string(r[:maxName])
	}
	return strings.ToValidUTF8(s, "?")
}

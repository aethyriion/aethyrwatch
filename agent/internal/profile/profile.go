// Package profile reads what no act of the game server tells about players: the competitive ratings, and how far everybody got.
package profile

import (
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"strings"
	"syscall"
	"unicode"
	"unicode/utf8"
)

const (
	folder   = "profiles"
	maxFile  = 16 << 20
	maxName  = 64
	maxQueue = 20
)

// Rank is a player's skill rating (SR) in each queue where they have one, and the season these belong to.
type Rank struct {
	Season  int            `json:"season"`
	Ratings map[string]int `json:"ratings"`
}

var errRead = errors.New("the player's rank cannot be read") // no cause: it would have the path, and so the name

// ReadRank reads the saved profile of an account. Somebody who never played has no ratings.
func ReadRank(config, name string) (Rank, error) {
	none := Rank{Ratings: map[string]int{}}
	name = strings.TrimSpace(name)
	if !valid(name) {
		return none, errors.New("that is not an account name")
	}
	// The folder is the game server's: os.Root never follows a link out of it.
	root, err := os.OpenRoot(config)
	if err != nil {
		return none, errRead
	}
	defer root.Close()
	entries, err := fs.ReadDir(root.FS(), folder)
	if errors.Is(err, fs.ErrNotExist) {
		return none, nil
	} else if err != nil {
		return none, errRead
	}
	// Names that differ only in capitals are one player with one file (server/internal/accounts/registry.go, key).
	file := ""
	for _, e := range entries {
		saved, ok := strings.CutSuffix(e.Name(), ".json")
		if ok && strings.ToLower(saved) == strings.ToLower(name) && (file == "" || saved == name) {
			file = e.Name()
		}
	}
	if file == "" {
		return none, nil
	}
	var p struct {
		Ratings map[string]int `json:"ratings"`
		Season  int            `json:"rated_season"`
	}
	if _, err := read(root, file, &p); err != nil || len(p.Ratings) > maxQueue {
		return none, errRead
	}
	if p.Ratings == nil {
		p.Ratings = none.Ratings
	}
	return Rank{Season: p.Season, Ratings: p.Ratings}, nil
}

// read decodes one profile, and only a regular file.
func read(root *os.Root, file string, into any) (fs.FileInfo, error) {
	f, err := root.OpenFile(folder+"/"+file, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, errRead
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxFile {
		return nil, errRead
	}
	if json.NewDecoder(io.LimitReader(f, maxFile)).Decode(into) != nil {
		return nil, errRead
	}
	return info, nil
}

// valid is the server's rule for the characters of a name (ValidName there).
func valid(name string) bool {
	return name != "" && utf8.ValidString(name) && utf8.RuneCountInString(name) <= maxName && !strings.ContainsFunc(name, func(c rune) bool {
		return !unicode.IsLetter(c) && !unicode.IsNumber(c) && c != '-' && c != '_' && c != ' '
	})
}

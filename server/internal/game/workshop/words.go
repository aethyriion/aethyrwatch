// SPDX-FileCopyrightText: Copyright (C) 2026 OpenWatch Team
// SPDX-License-Identifier: LicenseRef-OpenWatch-Snapshot-1.0

package workshop

import (
	"compress/gzip"
	"encoding/gob"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"

	"openwatch/internal/game/script/graph"
	"openwatch/internal/game/stu/graphmap"
)

// WordsFile is the name of a Words file in the server's data folder.
const WordsFile = "workshop-words.gob.gz"

// maxWords bounds what ReadWords unpacks.
const maxWords = 256 << 20

// Words are the install's assets the Workshop reads (the display names, the built-in strings and their other languages),
// for a server without an install. RecordWords makes them and ReadWords reads them; they are an Opener.
type Words struct {
	Assets map[uint64][]byte
	Local  map[string]map[uint64][]byte // by locale
}

func (w *Words) Open(guid uint64) ([]byte, error) {
	if raw, ok := w.Assets[guid]; ok {
		return raw, nil
	}
	return nil, fmt.Errorf("the Workshop's words have no %016X", guid)
}

func (w *Words) OpenLocalized(guid uint64, locale string) ([]byte, error) {
	if raw, ok := w.Local[locale][guid]; ok {
		return raw, nil
	}
	return nil, fmt.Errorf("the Workshop's words have no %s %016X", locale, guid)
}

// wordsSource is what RecordWords reads the words from (gamedata.Source).
type wordsSource interface {
	Opener
	localizedOpener
	OfType(typ uint64) []uint64
}

type recorder struct {
	from wordsSource
	mu   sync.Mutex
	out  *Words
}

func (r *recorder) Open(guid uint64) ([]byte, error) {
	raw, err := r.from.Open(guid)
	if err == nil {
		r.mu.Lock()
		r.out.Assets[guid] = raw
		r.mu.Unlock()
	}
	return raw, err
}

func (r *recorder) OpenLocalized(guid uint64, locale string) ([]byte, error) {
	raw, err := r.from.OpenLocalized(guid, locale)
	if err == nil {
		r.mu.Lock()
		if r.out.Local[locale] == nil {
			r.out.Local[locale] = map[uint64][]byte{}
		}
		r.out.Local[locale][guid] = raw
		r.mu.Unlock()
	}
	return raw, err
}

// RecordWords reads from the install all that Names can ask of it.
func RecordWords(from wordsSource, store *graph.Store) (*Words, error) {
	cat, err := LoadCatalogue(store)
	if err != nil {
		return nil, err
	}
	r := &recorder{from: from, out: &Words{Assets: map[uint64][]byte{}, Local: map[string]map[uint64][]byte{}}}
	names, err := cat.LoadNames(r)
	if err != nil {
		return nil, err
	}
	names.WarmTextGrammar()
	for _, locale := range textLocales[1:] {
		if _, err := names.aliases(cat, store, locale); err != nil {
			return nil, err
		}
	}
	for _, guid := range cat.Canned {
		if _, err := names.String(guid); err != nil {
			return nil, err
		}
	}
	for _, loadout := range from.OfType(graphmap.TypeLoadout) {
		if store.LoadoutButton(loadout) < 0 { // the match asks the graph data first
			names.LoadoutButton(loadout)
		}
	}
	return r.out, nil
}

// Write writes the words to the file at path, whole or not at all.
func (w *Words) Write(path string) (err error) {
	f, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".")
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = f.Close()
			_ = os.Remove(f.Name())
		}
	}()
	z := gzip.NewWriter(f)
	if err = gob.NewEncoder(z).Encode(w); err != nil {
		return err
	}
	if err = z.Close(); err != nil {
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

// ReadWords reads a file Write wrote.
func ReadWords(path string) (*Words, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	z, err := gzip.NewReader(f)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	w := &Words{}
	if err := gob.NewDecoder(io.LimitReader(z, maxWords)).Decode(w); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return w, nil
}

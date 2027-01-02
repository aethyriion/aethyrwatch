// SPDX-FileCopyrightText: Copyright (C) 2026 OpenWatch Team
// SPDX-License-Identifier: LicenseRef-OpenWatch-Snapshot-1.0

package workshop

import (
	"path/filepath"
	"reflect"
	"testing"

	"openwatch/internal/game/gamedata/gamedatatest"
	"openwatch/internal/game/stu/graphmap"
)

// The words file answers all that the install answers: every name, built-in string, loadout's button and language.
func TestWordsAnswerAsTheInstall(t *testing.T) {
	store, src := gamedatatest.Graphs(t), gamedatatest.Source(t)
	words, err := RecordWords(src, store)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), WordsFile)
	if err := words.Write(path); err != nil {
		t.Fatal(err)
	}
	read, err := ReadWords(path)
	if err != nil {
		t.Fatal(err)
	}
	cat, err := LoadCatalogue(store)
	if err != nil {
		t.Fatal(err)
	}
	want, err := cat.LoadNames(src)
	if err != nil {
		t.Fatal(err)
	}
	got, err := cat.LoadNames(read)
	if err != nil {
		t.Fatal(err)
	}
	for name, pair := range map[string][2]any{
		"actions": {want.Actions, got.Actions}, "events": {want.Events, got.Events}, "values": {want.Values, got.Values},
		"members": {want.Members, got.Members}, "extensions": {want.Extensions, got.Extensions}, "text": {want.Text, got.Text},
	} {
		if !reflect.DeepEqual(pair[0], pair[1]) {
			t.Errorf("the %s differ", name)
		}
	}
	strings := 0
	for _, guid := range cat.Canned {
		a, errA := want.String(guid)
		b, errB := got.String(guid)
		if a != b || errA != nil || errB != nil {
			t.Fatalf("string %016X: %q %v, %q %v", guid, a, errA, b, errB)
		}
		strings++
	}
	loadouts := 0
	for _, id := range src.OfType(graphmap.TypeLoadout) {
		if store.LoadoutButton(id) >= 0 {
			continue
		}
		if a, b := want.LoadoutButton(id), got.LoadoutButton(id); a != b {
			t.Fatalf("loadout %016X: %d, want %d", id, b, a)
		}
		loadouts++
	}
	if !reflect.DeepEqual(want.textGrammar(), got.textGrammar()) {
		t.Error("the languages' headings differ")
	}
	for _, locale := range textLocales[1:] {
		a, errA := want.aliases(cat, store, locale)
		b, errB := got.aliases(cat, store, locale)
		if errA != nil || errB != nil || !reflect.DeepEqual(a, b) {
			t.Errorf("%s differs: %v %v", locale, errA, errB)
		}
	}
	t.Logf("%d built-in strings, %d loadouts, %d languages", strings, loadouts, len(textLocales))
}

func TestReadWordsRefusesADamagedFile(t *testing.T) {
	if _, err := ReadWords(filepath.Join(t.TempDir(), "none")); err == nil {
		t.Fatal("a missing file was read")
	}
}

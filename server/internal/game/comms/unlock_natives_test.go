// SPDX-FileCopyrightText: Copyright (C) 2026 OpenWatch Team
// SPDX-License-Identifier: LicenseRef-OpenWatch-Snapshot-1.0

package comms_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"slices"
	"testing"

	"openwatch/internal/game/comms"
	"openwatch/internal/game/guidname"
	"openwatch/internal/game/script/data"
	"openwatch/internal/game/script/expr"
	"openwatch/internal/game/script/scripttest"
	"openwatch/internal/game/stu/stuname"
)

// loadoutWorld is one player entity (1) with a body (2) and a loadout.
type loadoutWorld struct{ l comms.Loadout }

func (w loadoutWorld) PlayerOf(entity uint32) (uint32, bool) { return 1, entity == 1 || entity == 2 }
func (w loadoutWorld) Loadout(player uint32) (comms.Loadout, bool) {
	return w.l, player == 1
}

// Mei's Blizzard switch 0x064A n19 reads STUConfigVarDoesUnlockHaveTag of STUConfigVarGetEquippedUnlock (m_unlockType 2, no m_slot, the body itself): the emote
// in slot 0 of her player's component 65 and whether its m_targetTags list 0x0D6..348
// . Her worn emote 0x250..8FC lists no tag, so the default loadout answers false; 0x250..626 lists 0x348.
// Catches: the switch answered null for every loadout, or from a list other than the emotes.
func TestBlizzardsUnlockSwitchIsTheEmoteInSlotZerosTag(t *testing.T) {
	t.Parallel()
	tables, err := comms.Parse(scripttest.Graphs(t).Comms())
	if err != nil {
		t.Fatal(err)
	}
	for _, emote := range []uint64{guidname.UnlockEmoteMeiCompanion, guidname.UnlockEmoteMeiSpray, guidname.UnlockEmoteMeiGiggle} {
		if !slices.Contains(tables.UnlockTags[emote], guidname.TagUnlock348) {
			t.Errorf("emote %#x carries the unlock tags %x, not 0x348", emote, tables.UnlockTags[emote])
		}
	}
	unlock := data.Object{"$": comms.EquippedUnlockClass, stuname.M_unlockType: 2, "m_entity": data.Object{"$": stuname.STUConfigVarGetOwner}}
	cond := data.Object{"$": comms.UnlockTagClass, stuname.M_tagToMatch: "0x0D60000000000348", "m_unlock": unlock}
	ask := func(w comms.World, cfg data.Object) expr.Value {
		var eval func(any) expr.Value
		eval = func(v any) expr.Value {
			o := data.Obj(v)
			switch o["$"] {
			case stuname.STUConfigVarGetOwner:
				return expr.Entity{ID: 2}
			case nil:
				return v
			}
			got, _ := tables.Native(w, o, eval, 2)
			return got
		}
		got, ok := tables.Native(w, cfg, eval, 2)
		if !ok {
			t.Fatalf("%v is not answered", cfg["$"])
		}
		return got
	}
	worn := loadoutWorld{comms.Loadout{Emotes: [4]uint64{guidname.UnlockEmoteMeiHeroic}, Sprays: [4]uint64{guidname.UnlockEmoteMeiCompanion}}}
	if got := ask(worn, unlock); got != (expr.Asset{GUID: guidname.UnlockEmoteMeiHeroic}) {
		t.Errorf("the unlock of the worn loadout is %v, want the emote 0x8FC", got)
	}
	if got := ask(worn, cond); got != false {
		t.Errorf("the worn loadout answers %v, want false", got)
	}
	tagged := loadoutWorld{comms.Loadout{Emotes: [4]uint64{guidname.UnlockEmoteMeiCompanion}}}
	if got := ask(tagged, cond); got != true {
		t.Errorf("emote 0x626 in slot 0 answers %v, want true", got)
	}
	if got := ask(loadoutWorld{}, cond); got != false {
		t.Errorf("an empty loadout answers %v, want false", got)
	}
}

// TestIsNativeClassMatchesTablesNative verifies IsNativeClass agrees with Tables.Native for every handled class
// and that IsNativeClass stays in sync with Tables.Native's switch cases in natives.go.
func TestIsNativeClassMatchesTablesNative(t *testing.T) {
	t.Parallel()
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "natives.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	var nativeCases, helperCases int
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Body == nil {
			continue
		}
		countCases := func(body *ast.BlockStmt) int {
			n := 0
			for _, st := range body.List {
				if sw, ok := st.(*ast.SwitchStmt); ok {
					for _, c := range sw.Body.List {
						if cc, ok := c.(*ast.CaseClause); ok {
							n += len(cc.List)
						}
					}
				}
			}
			return n
		}
		switch fn.Name.Name {
		case "Native":
			if fn.Recv != nil {
				nativeCases = countCases(fn.Body)
			}
		case "IsNativeClass":
			if fn.Recv == nil {
				helperCases = countCases(fn.Body)
			}
		}
	}
	if nativeCases == 0 || nativeCases != helperCases {
		t.Fatalf("Tables.Native has %d switch cases, IsNativeClass has %d", nativeCases, helperCases)
	}

	tables := &comms.Tables{}
	evalNil := func(any) expr.Value { return nil }
	handled := []string{
		stuname.STUConfigVarIsLogicalButtonInCategory,
		stuname.STUConfigVarGetEmoteSlotfromLogicalButton,
		stuname.STUConfigVarGetVoiceLinesSlotfromLogicalButton,
		stuname.STUConfigVarGetSpraySlotfromLogicalButton,
		stuname.STUConfigVarGetPlayerResponsible,
		stuname.STUConfigVarGetSelectedSpray,
		stuname.STUConfigVarGetEquippedEmoteAnimBlendTreeSet,
		stuname.STUConfigVarEquippedEmote,
		comms.EquippedUnlockClass,
		comms.UnlockTagClass,
	}
	if len(handled) != nativeCases {
		t.Fatalf("test list has %d classes, Tables.Native has %d", len(handled), nativeCases)
	}
	for _, class := range handled {
		_, ok := tables.Native(loadoutWorld{}, data.Object{"$": class}, evalNil, 2)
		if !ok {
			t.Errorf("Tables.Native(%q) returned handled=false, want true", class)
		}
		if !comms.IsNativeClass(class) {
			t.Errorf("IsNativeClass(%q) = false, want true", class)
		}
	}
	for _, other := range []string{"", "STUConfigVarGetEntityHealth", "STUConfigVarGetOwner"} {
		if _, ok := tables.Native(loadoutWorld{}, data.Object{"$": other}, evalNil, 2); ok {
			t.Errorf("Tables.Native(%q) returned handled=true, want false", other)
		}
		if comms.IsNativeClass(other) {
			t.Errorf("IsNativeClass(%q) = true, want false", other)
		}
	}
}

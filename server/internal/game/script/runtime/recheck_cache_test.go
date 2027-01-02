// SPDX-FileCopyrightText: Copyright (C) 2026 OpenWatch Team
// SPDX-License-Identifier: LicenseRef-OpenWatch-Snapshot-1.0

package runtime

import (
	"testing"

	"openwatch/internal/game/script/expr"
	"openwatch/internal/game/script/graph"
	"openwatch/internal/game/script/rulesets"
)

// TestBaseWorldRulesetCacheInvalidates verifies BaseWorld.Ruleset caches hits and nil misses
// and invalidates cleanly whenever Hero, Mode, or Rules changes.
func TestBaseWorldRulesetCacheInvalidates(t *testing.T) {
	t.Parallel()
	raw := []byte(`{
		"schemas": {
			"1": {"0x10": 100, "0x20": 200},
			"2": {"0x10": 111, "0x30": 300},
			"3": {"0x20": 222}
		},
		"heroes": {
			"0x1": [1],
			"0x2": [2]
		},
		"modes": {
			"0xA": [3]
		}
	}`)
	tbl, err := rulesets.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	w := &BaseWorld{Hero: 0x1, Mode: 0xA, Rules: tbl}
	if got := w.Ruleset(0x10); got != 100 {
		t.Fatalf("hero 1 key 0x10 = %v, want 100", got)
	}
	if got := w.Ruleset(0x20); got != 222 { // mode schema wins over hero schema
		t.Fatalf("mode A key 0x20 = %v, want 222", got)
	}
	if got := w.Ruleset(0x99); got != nil { // nil miss cached
		t.Fatalf("missing key 0x99 = %v, want nil", got)
	}
	// Cached hit
	if got := w.Ruleset(0x10); got != 100 {
		t.Fatalf("cached key 0x10 = %v, want 100", got)
	}
	// Hero change invalidates cache
	w.Hero = 0x2
	if got := w.Ruleset(0x10); got != 111 {
		t.Fatalf("after hero swap key 0x10 = %v, want 111", got)
	}
	if got := w.Ruleset(0x30); got != 300 {
		t.Fatalf("after hero swap key 0x30 = %v, want 300", got)
	}
	// Mode change invalidates cache
	w.Mode = 0xB
	if got := w.Ruleset(0x20); got != nil {
		t.Fatalf("after mode swap key 0x20 = %v, want nil", got)
	}
	// Table override via With invalidates cache
	w.Rules = tbl.With(0xB, map[int]expr.Value{0x10: 777, 0x99: 999})
	if got := w.Ruleset(0x10); got != 777 {
		t.Fatalf("after With override key 0x10 = %v, want 777", got)
	}
	if got := w.Ruleset(0x99); got != 999 {
		t.Fatalf("previously nil key 0x99 after With = %v, want 999", got)
	}
}

// TestRecheckRulesetAndSettingDetectEntityVarChanges verifies Recheck.Same detects
// entity-scope variable overrides created after recording as well as mutations to existing ones.
func TestRecheckRulesetAndSettingDetectEntityVarChanges(t *testing.T) {
	t.Parallel()
	tbl, err := rulesets.Parse([]byte(`{"schemas":{"1":{"0x10":50}},"heroes":{"0x1":[1]},"modes":{}}`))
	if err != nil {
		t.Fatal(err)
	}
	w := &BaseWorld{Hero: 0x1, Rules: tbl}
	comp := NewComponent(Config{Entity: 1, Names: &expr.Names{}, World: w, Registry: NewRegistry()})
	g := &graph.Graph{Index: 1, States: []*graph.Node{{State: 0, Class: "Test"}}}
	inst := comp.Launch(Launch{Graph: g})
	s := inst.State(0)
	s.Active = true

	// Record with nil watcher so entity var 0x10 does not exist yet (read.v == nil).
	var recRuleset, recSetting Recheck
	ctx := inst.Context(nil)
	var gotR, gotS expr.Value
	recRuleset.Record(s, func() { gotR = ctx.Ruleset(0x10) })
	recSetting.Record(s, func() { gotS = ctx.Setting(0x10) })
	if gotR != 50 || gotS != 50 {
		t.Fatalf("initial Ruleset=%v Setting=%v, want 50/50", gotR, gotS)
	}
	if !recRuleset.Same(s) || !recSetting.Same(s) {
		t.Fatalf("Same should hold before any change")
	}

	// Create entity variable 0x10 after recording; both Rechecks must invalidate.
	ev := comp.EntityVar(0x10, true)
	ev.SetBase(75)
	if recRuleset.Same(s) {
		t.Fatalf("recRuleset.Same stayed true after entity var 0x10 was created with 75")
	}
	if recSetting.Same(s) {
		t.Fatalf("recSetting.Same stayed true after entity var 0x10 was created with 75")
	}

	// Re-record now that entity var 0x10 exists (read.v != nil) and verify mutation is detected.
	recRuleset.Record(s, func() { gotR = ctx.Ruleset(0x10) })
	recSetting.Record(s, func() { gotS = ctx.Setting(0x10) })
	if gotR != 75 || gotS != 75 {
		t.Fatalf("re-recorded Ruleset=%v Setting=%v, want 75/75", gotR, gotS)
	}
	if !recRuleset.Same(s) || !recSetting.Same(s) {
		t.Fatalf("Same should hold when entity var unchanged")
	}
	ev.SetBase(99)
	if recRuleset.Same(s) {
		t.Fatalf("recRuleset.Same stayed true after entity var 0x10 mutated to 99")
	}
	if recSetting.Same(s) {
		t.Fatalf("recSetting.Same stayed true after entity var 0x10 mutated to 99")
	}
}

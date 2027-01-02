// SPDX-FileCopyrightText: Copyright (C) 2026 OpenWatch Team
// SPDX-License-Identifier: LicenseRef-OpenWatch-Snapshot-1.0

package workshop_test

import (
	"strings"
	"testing"

	"openwatch/internal/game/gamedata/gamedatatest"
	"openwatch/internal/game/script/expr"
	"openwatch/internal/game/script/runtime"
	"openwatch/internal/game/script/scripttest"
	"openwatch/internal/game/workshop"
)

func compileScript(t *testing.T, script string) (*workshop.Executor, *workshop.Globals, []workshop.Player) {
	t.Helper()
	s, err := workshop.ParseText(script)
	if err != nil {
		t.Fatal(err)
	}
	cat, store := catalogue(t)
	names, err := cat.LoadNames(gamedatatest.Source(t))
	if err != nil {
		t.Fatal(err)
	}
	x, cov, err := workshop.Compile(cat, store, names, scripttest.Names(), s)
	if err != nil || len(cov.NotBound) != 0 {
		t.Fatalf("compile: %v; not bound: %v", err, cov.NotBound)
	}
	x.Match = &match{}
	globals := workshop.NewGlobals(&runtime.BaseWorld{}, 0x7F00)
	x.Vars = globals
	settings := component(store, 0x7F00, globals)
	players := []workshop.Player{{Entity: 0x101, Comp: component(store, 0x101, globals), Actions: settings}}
	return x, globals, players
}

func flattenedStats(v expr.Value, limit int) (depth, nodes int) {
	var walk func(expr.Value) int
	walk = func(cur expr.Value) int {
		if nodes > limit {
			return 0
		}
		nodes++
		arr, ok := cur.(expr.Array)
		if !ok {
			return 0
		}
		best := 1
		for _, elem := range arr {
			if d := 1 + walk(elem); d > best {
				best = d
			}
			if nodes > limit {
				break
			}
		}
		return best
	}
	depth = walk(v)
	return depth, nodes
}

func TestWorkshopSharedSliceDAGStaysBounded(t *testing.T) {
	t.Parallel()
	seed := strings.Repeat("a", 500)
	script := `variables
{
	global:
		0: Base
		1: Mapped
		2: Appended
		3: Indexed
		4: I
}

rule("dag")
{
	event
	{
		Ongoing - Global;
	}

	actions
	{
		Global.Base = String Split(Custom String("` + seed + `"), Custom String(""));
		Global.Mapped = Mapped Array(Global.Base, Global.Base);
		Global.Mapped = Mapped Array(Global.Base, Global.Mapped);
		Global.Appended = Array(Global.Base);
		Global.Appended = Append To Array(Global.Appended, Global.Appended);
		Global.Appended = Append To Array(Global.Appended, Global.Appended);
		Global.Appended = Append To Array(Global.Appended, Global.Appended);
		Global.Appended = Append To Array(Global.Appended, Global.Appended);
		For Global Variable(I, 0, 20, 1);
			Global.Indexed[Global.I] = Global.Base;
		End;
	}
}
`
	x, globals, players := compileScript(t, script)
	for f := 0; f < 5; f++ {
		x.Tick(f, players)
	}
	for i, name := range []string{"Base", "Mapped", "Appended", "Indexed"} {
		v := globals.EntityVar(0x7F00, expr.EntityVarKey(i))
		depth, nodes := flattenedStats(v, 5000)
		if depth > 8 || nodes > 4096 {
			t.Errorf("%s: depth=%d nodes=%d, want depth <= 8 and nodes <= 4096", name, depth, nodes)
		}
	}
}

func TestWorkshopUnmeteredWorkHaltsRunawayScripts(t *testing.T) {
	t.Parallel()
	seed := strings.Repeat("a", 400)
	cases := []struct {
		name   string
		script string
	}{
		{
			name: "nested Mapped Array action",
			script: `variables
{
	global:
		0: A
		1: B
}
rule("runaway")
{
	event { Ongoing - Global; }
	actions
	{
		Global.A = String Split(Custom String("` + seed + `"), Custom String(""));
		Global.B = Mapped Array(Global.A, Count Of(Mapped Array(Global.A, Count Of(Mapped Array(Global.A, 1)))));
	}
}
`,
		},
		{
			name: "nested Filtered and Sorted Array",
			script: `variables
{
	global:
		0: A
		1: B
}
rule("runaway")
{
	event { Ongoing - Global; }
	actions
	{
		Global.A = String Split(Custom String("` + seed + `"), Custom String(""));
		Global.B = Sorted Array(Global.A, Count Of(Filtered Array(Global.A, True)));
	}
}
`,
		},
		{
			name: "quadratic Remove From Array",
			script: `variables
{
	global:
		0: A
		1: B
		2: C
}
rule("runaway")
{
	event { Ongoing - Global; }
	actions
	{
		Global.A = String Split(Custom String("` + seed + `"), Custom String(""));
		Global.B = Mapped Array(Global.A, Current Array Index);
		Global.C = Mapped Array(Global.A, Current Array Index + 1000);
		Global.A = Remove From Array(Global.B, Global.C);
	}
}
`,
		},
		{
			name: "unmetered Ongoing condition",
			script: `variables
{
	global:
		0: A
		1: Ready
}
rule("seed")
{
	event { Ongoing - Global; }
	actions
	{
		Global.A = String Split(Custom String("` + seed + `"), Custom String(""));
		Global.Ready = True;
	}
}
rule("cond")
{
	event { Ongoing - Global; }
	conditions
	{
		Global.Ready == True;
		Is True For Any(Global.A, Is True For Any(Global.A, Is True For Any(Global.A, False))) == True;
	}
	actions
	{
		Global.Ready = False;
	}
}
`,
		},
		{
			name: "unmetered reevaluate",
			script: `variables
{
	global:
		0: A
}
rule("hud")
{
	event { Ongoing - Global; }
	actions
	{
		Create HUD Text(All Players(All Teams), Count Of(Mapped Array(Global.A, Count Of(Mapped Array(Global.A, 1)))), Null, Null, Left, 0, Color(White), Color(White), Color(White), Visible To and String, Default Visibility);
		Global.A = String Split(Custom String("` + seed + `"), Custom String(""));
	}
}
`,
		},
		{
			name: "unmetered chase",
			script: `variables
{
	global:
		0: A
		1: X
}
rule("chase")
{
	event { Ongoing - Global; }
	actions
	{
		Chase Global Variable At Rate(X, Count Of(Mapped Array(Global.A, Count Of(Mapped Array(Global.A, 1)))), 10, Destination and Rate);
		Global.A = String Split(Custom String("` + seed + `"), Custom String(""));
	}
}
`,
		},
		{
			name: "flat append to array fanout",
			script: `variables
{
	global:
		0: A
		1: B
}
rule("append")
{
	event { Ongoing - Global; }
	actions
	{
		Global.A = String Split(Custom String("` + seed + `"), Custom String(""));
		Global.B = Mapped Array(Global.A, Count Of(Append To Array(Global.A, Global.A)));
	}
}
`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			x, _, players := compileScript(t, tc.script)
			for f := 0; f < 25; f++ {
				x.Tick(f, players)
			}
			if tc.name == "unmetered reevaluate" && x.Lasting() == 0 {
				t.Fatalf("%s: lasting HUD text was never created", tc.name)
			}
			if !x.Halted() {
				t.Fatalf("%s: executor did not halt after repeated expression budget overruns", tc.name)
			}
			firedBefore := x.Fired
			x.Trigger("Player Died", workshop.Event{Player: 0x101})
			x.Tick(26, players)
			if x.Fired != firedBefore {
				t.Fatalf("%s: halted executor still fired rules (%d -> %d)", tc.name, firedBefore, x.Fired)
			}
		})
	}
}

func TestWorkshopBenignFlatArrayLoopsCompleteNormally(t *testing.T) {
	t.Parallel()
	script := `variables
{
	global:
		0: A
		1: B
		2: I
}

rule("benign")
{
	event
	{
		Ongoing - Global;
	}

	actions
	{
		For Global Variable(I, 0, 1000, 1);
			Global.A[Global.I] = Global.I;
		End;
		Global.B = Mapped Array(Global.A, Current Array Element + 1);
	}
}
`
	x, globals, players := compileScript(t, script)
	for f := 0; f < 5; f++ {
		x.Tick(f, players)
	}
	if x.Halted() {
		t.Fatal("benign 1000-element flat array loop halted")
	}
	arr, ok := globals.EntityVar(0x7F00, expr.EntityVarKey(1)).(expr.Array)
	if !ok || len(arr) != 1000 || expr.Float(arr[999]) != 1000 {
		t.Fatalf("B = len %d last %v, want len 1000 last 1000", len(arr), arr)
	}
}

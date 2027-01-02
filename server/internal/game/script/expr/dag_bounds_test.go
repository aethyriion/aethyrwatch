// SPDX-FileCopyrightText: Copyright (C) 2026 OpenWatch Team
// SPDX-License-Identifier: LicenseRef-OpenWatch-Snapshot-1.0

package expr

import "testing"

func sharedSliceDAG(leaf Value, fanout, depth int) Array {
	cur := leaf
	for range depth {
		next := make(Array, fanout)
		for i := range next {
			next[i] = cur
		}
		cur = next
	}
	return cur.(Array)
}

func countNodesCapped(v Value, limit int) int {
	n := 0
	var walk func(Value)
	walk = func(cur Value) {
		if n > limit {
			return
		}
		n++
		if arr, ok := cur.(Array); ok {
			for _, item := range arr {
				walk(item)
			}
		}
	}
	walk(v)
	return n
}

func TestRecursiveArrayWalkersBoundSharedSliceDAGs(t *testing.T) {
	t.Parallel()

	entDAG := sharedSliceDAG(Entity{ID: 0x101}, 100, 6)
	if ents := Entities(entDAG); len(ents) == 0 || len(ents) > maxCompareNodes {
		t.Fatalf("Entities returned %d items, want 1..%d", len(ents), maxCompareNodes)
	}

	numDAG := sharedSliceDAG(500.0, 100, 6)
	clamped := WorkshopParameter(numDAG, 0, 10)
	if nodes := countNodesCapped(clamped, maxCompareNodes+1); nodes > maxCompareNodes {
		t.Fatalf("WorkshopParameter produced %d nodes, want <= %d", nodes, maxCompareNodes)
	}

	tagDAG := sharedSliceDAG(Asset{GUID: 0x0D60000000000001}, 100, 6)
	if tags := Tags(tagDAG); len(tags) == 0 || len(tags) > maxCompareNodes {
		t.Fatalf("Tags returned %d items, want 1..%d", len(tags), maxCompareNodes)
	}

	if cmp := compareKeys(numDAG, numDAG); cmp != 0 {
		t.Fatalf("compareKeys on identical DAG = %d, want 0", cmp)
	}

	budget := maxCompareNodes
	flat := appendFlat(nil, numDAG, 0, &budget)
	if len(flat) == 0 || len(flat) > maxCompareNodes {
		t.Fatalf("appendFlat returned %d items, want 1..%d", len(flat), maxCompareNodes)
	}

	eq, used := EqualWithBudget(numDAG, numDAG, 64)
	if eq || used != 64 {
		t.Fatalf("EqualWithBudget(64) = (%v, %d), want (false, 64)", eq, used)
	}
	same, used := SameWithBudget(numDAG, numDAG, 64)
	if same || used != 64 {
		t.Fatalf("SameWithBudget(64) = (%v, %d), want (false, 64)", same, used)
	}
}

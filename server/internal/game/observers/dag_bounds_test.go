// SPDX-FileCopyrightText: Copyright (C) 2026 OpenWatch Team
// SPDX-License-Identifier: LicenseRef-OpenWatch-Snapshot-1.0

package observers

import (
	"testing"

	"openwatch/internal/game/script/expr"
)

func TestIdenticalBoundsSharedSliceDAG(t *testing.T) {
	t.Parallel()
	var dag expr.Value = 1.0
	for range 6 {
		next := make(expr.Array, 100)
		for i := range next {
			next[i] = dag
		}
		dag = next
	}
	if identical(dag, dag) {
		t.Fatal("identical returned true on an oversized shared-slice DAG")
	}
	m := expr.Map{Items: []expr.MapItem{{Key: 1, Value: dag}}}
	if identical(m, m) {
		t.Fatal("identical returned true on a map containing an oversized shared-slice DAG")
	}
	small := expr.Array{1.0, expr.Map{Items: []expr.MapItem{{Key: 2, Value: &expr.ClientText{Text: "ok", Value: expr.Map{Items: []expr.MapItem{{Key: 3, Value: "v"}}}}}}}}
	if !identical(small, small) {
		t.Fatal("identical returned false on an equal small nested value")
	}
}

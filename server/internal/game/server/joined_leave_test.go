// SPDX-FileCopyrightText: Copyright (C) 2026 OpenWatch Team
// SPDX-License-Identifier: LicenseRef-OpenWatch-Snapshot-1.0

package server

import (
	"io"
	"testing"

	"openwatch/internal/gamehost"
	"openwatch/internal/logx"
)

// Catches: an admin whom .forcejoin put in a ranked match who cancels it for everyone, or gets a leave and a rejoin of its own, by leaving.
func TestAJoinedAdminsLeaveCountsForNoOne(t *testing.T) {
	s := New(Config{Log: logx.New(io.Discard)})
	r := s.newRunner()
	admin, other := &sparedPlayer{&cancelPlayer{account: 1}}, &cancelPlayer{account: 2}
	m := &cancelMatch{r: r, players: []Player{admin, other}}
	r.match = m
	r.dropping = admin
	r.playerLeft(admin)
	r.dropping = nil
	r.runTick(0)
	if left, ok := r.left[0].(gamehost.Left); len(r.left) != 1 || !ok || left.Dropped || !left.Cancelled || m.cancelled || r.sentHome[other] {
		t.Errorf("left %+v, the match cancelled %v, the other sent home %v", r.left, m.cancelled, r.sentHome[other])
	}
}

// SPDX-FileCopyrightText: Copyright (C) 2026 OpenWatch Team
// SPDX-License-Identifier: LicenseRef-OpenWatch-Snapshot-1.0

package gameroute

import (
	"fmt"
	mbits "math/bits"
	"sync"

	owbits "openwatch/internal/bits"
	"openwatch/internal/game/commands"
	"openwatch/internal/game/link"
)

const (
	// Angle constants in s16 command units (65536 = 360 degrees).
	spinAngleStepUnits   = 8192 // 45 degrees
	impossiblePitchLimit = 16500
	impossiblePitchMin   = 10

	// Zero-FP spinbot thresholds: 256-frame windows evaluated across a 6-window ring buffer.
	spinWindowFrames      = 256
	spinMaxFrameGap       = 2
	spinZeroPauseFrames   = 16
	spinMinBoth           = 72
	spinMinAxis           = 112
	spinMinYawBins        = 10 // >= 10/16 yaw bins (22.5 deg each)
	spinMinPitchBins      = 6  // >= 6/16 pitch bins (22.5 deg each, >= 135 deg vertical sweep)
	spinWindowMinTaps     = 1
	spinWindowMinFire     = 24
	spinHistorySize       = 6
	spinMinFlaggedWindows = 4
	spinTotalMinTaps      = 6
	spinTotalMinFire      = 96

	// High-bar single-axis yaw firing spinbot thresholds (matching server detector).
	spinYawOnlyMinAxis      = 160
	spinYawOnlyMinBins      = 12
	spinYawOnlyWinMinTaps   = 2
	spinYawOnlyWinMinFire   = 32
	spinYawOnlyTotalMinTaps = 8
	spinYawOnlyTotalMinFire = 128
)

type spinWindow struct {
	frames    int
	both      int
	axisY     int
	axisP     int
	yawMask   uint16
	pitchMask uint16
	taps      int
	fire      int
}

type spinWindowResult struct {
	dualFlagged bool
	yawFlagged  bool
	taps        int
	fire        int
}

// Guard read-only inspects outbound client->server game UDP datagrams inside the launcher's route bridge.
// Undecryptable, non-frame, or message-bearing datagrams are silently passed through so normal gameplay can never break.
type Guard struct {
	onViolation func(reason string)

	mu                   sync.Mutex
	connID               uint32
	cipher               *link.Cipher
	queue                commands.Queue
	scratch              []commands.Command
	hasPrev              bool
	prev                 commands.Command
	prevFiring           bool
	zeroRun              int
	spinWin              spinWindow
	spinHist             [spinHistorySize]spinWindowResult
	spinHistPos          int
	spinHistLen          int
	impossiblePitchCount int
	tripped              bool
}

// NewGuard returns an unarmed outbound anti-cheat guard. Call Arm when a 20600 match handoff supplies UDP link credentials.
func NewGuard(onViolation func(reason string)) *Guard {
	return &Guard{onViolation: onViolation}
}

// Arm configures the guard for a match handoff's client->server UDP credentials and resets per-match detector state.
func (g *Guard) Arm(connID uint32, keyIn []byte, saltIn uint64) error {
	if len(keyIn) != 32 {
		return link.ErrKey
	}
	// Only Open (client->server) is used; a dummy keyOut with distinct saltOut guarantees NewSaltedCipher never rejects ErrSameKey.
	dummyOut := make([]byte, 32)
	c, err := link.NewSaltedCipher(keyIn, dummyOut, saltIn, saltIn^1)
	if err != nil {
		return err
	}
	g.mu.Lock()
	g.connID = connID
	g.cipher = c
	g.queue.Reset()
	g.hasPrev = false
	g.prev = commands.Command{}
	g.prevFiring = false
	g.zeroRun = 0
	g.spinWin = spinWindow{}
	g.spinHist = [spinHistorySize]spinWindowResult{}
	g.spinHistPos = 0
	g.spinHistLen = 0
	g.impossiblePitchCount = 0
	g.tripped = false
	g.mu.Unlock()
	return nil
}

// Inspect decrypts and checks one outbound client->server datagram read-only.
// Any unknown format or decryption failure is silently ignored so normal traffic is never disrupted.
func (g *Guard) Inspect(datagram []byte) {
	if g == nil || isRoute(datagram) {
		return
	}
	connID, ok := link.PeekConnection(datagram)
	if !ok {
		return
	}

	g.mu.Lock()
	if g.tripped || g.cipher == nil || connID != g.connID {
		g.mu.Unlock()
		return
	}
	c := g.cipher
	g.mu.Unlock()

	pkt, ok := c.Open(datagram)
	if !ok || pkt.Kind != link.KindFrame || len(pkt.Payload) == 0 {
		return
	}

	reader := owbits.NewReader(pkt.Payload)
	// Message channel prefix (internal/game/messages/messages.go):
	//   1 bit present; if set, 4 bits reliable count + 4 bits unreliable count.
	// When no messages are piggybacked (present=0, or both counts=0), commands start at the next bit.
	// Datagrams carrying JAM messages are skipped silently; the client repeats commands in overlapping windows every tick.
	if reader.Bit() {
		nRel := reader.Bits(4)
		nUnrel := reader.Bits(4)
		if nRel != 0 || nUnrel != 0 {
			return
		}
	}
	if reader.Err() != nil {
		return
	}

	var violation string
	g.mu.Lock()
	if g.tripped || g.cipher != c {
		g.mu.Unlock()
		return
	}
	cmds, err := commands.ReadInto(reader, g.scratch[:0])
	if err == nil && len(cmds) > 0 {
		g.scratch = cmds
		fresh := g.queue.New(cmds)
		for _, cmd := range fresh {
			if reason := g.observeCommandLocked(cmd); reason != "" {
				g.tripped = true
				violation = reason
				break
			}
		}
	}
	cb := g.onViolation
	g.mu.Unlock()

	if violation != "" && cb != nil {
		cb(violation)
	}
}

func (g *Guard) observeCommandLocked(cmd commands.Command) string {
	// 1. Impossible pitch: >= 10 frames with |Pitch| > 16500 (> 90.6 deg).
	if p := absInt(int(int16(cmd.Pitch))); p > impossiblePitchLimit {
		g.impossiblePitchCount++
		if g.impossiblePitchCount >= impossiblePitchMin {
			return fmt.Sprintf("impossible pitch angle (%d frames > 90.6 deg)", g.impossiblePitchCount)
		}
	}

	// Only primary fire counts as firing so holding secondary/alt-fire (shields, beams, barriers) while turning
	// never triggers spinbot detection.
	firing := (cmd.Buttons & commands.Fire) != 0

	if !g.hasPrev {
		g.prev = cmd
		g.hasPrev = true
		g.prevFiring = firing
		g.zeroRun = 0
		return ""
	}

	if cmd.Frame <= g.prev.Frame {
		return ""
	}

	// 2. Spinbot: 256-frame windows across a 6-window ring buffer.
	// On frame gaps (> 2 frames), skip only the transition delta by re-anchoring prev without zeroing g.spinWin.
	frameGap := cmd.Frame - g.prev.Frame
	if frameGap > spinMaxFrameGap {
		g.prev = cmd
		g.prevFiring = firing
		g.zeroRun = 0
		return ""
	}

	dy := int(int16(cmd.Yaw - g.prev.Yaw))
	dp := int(int16(cmd.Pitch - g.prev.Pitch))
	if dy == 0 && dp == 0 {
		g.zeroRun++
	} else {
		if g.zeroRun >= spinZeroPauseFrames {
			// After a stationary pause (e.g. death/spawn/AFK), skip only the single resume transition delta
			// without zeroing g.spinWin so periodic pauses cannot bypass window completion.
			g.zeroRun = 0
			g.prev = cmd
			g.prevFiring = firing
			return ""
		}
		g.zeroRun = 0
	}

	bigY := absInt(dy) >= spinAngleStepUnits
	bigP := absInt(dp) >= spinAngleStepUnits
	if bigY {
		g.spinWin.axisY++
	}
	if bigP {
		g.spinWin.axisP++
	}
	if bigY && bigP {
		g.spinWin.both++
	}
	g.spinWin.yawMask |= 1 << yawBin(cmd.Yaw)
	g.spinWin.pitchMask |= 1 << pitchBin(cmd.Pitch)
	if firing {
		g.spinWin.fire++
		if !g.prevFiring {
			g.spinWin.taps++
		}
	}
	g.spinWin.frames++

	g.prev = cmd
	g.prevFiring = firing

	if g.spinWin.frames < spinWindowFrames {
		return ""
	}

	w := g.spinWin
	g.spinWin = spinWindow{}
	yawBins := mbits.OnesCount16(w.yawMask)
	pitchBins := mbits.OnesCount16(w.pitchMask)
	dualFlagged := w.both >= spinMinBoth &&
		min(w.axisY, w.axisP) >= spinMinAxis &&
		yawBins >= spinMinYawBins &&
		pitchBins >= spinMinPitchBins &&
		(w.taps >= spinWindowMinTaps || w.fire >= spinWindowMinFire)
	yawFlagged := w.axisY >= spinYawOnlyMinAxis &&
		yawBins >= spinYawOnlyMinBins &&
		(w.taps >= spinYawOnlyWinMinTaps || w.fire >= spinYawOnlyWinMinFire)

	g.spinHist[g.spinHistPos] = spinWindowResult{
		dualFlagged: dualFlagged,
		yawFlagged:  yawFlagged,
		taps:        w.taps,
		fire:        w.fire,
	}
	g.spinHistPos = (g.spinHistPos + 1) % spinHistorySize
	if g.spinHistLen < spinHistorySize {
		g.spinHistLen++
	}

	dualWins, dualTaps, dualFire := 0, 0, 0
	yawWins, yawTaps, yawFire := 0, 0, 0
	for i := 0; i < g.spinHistLen; i++ {
		h := g.spinHist[i]
		if h.dualFlagged {
			dualWins++
			dualTaps += h.taps
			dualFire += h.fire
		}
		if h.yawFlagged {
			yawWins++
			yawTaps += h.taps
			yawFire += h.fire
		}
	}
	if dualWins >= spinMinFlaggedWindows && (dualTaps >= spinTotalMinTaps || dualFire >= spinTotalMinFire) {
		return fmt.Sprintf("spinbot aim pattern (%d/%d windows flagged, taps=%d, fire=%d)", dualWins, g.spinHistLen, dualTaps, dualFire)
	}
	if yawWins >= spinMinFlaggedWindows && (yawTaps >= spinYawOnlyTotalMinTaps || yawFire >= spinYawOnlyTotalMinFire) {
		return fmt.Sprintf("yaw spinbot aim pattern (%d/%d windows flagged, taps=%d, fire=%d)", yawWins, g.spinHistLen, yawTaps, yawFire)
	}
	return ""
}

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

func yawBin(yaw int) uint {
	return uint(uint16(yaw) >> 12) // 16 bins of 22.5 deg across 360 deg
}

func pitchBin(pitch int) uint {
	return uint(uint16(pitch) >> 12) // 16 bins of 22.5 deg (matching aimstat.SpinDetector)
}

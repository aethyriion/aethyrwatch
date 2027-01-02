// SPDX-FileCopyrightText: Copyright (C) 2026 OpenWatch Team
// SPDX-License-Identifier: LicenseRef-OpenWatch-Snapshot-1.0

package gameroute

import (
	"context"
	"net"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"

	owbits "openwatch/internal/bits"
	"openwatch/internal/game/commands"
	"openwatch/internal/game/link"
	"openwatch/internal/logx"
)

type testCmdWriter struct {
	cipher *link.Cipher
	connID uint32
	seq    uint32
}

func newTestLinkPair(t *testing.T, connID uint32, saltIn uint64) (*testCmdWriter, []byte) {
	t.Helper()
	keyIn := make([]byte, 32)
	keyOut := make([]byte, 32)
	for i := range keyIn {
		keyIn[i] = byte(0x21 + i)
		keyOut[i] = byte(0xA5 + i)
	}
	// Client cipher seals outbound packets with keyIn/saltIn.
	cliCipher, err := link.NewSaltedCipher(keyOut, keyIn, saltIn^0x55, saltIn)
	if err != nil {
		t.Fatal(err)
	}
	return &testCmdWriter{cipher: cliCipher, connID: connID}, keyIn
}

func (w *testCmdWriter) sealCommands(t *testing.T, cmds []commands.Command, emptyMsgChannelNineBits bool) []byte {
	t.Helper()
	var bw owbits.Writer
	if emptyMsgChannelNineBits {
		// Real client often sends present=1 with 0 reliable and 0 unreliable messages (9 bits, no padding).
		bw.Bit(true)
		bw.Bits(0, 4)
		bw.Bits(0, 4)
	} else {
		bw.Bit(false)
	}
	writeCommandRecord(&bw, cmds)
	payload, err := bw.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	w.seq++
	dgram, err := w.cipher.Seal(link.Packet{
		Conn:    w.connID,
		Kind:    link.KindFrame,
		Seq:     w.seq,
		Flags:   link.ACK,
		Payload: payload,
	})
	if err != nil {
		t.Fatal(err)
	}
	return dgram
}

func (w *testCmdWriter) sealPiggybackedMessage(t *testing.T) []byte {
	t.Helper()
	var bw owbits.Writer
	bw.Bit(true)
	bw.Bits(1, 4) // 1 reliable message
	bw.Bits(0, 4)
	bw.Align()
	bw.Raw([]byte{1, 0, 0, 0, 1, 2, 0xDE, 0xAD, 0xBE, 0xEF})
	payload, err := bw.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	w.seq++
	dgram, err := w.cipher.Seal(link.Packet{
		Conn:    w.connID,
		Kind:    link.KindFrame,
		Seq:     w.seq,
		Flags:   link.ACK,
		Payload: payload,
	})
	if err != nil {
		t.Fatal(err)
	}
	return dgram
}

func writeCommandRecord(w *owbits.Writer, cmds []commands.Command) {
	const subframeBtn = 0x10000
	var body owbits.Writer
	body.Bits(30, 16) // latency ms
	body.Bits(0, 8)   // key flags
	body.Bits(uint64(len(cmds)), 8)

	first := cmds[0]
	body.Bits(uint64(first.Frame), 32)
	body.Bit(false) // no throttles
	body.Signed(int64(int16(first.Yaw)), 16)
	body.Signed(int64(int16(first.Pitch)), 16)
	btns := uint64(first.Buttons) & 0xFFFFFF
	if first.HasClick {
		btns |= subframeBtn
	} else {
		btns &^= subframeBtn
	}
	body.Bits(btns, 24)
	body.Bits(uint64(first.Action)&0xFF, 8)
	if first.HasClick {
		body.Bits(uint64(first.Subframe)&0xFF, 8)
		body.Signed(int64(int16(first.ClickYaw)), 16)
		body.Signed(int64(int16(first.ClickPitch)), 16)
	}
	body.Bits(uint64(first.Extra)&0xFFFF, 16)

	for i := 1; i < len(cmds); i++ {
		prev, cur := cmds[i-1], cmds[i]
		step := cur.Frame - prev.Frame
		if step == 1 {
			body.Bit(false)
		} else {
			body.Bit(true)
			switch {
			case step < 4:
				body.Bit(true)
				body.Bits(uint64(step), 2)
			case step < 64:
				body.Bit(false)
				body.Bit(true)
				body.Bits(uint64(step), 6)
			default:
				body.Bits(0, 2)
				body.Bits(uint64(step), 32)
			}
		}
		body.Bit(true)  // changed
		body.Bit(false) // no throttle change
		dp := int16(cur.Pitch) - int16(prev.Pitch)
		body.Bit(dp != 0)
		if dp != 0 {
			body.Bits(0, 2)
			body.Signed(int64(dp), 16)
		}
		dy := int16(cur.Yaw) - int16(prev.Yaw)
		body.Bit(dy != 0)
		if dy != 0 {
			body.Bits(0, 2)
			body.Signed(int64(dy), 16)
		}
		body.Bit(false) // extra unchanged
		curBtns := uint64(cur.Buttons) & 0xFFFFFF
		if cur.HasClick {
			curBtns |= subframeBtn
		} else {
			curBtns &^= subframeBtn
		}
		body.Bit(true) // buttons present
		body.Bits(curBtns, 24)
		body.Bit(false) // action unchanged
		if cur.HasClick {
			body.Bits(uint64(cur.Subframe)&0xFF, 8)
			body.Signed(int64(int16(cur.ClickYaw)), 16)
			body.Signed(int64(int16(cur.ClickPitch)), 16)
		}
	}

	w.Bit(true)
	w.Bits(uint64(body.Len()), 32)
	w.Append(&body)
}

func sendBatches(t *testing.T, w *testCmdWriter, g *Guard, cmds []commands.Command) {
	t.Helper()
	// Send overlapping 4-frame windows like the real game client, alternating 1-bit and 9-bit empty message channels.
	for i := 0; i < len(cmds); i += 4 {
		end := min(i+4, len(cmds))
		start := max(0, i-2) // overlap previous 2 frames to exercise Queue deduplication
		g.Inspect(w.sealCommands(t, cmds[start:end], (i/4)%2 == 1))
	}
}

func makeSpinSequence(startFrame uint32, count int, spinPitch bool, fireMode string) []commands.Command {
	cmds := make([]commands.Command, count)
	yaw := 0
	pitch := 0
	for i := 0; i < count; i++ {
		// Step yaw by +12000 (~65.9 deg/frame) to sweep all 16 yaw bins with |dy| >= 45 deg.
		yaw = int(int16(yaw + 12000))
		if spinPitch {
			// Sweep pitch across [-14000, +14000] with steps >= 9000 (~49.4 deg/frame), hitting >= 12/16 pitch bins.
			// Alternate sign and shift phase so consecutive deltas are always >= 9000 and angles cover the full vertical band.
			phase := (i * 1700) % 14000
			if i%2 == 0 {
				pitch = phase
			} else {
				pitch = -14000 + phase
			}
		}
		btns := 0
		switch fireMode {
		case "hold":
			btns = commands.Fire
		case "secondary":
			btns = commands.Secondary
		case "tap":
			// 2 distinct trigger taps per 256-frame window (8 taps across 4 windows).
			if i%128 == 10 {
				btns = commands.Fire
			}
		case "none":
			btns = 0
		}
		cmds[i] = commands.Command{
			Frame:   startFrame + uint32(i),
			Yaw:     yaw,
			Pitch:   pitch,
			Buttons: btns,
		}
	}
	return cmds
}

func TestPitchBinUses22Point5DegreeBins(t *testing.T) {
	// [-6144, +6143] is a 67.5-degree vertical sweep around horizontal (0).
	// Under 22.5-degree bins (matching aimstat.SpinDetector) this covers only 4 bins (14, 15, 0, 1),
	// whereas the old buggy 11.25-degree shift covered 6 bins.
	var mask uint16
	for p := -6144; p <= 6143; p += 256 {
		mask |= 1 << pitchBin(p)
	}
	if got := mask; got != (1<<14 | 1<<15 | 1<<0 | 1<<1) {
		t.Fatalf("67.5 deg pitch mask = %#04x, want 4 bins (0xc003)", got)
	}
}

func TestGuardDetectsDualAxisSpinbotOverEncryptedLink(t *testing.T) {
	for _, mode := range []string{"hold", "tap"} {
		t.Run("full_fire_"+mode, func(t *testing.T) {
			const connID uint32 = 0x12345
			const saltIn uint64 = 0x0102030405060708
			w, keyIn := newTestLinkPair(t, connID, saltIn)

			var violations []string
			g := NewGuard(func(reason string) { violations = append(violations, reason) })
			if err := g.Arm(connID, keyIn, saltIn); err != nil {
				t.Fatalf("Arm: %v", err)
			}

			// 4 windows of 256 transitions = 1025 frames (plus margin).
			cmds := makeSpinSequence(100, 4*spinWindowFrames+10, true, mode)
			sendBatches(t, w, g, cmds)

			if len(violations) != 1 || !strings.Contains(violations[0], "spinbot") {
				t.Fatalf("mode %s: violations = %v, want exactly 1 spinbot violation", mode, violations)
			}
		})
	}

	// Pure dual-axis spinbot with axisY=128 (< spinYawOnlyMinAxis=160) so ONLY the dual-axis criterion can fire.
	t.Run("dual_axis_below_yaw_only_bar", func(t *testing.T) {
		const connID uint32 = 0x12346
		w, keyIn := newTestLinkPair(t, connID, 0x5555)

		var violations []string
		g := NewGuard(func(reason string) { violations = append(violations, reason) })
		if err := g.Arm(connID, keyIn, 0x5555); err != nil {
			t.Fatal(err)
		}

		// In each 256-frame window, alternate 128 dual-axis spin frames (both=128 >= 72, axisY=128 >= 112 & < 160,
		// axisP=128 >= 112, yawBins>=10, pitchBins=8 >= 6) with 128 calm frames.
		var cmds []commands.Command
		yaw := 0
		pitch := 0
		for i := 0; i < 4*spinWindowFrames+10; i++ {
			pos := i % spinWindowFrames
			if pos < 128 {
				yaw = int(int16(yaw + 12000))
				phase := (i * 1700) % 14000
				if i%2 == 0 {
					pitch = phase
				} else {
					pitch = -14000 + phase
				}
			} else {
				yaw = int(int16(yaw + 100))
			}
			cmds = append(cmds, commands.Command{
				Frame:   uint32(100 + i),
				Yaw:     yaw,
				Pitch:   pitch,
				Buttons: commands.Fire,
			})
		}
		sendBatches(t, w, g, cmds)
		if len(violations) != 1 || !strings.Contains(violations[0], "spinbot aim pattern") {
			t.Fatalf("pure dual-axis violations = %v, want 1 dual-axis spinbot violation", violations)
		}
	})
}

func TestGuardDetectsHighBarSingleAxisYawSpinbot(t *testing.T) {
	for _, mode := range []string{"hold", "tap"} {
		t.Run("yaw_only_"+mode, func(t *testing.T) {
			const connID uint32 = 0x22222
			const saltIn uint64 = 0x9988776655443322
			w, keyIn := newTestLinkPair(t, connID, saltIn)

			var violations []string
			g := NewGuard(func(reason string) { violations = append(violations, reason) })
			if err := g.Arm(connID, keyIn, saltIn); err != nil {
				t.Fatal(err)
			}

			// Furious yaw-only spinning while primary firing across 4+ windows MUST trigger yaw spinbot.
			cmds := makeSpinSequence(1, 4*spinWindowFrames+10, false, mode)
			sendBatches(t, w, g, cmds)

			if len(violations) != 1 || !strings.Contains(violations[0], "yaw spinbot") {
				t.Fatalf("yaw-only mode %s: violations = %v, want 1 yaw spinbot violation", mode, violations)
			}
		})
	}

	// Below-bar single-axis yaw turning (axisY=140 < 160) must NOT trigger.
	t.Run("yaw_only_below_bar_ignored", func(t *testing.T) {
		const connID uint32 = 0x22223
		w, keyIn := newTestLinkPair(t, connID, 0x1111)

		var violations []string
		g := NewGuard(func(reason string) { violations = append(violations, reason) })
		if err := g.Arm(connID, keyIn, 0x1111); err != nil {
			t.Fatal(err)
		}

		var cmds []commands.Command
		yaw := 0
		for i := 0; i < 6*spinWindowFrames+10; i++ {
			if i%spinWindowFrames < 140 {
				yaw = int(int16(yaw + 12000))
			} else {
				yaw = int(int16(yaw + 100))
			}
			cmds = append(cmds, commands.Command{
				Frame:   uint32(1 + i),
				Yaw:     yaw,
				Pitch:   0,
				Buttons: commands.Fire,
			})
		}
		sendBatches(t, w, g, cmds)
		if len(violations) != 0 {
			t.Fatalf("below-bar yaw turning falsely triggered: %v", violations)
		}
	})
}

func TestGuardIgnoresSecondaryHoldSpinAndNonFiringSpin(t *testing.T) {
	// (a) Holding Secondary (shield / beam / matrix) while spinning wildly on BOTH axes or yaw-only must NEVER trip spinbot.
	for _, spinPitch := range []bool{true, false} {
		name := "secondary_yaw_only"
		if spinPitch {
			name = "secondary_dual_axis"
		}
		t.Run(name, func(t *testing.T) {
			const connID uint32 = 0x33330
			w, keyIn := newTestLinkPair(t, connID, 0)

			var violations []string
			g := NewGuard(func(reason string) { violations = append(violations, reason) })
			if err := g.Arm(connID, keyIn, 0); err != nil {
				t.Fatal(err)
			}

			cmds := makeSpinSequence(1, 8*spinWindowFrames+10, spinPitch, "secondary")
			sendBatches(t, w, g, cmds)

			if len(violations) != 0 {
				t.Fatalf("secondary-button spin falsely triggered: %v", violations)
			}
		})
	}

	// Spinning wildly in spawn without firing must NEVER trigger.
	t.Run("non_firing_spin", func(t *testing.T) {
		const connID uint32 = 0x33333
		w, keyIn := newTestLinkPair(t, connID, 0)

		var violations []string
		g := NewGuard(func(reason string) { violations = append(violations, reason) })
		if err := g.Arm(connID, keyIn, 0); err != nil {
			t.Fatal(err)
		}

		cmds := makeSpinSequence(1, 8*spinWindowFrames+10, true, "none")
		sendBatches(t, w, g, cmds)

		if len(violations) != 0 {
			t.Fatalf("non-firing spin falsely triggered: %v", violations)
		}
	})
}

func TestGuardIgnores67Point5DegVerticalSweep(t *testing.T) {
	// (b) A 67.5-degree vertical sweep ([-6144, +6143]) covers only 4 bins of 22.5 deg (< spinMinPitchBins=6),
	// whereas the old 11.25-deg pitchBin bug counted 6 bins and falsely tripped dual-axis spinbot.
	// Keep yaw steps at 120/window (< spinYawOnlyMinAxis=160) and 11 yaw bins (< spinYawOnlyMinBins=12) so
	// every dual-axis threshold EXCEPT pitchBins is met.
	const connID uint32 = 0x33334
	w, keyIn := newTestLinkPair(t, connID, 99)

	var violations []string
	g := NewGuard(func(reason string) { violations = append(violations, reason) })
	if err := g.Arm(connID, keyIn, 99); err != nil {
		t.Fatal(err)
	}

	var cmds []commands.Command
	yaw := 0
	for i := 0; i < 6*spinWindowFrames+10; i++ {
		pos := i % spinWindowFrames
		pitch := 0
		if pos < 120 {
			// Sweep 11 yaw bins (0..10 * 4096) with steps >= 8192.
			yaw = ((pos * 3) % 11) * 4096
			// Sweep pitch across [-6144, +6143] (67.5 deg) with steps >= 8192:
			// even frames in [+3000, +6100], odd frames in [-6100, -3000] -> |dp| >= 9000, span 67.0 deg (4 bins).
			off := (pos * 313) % 3100
			if pos%2 == 0 {
				pitch = 3000 + off
			} else {
				pitch = -6100 + off
			}
		} else {
			yaw = 0
			pitch = 0
		}
		cmds = append(cmds, commands.Command{
			Frame:   uint32(1 + i),
			Yaw:     yaw,
			Pitch:   pitch,
			Buttons: commands.Fire,
		})
	}
	sendBatches(t, w, g, cmds)
	if len(violations) != 0 {
		t.Fatalf("67.5-degree vertical sweep falsely triggered spinbot: %v", violations)
	}
}

func TestGuardPeriodicPausesAndGapsDoNotResetSpinWindow(t *testing.T) {
	// (d) Spin for 200 frames (< 256), then insert a 3-frame gap or an 18-frame zero-delta pause, repeated 10 times.
	// Neither gaps nor stationary pauses wipe g.spinWin, so the spinbot MUST still be detected!
	const connID uint32 = 0x44444
	w, keyIn := newTestLinkPair(t, connID, 42)

	var violations []string
	g := NewGuard(func(reason string) { violations = append(violations, reason) })
	if err := g.Arm(connID, keyIn, 42); err != nil {
		t.Fatal(err)
	}

	var cmds []commands.Command
	frame := uint32(1)
	for round := 0; round < 10; round++ {
		part := makeSpinSequence(frame, 200, true, "hold")
		cmds = append(cmds, part...)
		frame += 200
		if round%2 == 0 {
			frame += 3 // 3-frame gap (> spinMaxFrameGap) must NOT wipe g.spinWin
		} else {
			last := part[len(part)-1]
			for z := 0; z < spinZeroPauseFrames+2; z++ {
				cmds = append(cmds, commands.Command{
					Frame:   frame,
					Yaw:     last.Yaw,
					Pitch:   last.Pitch,
					Buttons: commands.Fire,
				})
				frame++
			}
		}
	}
	sendBatches(t, w, g, cmds)

	if len(violations) != 1 || !strings.Contains(violations[0], "spinbot") {
		t.Fatalf("spinbot with periodic pauses/gaps bypassed Guard: violations=%v", violations)
	}
}

func TestGuardIgnoresSpectatorClickSnaps(t *testing.T) {
	// (c) Blatant pSilent is intentionally NOT enforced in the UDP proxy because spectator camera cycling on LMB
	// snaps angles on frameGap == 1 (server SpinDetector enforces pSilent with IsDead/BreakAim context).
	const connID uint32 = 0x55555
	const saltIn uint64 = 0xCAFEBABE11223344
	w, keyIn := newTestLinkPair(t, connID, saltIn)

	var violations []string
	g := NewGuard(func(reason string) { violations = append(violations, reason) })
	if err := g.Arm(connID, keyIn, saltIn); err != nil {
		t.Fatal(err)
	}

	var cmds []commands.Command
	frame := uint32(10)
	for i := 0; i < 20; i++ {
		cmds = append(cmds,
			commands.Command{Frame: frame, Yaw: 0, Pitch: 0},
			commands.Command{
				Frame:      frame + 1,
				Yaw:        0,
				Pitch:      0,
				Buttons:    commands.Fire,
				HasClick:   true,
				Subframe:   128,
				ClickYaw:   16384, // 90 deg off crosshair on consecutive frame (spectator click snap)
				ClickPitch: 0,
			},
		)
		frame += 2
	}
	sendBatches(t, w, g, cmds)
	if len(violations) != 0 {
		t.Fatalf("spectator click snaps falsely triggered Guard: %v", violations)
	}
}

func TestGuardDetectsImpossiblePitch(t *testing.T) {
	const connID uint32 = 0x66666
	w, keyIn := newTestLinkPair(t, connID, 7)

	var violations []string
	g := NewGuard(func(reason string) { violations = append(violations, reason) })
	if err := g.Arm(connID, keyIn, 7); err != nil {
		t.Fatal(err)
	}

	// Max legitimate pitch (±16384 = ±90 deg) for 100 frames must never trigger.
	var valid []commands.Command
	for i := uint32(1); i <= 100; i++ {
		p := 16384
		if i%2 == 0 {
			p = -16384
		}
		valid = append(valid, commands.Command{Frame: i, Yaw: int(i * 100), Pitch: p})
	}
	sendBatches(t, w, g, valid)
	if len(violations) != 0 {
		t.Fatalf("valid ±90 deg pitch triggered: %v", violations)
	}

	// 9 frames with |Pitch| > 16500: below threshold 10.
	var bad9 []commands.Command
	for i := uint32(101); i <= 109; i++ {
		p := 16600
		if i%2 == 0 {
			p = -16600
		}
		bad9 = append(bad9, commands.Command{Frame: i, Yaw: 0, Pitch: p})
	}
	sendBatches(t, w, g, bad9)
	if len(violations) != 0 {
		t.Fatalf("9 impossible pitch frames triggered early: %v", violations)
	}

	// 10th impossible pitch frame triggers!
	g.Inspect(w.sealCommands(t, []commands.Command{{Frame: 110, Yaw: 0, Pitch: -17000}}, false))
	if len(violations) != 1 || !strings.Contains(violations[0], "impossible pitch") {
		t.Fatalf("10th impossible pitch frame: violations = %v, want 1 impossible pitch violation", violations)
	}
}

func TestGuardBridgeNormalPlayAndMalformedPacketsPassUntouched(t *testing.T) {
	server, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	upstream, err := net.DialUDP("udp4", nil, server.LocalAddr().(*net.UDPAddr))
	if err != nil {
		t.Fatal(err)
	}
	local, err := Listen(netip.AddrPortFrom(netip.MustParseAddr("127.0.0.1"), 0))
	if err != nil {
		t.Fatal(err)
	}

	const connID uint32 = 0x77777
	const saltIn uint64 = 0xDEADBEEFCAFE0001
	w, keyIn := newTestLinkPair(t, connID, saltIn)

	var (
		mu         sync.Mutex
		violations []string
	)
	guard := NewGuard(func(reason string) {
		mu.Lock()
		violations = append(violations, reason)
		mu.Unlock()
	})
	if err := guard.Arm(connID, keyIn, saltIn); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		BridgeWithGuard(ctx, local, []Conn{upstream}, server.LocalAddr().(*net.UDPAddr).AddrPort(), 0, logx.New(&syncBuffer{}), guard)
		close(done)
	}()
	t.Cleanup(func() { cancel(); <-done })

	game, err := net.DialUDP("udp4", nil, &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: LocalPort(local)})
	if err != nil {
		t.Fatal(err)
	}
	defer game.Close()

	// Build a mix of: normal gameplay packets, garbage bytes, wrong-key encrypted packet, piggybacked message packet.
	wrongWriter, _ := newTestLinkPair(t, connID+1, 0)
	packets := [][]byte{
		[]byte("short-garbage"),
		append(make([]byte, link.HeaderSize), 0xAB, 0xCD), // bad magic/tag
		wrongWriter.sealCommands(t, []commands.Command{{Frame: 1, Yaw: 100, Pitch: 200}}, false),
		w.sealPiggybackedMessage(t),
	}
	for i := uint32(1); i <= 40; i++ {
		cmds := []commands.Command{
			{Frame: i, Yaw: int(i * 400), Pitch: int((i%10)*200 - 1000), Buttons: commands.Fire},
		}
		packets = append(packets, w.sealCommands(t, cmds, i%2 == 0))
	}

	for _, p := range packets {
		if _, err := game.Write(p); err != nil {
			t.Fatal(err)
		}
	}

	buf := make([]byte, 2048)
	received := 0
	_ = server.SetReadDeadline(time.Now().Add(2 * time.Second))
	for received < len(packets) {
		n, _, err := server.ReadFromUDP(buf)
		if err != nil {
			t.Fatalf("received %d/%d packets before err: %v", received, len(packets), err)
		}
		if n != len(packets[received]) {
			t.Fatalf("packet %d length mismatch: got %d, want %d", received, n, len(packets[received]))
		}
		received++
	}

	mu.Lock()
	defer mu.Unlock()
	if len(violations) != 0 {
		t.Fatalf("normal play + malformed packets triggered violations: %v", violations)
	}
}

func TestGuardBridgeEndToEndViolationCancelsCleanly(t *testing.T) {
	server, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	upstream, err := net.DialUDP("udp4", nil, server.LocalAddr().(*net.UDPAddr))
	if err != nil {
		t.Fatal(err)
	}
	local, err := Listen(netip.AddrPortFrom(netip.MustParseAddr("127.0.0.1"), 0))
	if err != nil {
		t.Fatal(err)
	}

	const connID uint32 = 0x88888
	w, keyIn := newTestLinkPair(t, connID, 12345)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	gotViolation := make(chan string, 1)
	guard := NewGuard(func(reason string) {
		select {
		case gotViolation <- reason:
		default:
		}
		cancel() // simulate join.go cancelling session synchronously on violation (must not deadlock!)
	})
	if err := guard.Arm(connID, keyIn, 12345); err != nil {
		t.Fatal(err)
	}

	done := make(chan struct{})
	go func() {
		BridgeWithGuard(ctx, local, []Conn{upstream}, server.LocalAddr().(*net.UDPAddr).AddrPort(), 0, logx.New(&syncBuffer{}), guard)
		close(done)
	}()

	game, err := net.DialUDP("udp4", nil, &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: LocalPort(local)})
	if err != nil {
		t.Fatal(err)
	}
	defer game.Close()

	// Send 10 impossible-pitch frames in one encrypted datagram.
	bad := make([]commands.Command, 10)
	for i := range bad {
		bad[i] = commands.Command{Frame: uint32(i + 1), Yaw: 0, Pitch: 20000}
	}
	if _, err := game.Write(w.sealCommands(t, bad, false)); err != nil {
		t.Fatal(err)
	}

	select {
	case reason := <-gotViolation:
		if !strings.Contains(reason, "impossible pitch") {
			t.Fatalf("unexpected violation reason: %q", reason)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for bridge guard violation")
	}

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("bridge did not exit cleanly after OnViolation cancelled ctx")
	}
}

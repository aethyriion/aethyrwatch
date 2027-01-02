// SPDX-FileCopyrightText: Copyright (C) 2026 OpenWatch Team
// SPDX-License-Identifier: LicenseRef-OpenWatch-Snapshot-1.0

package aimstat

import (
	"math"
	"math/rand"
	"testing"
)

// TestSpinbotTriggersTierAWithin20Seconds verifies that a multi-axis spinbot sweeping yaw and pitch
// across >= 10/16 yaw bins and >= 6/16 pitch bins while firing triggers Tier A spinbot within 20s
// (~1200 frames at 60 Hz) and fires once.
func TestSpinbotTriggersTierAWithin20Seconds(t *testing.T) {
	t.Run("continuous fire spinbot via SpinDetector and Collector", func(t *testing.T) {
		var got []LiveViolation
		c := New(Config{
			OnViolation: func(v LiveViolation) { got = append(got, v) },
		})
		d := NewSpinDetector()

		yaw := 0
		pitchSeq := [...]int{-15000, 14500, -10000, 10000, -5000, 5000, -13500, 13500}
		triggeredAt := 0

		// 1200 frames = 20s at 60 Hz.
		for frame := uint32(1); frame <= 1200; frame++ {
			yaw = (yaw + 11000) & 0xFFFF // ~60.4 deg/frame across all 16 yaw bins
			pitch := pitchSeq[int(frame)%len(pitchSeq)]
			c.Add(&Frame{
				Number:      frame,
				Yaw:         yaw,
				Pitch:       pitch,
				RawPitch:    pitch,
				HasRawPitch: true,
				Fire:        true,
			})
			if v, ok := d.Add(frame, yaw, pitch, pitch, true, false); ok && v.Tier == TierA && v.Reason == ReasonSpinbot {
				if triggeredAt == 0 {
					triggeredAt = int(frame)
				}
			}
		}

		if triggeredAt == 0 || triggeredAt > 1200 {
			t.Fatalf("SpinDetector did not trigger Tier A spinbot within 20s (1200 frames): triggeredAt=%d", triggeredAt)
		}
		spinCount := 0
		for _, v := range got {
			if v.Tier == TierA && v.Reason == ReasonSpinbot {
				spinCount++
			}
		}
		if spinCount != 1 {
			t.Fatalf("Collector emitted %d Tier A spinbot violations, want 1: %+v", spinCount, got)
		}
	})

	t.Run("tap-fire spinbot triggers on taps >= 6 across 4 of 6 windows", func(t *testing.T) {
		d := NewSpinDetector()
		yaw := 0
		pitch := -15000
		var triggered bool
		for frame := uint32(1); frame <= 6*spinWindowFrames; frame++ {
			win := int((frame - 1) / spinWindowFrames)
			// Spin during windows 0, 1, 3, 4 (4 of 6), calm during windows 2 and 5.
			spinning := win == 0 || win == 1 || win == 3 || win == 4
			fire := false
			if spinning {
				yaw = (yaw + 12288) & 0xFFFF // 67.5 deg/frame
				// Cycle through 8 pitch positions spanning [-15000, +15000] with >= 45 deg steps.
				seq := [...]int{-15000, 14500, -10000, 10000, -5000, 5000, -13500, 13500}
				pitch = seq[int(frame)%len(seq)]
				// 2 short taps per qualifying window (total 8 taps >= 6, total fire = 8 < 96).
				posInWin := int((frame - 1) % spinWindowFrames)
				fire = posInWin == 10 || posInWin == 100
			}
			if v, ok := d.Add(frame, yaw, pitch, pitch, fire, false); ok && v.Tier == TierA && v.Reason == ReasonSpinbot {
				triggered = true
			}
		}
		if !triggered {
			t.Fatal("intermittent tap-fire spinbot (4/6 windows, 8 taps) did not trigger Tier A")
		}
	})

	t.Run("spinning without firing does not trigger Tier A", func(t *testing.T) {
		d := NewSpinDetector()
		yaw := 0
		seq := [...]int{-15000, 14500, -10000, 10000, -5000, 5000, -13500, 13500}
		for frame := uint32(1); frame <= 6*spinWindowFrames; frame++ {
			yaw = (yaw + 12288) & 0xFFFF
			pitch := seq[int(frame)%len(seq)]
			if v, ok := d.Add(frame, yaw, pitch, pitch, false, false); ok {
				t.Fatalf("non-firing spin unexpectedly triggered %+v at frame %d", v, frame)
			}
		}
	})
}

// TestSingleAxisYawSpawnSpinDoesNotTrigger verifies that single-axis yaw spawn-spinning
// without active shooting (no fire, or a single stray tap) produces zero Tier A alerts.
func TestSingleAxisYawSpawnSpinDoesNotTrigger(t *testing.T) {
	for _, tc := range []struct {
		name     string
		yawStep  int
		pitchAmp int
		oneTap   bool
	}{
		{"360deg-per-frame flat pitch", 65536, 0, false},
		{"180deg-per-frame flat pitch", 32768, 0, false},
		{"90deg-per-frame flat pitch", 16384, 0, false},
		{"75deg-per-frame gentle pitch bob no fire", 13653, 1800, false},
		{"75deg-per-frame flat pitch single stray tap", 13653, 0, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := NewSpinDetector()
			yaw := 0
			for frame := uint32(1); frame <= 3000; frame++ {
				yaw = (yaw + tc.yawStep) & 0xFFFF
				pitch := 0
				if tc.pitchAmp > 0 {
					pitch = int(math.Round(float64(tc.pitchAmp) * math.Sin(float64(frame)*0.2)))
				}
				fire := tc.oneTap && frame == 10
				if v, ok := d.Add(frame, yaw, pitch, pitch, fire, false); ok && v.Tier == TierA {
					t.Fatalf("single-axis yaw spawn-spin triggered Tier A at frame %d: %+v", frame, v)
				}
			}
		})
	}
}

// TestSingleAxisYawSpinbotWhileFiringTriggersTierA verifies that a single-axis yaw spinbot
// sweeping >= 12/16 yaw bins with >= 45 deg/frame steps while actively shooting triggers Tier A.
func TestSingleAxisYawSpinbotWhileFiringTriggersTierA(t *testing.T) {
	t.Run("continuous fire yaw spinbot triggers within 20s", func(t *testing.T) {
		d := NewSpinDetector()
		yaw := 0
		triggered := 0
		for frame := uint32(1); frame <= 1200; frame++ {
			yaw = (yaw + 13653) & 0xFFFF // ~75 deg/frame across all 16 yaw bins
			pitch := int(math.Round(1800 * math.Sin(float64(frame)*0.2)))
			if v, ok := d.Add(frame, yaw, pitch, pitch, frame%4 != 0, false); ok && v.Tier == TierA && v.Reason == ReasonSpinbot {
				triggered++
			}
		}
		if triggered != 1 {
			t.Fatalf("continuous-fire single-axis yaw spinbot emitted %d Tier A spinbot alerts, want 1", triggered)
		}
	})

	t.Run("tap-fire yaw spinbot triggers on >= 2 taps/window and >= 8 total across 4 of 6 windows", func(t *testing.T) {
		d := NewSpinDetector()
		yaw := 0
		triggered := 0
		for frame := uint32(1); frame <= 6*spinWindowFrames; frame++ {
			win := int((frame - 1) / spinWindowFrames)
			spinning := win == 0 || win == 1 || win == 3 || win == 4
			fire := false
			if spinning {
				yaw = (yaw + 11000) & 0xFFFF // ~60.4 deg/frame across all 16 yaw bins
				pos := int((frame - 1) % spinWindowFrames)
				fire = pos == 10 || pos == 120
			}
			if v, ok := d.Add(frame, yaw, 0, 0, fire, false); ok && v.Tier == TierA && v.Reason == ReasonSpinbot {
				triggered++
			}
		}
		if triggered != 1 {
			t.Fatalf("tap-fire single-axis yaw spinbot emitted %d Tier A alerts, want 1", triggered)
		}
	})
}

// TestHighSensitivityFlickingDoesNotTrigger verifies that fast human high-sensitivity flicking
// with real mouse steps does not trigger Tier A or Tier C alerts.
func TestHighSensitivityFlickingDoesNotTrigger(t *testing.T) {
	rng := rand.New(rand.NewSource(42))
	d := NewSpinDetector()
	const mouseStep = 9.02 // high-sens mouse quantization step in command units
	yawF, pitchF := 0.0, 0.0
	frame := uint32(1)

	for round := range 80 {
		// Walking / looking around with high-sens mouse turns.
		for range 20 {
			yawF += float64(rng.Intn(21)-10) * mouseStep
			pitchF = math.Max(-6000, math.Min(6000, pitchF+float64(rng.Intn(7)-3)*mouseStep))
			y := int(math.Round(yawF)) & 0xFFFF
			p := int(math.Round(pitchF))
			if v, ok := d.Add(frame, y, p, p, false, false); ok {
				t.Fatalf("high-sens normal play triggered %+v at frame %d (round %d)", v, frame, round)
			}
			frame++
		}
		// Fast 120 deg horizontal flick over 5 frames + ±25 deg vertical adjustment, then fire burst.
		targetYaw := yawF + (float64(rng.Intn(2)*2-1))*21845 // +-120 deg
		targetPitch := float64(rng.Intn(9000) - 4500)        // +-25 deg
		startYaw, startPitch := yawF, pitchF
		for k := 1; k <= 5; k++ {
			s := minJerk(float64(k) / 5.0)
			// Quantize to mouse counts.
			yawF = startYaw + math.Round((targetYaw-startYaw)*s/mouseStep)*mouseStep
			pitchF = startPitch + math.Round((targetPitch-startPitch)*s/mouseStep)*mouseStep
			y := int(math.Round(yawF)) & 0xFFFF
			p := int(math.Round(pitchF))
			if v, ok := d.Add(frame, y, p, p, k == 5, false); ok {
				t.Fatalf("high-sens flick triggered %+v at frame %d (round %d)", v, frame, round)
			}
			frame++
		}
		// Tracking burst while firing.
		for range 8 {
			yawF += float64(rng.Intn(5)-2) * mouseStep
			pitchF += float64(rng.Intn(3)-1) * mouseStep
			y := int(math.Round(yawF)) & 0xFFFF
			p := int(math.Round(pitchF))
			if v, ok := d.Add(frame, y, p, p, true, false); ok {
				t.Fatalf("high-sens tracking triggered %+v at frame %d (round %d)", v, frame, round)
			}
			frame++
		}
	}
}

// TestBreakAndFrameGapResetSpinWindow verifies that explicit Break() and long inactivity (> 120 frames)
// reset the active 256-frame window, while small packet-loss frame gaps (3..60 frames) skip only the
// gap transition delta so cheaters cannot bypass spinbot detection by dropping a few frames every 200 frames.
func TestBreakAndFrameGapResetSpinWindow(t *testing.T) {
	seq := [...]int{-15000, 14500, -10000, 10000, -5000, 5000, -13500, 13500}

	t.Run("explicit Break resets before 256 frames", func(t *testing.T) {
		d := NewSpinDetector()
		frame := uint32(1)
		yaw := 0
		for range 10 {
			for range 200 {
				yaw = (yaw + 12288) & 0xFFFF
				pitch := seq[int(frame)%len(seq)]
				if v, ok := d.Add(frame, yaw, pitch, pitch, true, false); ok {
					t.Fatalf("Break did not reset active window: %+v at frame %d", v, frame)
				}
				frame++
			}
			d.Break()
		}
	})

	t.Run("long inactivity gap (> 120 frames) resets before 256 frames", func(t *testing.T) {
		d := NewSpinDetector()
		frame := uint32(1)
		yaw := 0
		for range 10 {
			for range 200 {
				yaw = (yaw + 12288) & 0xFFFF
				pitch := seq[int(frame)%len(seq)]
				if v, ok := d.Add(frame, yaw, pitch, pitch, true, false); ok {
					t.Fatalf("inactivity gap > 120 did not reset active window: %+v at frame %d", v, frame)
				}
				frame++
			}
			frame += 130 // > 2s inactivity
		}
	})

	t.Run("small frame gap (3..60 frames) does not reset spin window", func(t *testing.T) {
		d := NewSpinDetector()
		frame := uint32(1)
		yaw := 0
		triggered := 0
		for range 8 {
			for range 200 {
				yaw = (yaw + 12288) & 0xFFFF
				pitch := seq[int(frame)%len(seq)]
				if v, ok := d.Add(frame, yaw, pitch, pitch, true, false); ok && v.Tier == TierA && v.Reason == ReasonSpinbot {
					triggered++
				}
				frame++
			}
			frame += 5 // small gap (<= 60 frames) must NOT reset d.cur
		}
		if triggered != 1 {
			t.Fatalf("small-gap spinbot bypass emitted %d Tier A alerts, want 1", triggered)
		}
	})

	t.Run("small frame gap skips the discontinuous transition delta", func(t *testing.T) {
		d := NewSpinDetector()
		d.Add(1, 0, 0, 0, false, false)
		d.Add(10, 32768, 12000, 12000, true, false) // 180 deg yaw + 66 deg pitch jump across 9-frame gap
		if d.cur.axisY != 0 || d.cur.axisP != 0 || d.cur.both != 0 {
			t.Fatalf("gap transition delta was counted: axisY=%d axisP=%d both=%d, want 0/0/0",
				d.cur.axisY, d.cur.axisP, d.cur.both)
		}
		if d.cur.frames != 2 {
			t.Fatalf("window frame count after small gap = %d, want 2 (d.cur preserved)", d.cur.frames)
		}
	})
}

// TestBlatantPSilentTriggersTierAAfterFiveConsecutiveHits verifies that >= 5 small-gap
// (frameGap 1..2) HoldClick violations >= 45 deg trigger Tier A blatant_psilent, while larger gaps
// (> 2), non-held clicks, and < 45 deg clicks do not.
func TestBlatantPSilentTriggersTierAAfterFiveConsecutiveHits(t *testing.T) {
	t.Run("consecutive frameGap == 1 triggers on 5th hit and ignores gap > 2", func(t *testing.T) {
		var got []LiveViolation
		c := New(Config{
			OnViolation: func(v LiveViolation) { got = append(got, v) },
		})

		// Non-qualifying clicks must never count toward blatant pSilent.
		c.ClickFrame(90.0, true, 3)  // frame gap > 2
		c.ClickFrame(90.0, true, 0)  // non-consecutive
		c.ClickFrame(44.9, true, 1)  // below 45 deg
		c.ClickFrame(60.0, false, 1) // not held

		// First 4 consecutive >= 45 deg violations: no Tier A yet.
		for range 4 {
			c.ClickFrame(45.0, true, 1)
		}
		if len(got) != 0 {
			t.Fatalf("triggered before 5 hits: %+v", got)
		}

		// 5th consecutive >= 45 deg violation triggers Tier A blatant_psilent once.
		c.ClickFrame(72.5, true, 1)
		if len(got) != 1 || got[0].Tier != TierA || got[0].Reason != ReasonBlatantPSilent {
			t.Fatalf("5th blatant pSilent click emitted %+v, want single Tier A %q", got, ReasonBlatantPSilent)
		}

		// Subsequent hits do not re-emit Tier A.
		c.ClickFrame(80.0, true, 1)
		if len(got) != 1 {
			t.Fatalf("Tier A blatant_psilent re-emitted: %+v", got)
		}
	})

	t.Run("dropping 1 frame (frameGap == 2) before clicking still triggers blatant_psilent", func(t *testing.T) {
		var got []LiveViolation
		c := New(Config{
			OnViolation: func(v LiveViolation) { got = append(got, v) },
		})
		for range 4 {
			c.ClickFrame(60.0, true, 2)
		}
		if len(got) != 0 {
			t.Fatalf("triggered before 5 hits: %+v", got)
		}
		c.ClickFrame(60.0, true, 2)
		if len(got) != 1 || got[0].Tier != TierA || got[0].Reason != ReasonBlatantPSilent {
			t.Fatalf("5th frameGap==2 blatant pSilent click emitted %+v, want single Tier A %q", got, ReasonBlatantPSilent)
		}
	})
}

// TestImpossibleWirePitchTriggersTierAAfterTenFrames verifies that >= 10 raw wire commands
// with |Pitch| > 16500 (> 90.6 deg) trigger Tier A impossible_pitch even when effective Pitch is clamped.
func TestImpossibleWirePitchTriggersTierAAfterTenFrames(t *testing.T) {
	var got []LiveViolation
	c := New(Config{
		OnViolation: func(v LiveViolation) { got = append(got, v) },
	})

	frame := uint32(1)
	// Legal extremes up to +-16500 must never trigger.
	for _, p := range []int{16202, -16202, 16384, -16384, 16500, -16500} {
		for range 5 {
			c.Add(&Frame{Number: frame, Yaw: 0, Pitch: 16202, RawPitch: p, HasRawPitch: true})
			frame++
		}
	}
	if len(got) != 0 {
		t.Fatalf("legal pitch values triggered violation: %+v", got)
	}

	// 9 impossible wire pitch frames (clamped to 16202 in Pitch, raw > 16500 in RawPitch): not yet.
	for range 9 {
		c.Add(&Frame{Number: frame, Yaw: 0, Pitch: 16202, RawPitch: 17000, HasRawPitch: true})
		frame++
	}
	if len(got) != 0 {
		t.Fatalf("triggered before 10 impossible pitch frames: %+v", got)
	}

	// 10th impossible wire pitch frame (negative direction) triggers Tier A once.
	c.Add(&Frame{Number: frame, Yaw: 0, Pitch: -16202, RawPitch: -18500, HasRawPitch: true})
	frame++
	if len(got) != 1 || got[0].Tier != TierA || got[0].Reason != ReasonImpossiblePitch {
		t.Fatalf("10th impossible pitch frame emitted %+v, want single Tier A %q", got, ReasonImpossiblePitch)
	}

	// Further impossible pitch frames do not spam duplicate Tier A events.
	c.Add(&Frame{Number: frame, Yaw: 0, Pitch: 16202, RawPitch: 25000, HasRawPitch: true})
	if len(got) != 1 {
		t.Fatalf("Tier A impossible_pitch re-emitted: %+v", got)
	}
}

// TestTierCSoftBehavioralAlert verifies that Tier C fires only when all three behavioral signals
// coincide (repeated fire-aligned snap-stops across >= 3 epochs + extreme fire-aligned turns >= 8x
// baseline + low mouse-step share < 0.65), and latches to emit at most once per match.
func TestTierCSoftBehavioralAlert(t *testing.T) {
	runSoftStream := func(mouseStepped bool, baselineSpikes bool) []LiveViolation {
		rng := rand.New(rand.NewSource(99))
		d := NewSpinDetector()
		var got []LiveViolation
		const step = 6.0
		yawF := 0.0
		frame := uint32(1)

		for epoch := range 5 {
			for pos := range spinWindowFrames {
				fire := false
				if epoch < 4 && (pos == 40 || pos == 140) {
					// >25 deg fire-aligned snap...
					yawF += 5461 // 30 deg
					fire = true
				} else if epoch < 4 && (pos == 41 || pos == 141) {
					// ...followed by <=1.5 deg dead-stop while firing.
					fire = true
				} else if baselineSpikes && (pos%25 == 0) {
					// Large non-fire baseline turns erase the 8x fire-to-baseline ratio.
					yawF += 5461
				} else if mouseStepped {
					yawF += float64(rng.Intn(11)-5) * step
				} else {
					// Continuous non-quantized written view drift -> low mouse-step share (< 0.65).
					yawF += (rng.Float64() - 0.5) * 40
				}
				yaw := int(math.Round(yawF)) & 0xFFFF
				if v, ok := d.Add(frame, yaw, 0, 0, fire, false); ok {
					got = append(got, v)
				}
				frame++
			}
		}
		return got
	}

	// All 3 signals present -> triggers Tier C once on epoch 3 and latches for the rest of the match.
	got := runSoftStream(false, false)
	if len(got) != 1 {
		t.Fatalf("soft aimbot emitted %d violations, want 1 (per-match latch): %+v", len(got), got)
	}
	if got[0].Tier != TierC || got[0].Reason != ReasonSoftAim {
		t.Fatalf("unexpected violation: %+v", got[0])
	}

	// Real mouse quantization (>= 0.65 share) suppresses Tier C.
	if gotMouse := runSoftStream(true, false); len(gotMouse) != 0 {
		t.Fatalf("mouse-quantized stream triggered Tier C: %+v", gotMouse)
	}

	// High baseline extreme turns (< 8x fire ratio) suppresses Tier C.
	if gotBase := runSoftStream(false, true); len(gotBase) != 0 {
		t.Fatalf("high-baseline stream triggered Tier C: %+v", gotBase)
	}
}

func BenchmarkSpinDetectorAdd(b *testing.B) {
	d := NewSpinDetector()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		d.Add(uint32(i+1), (i*37)&0xFFFF, (i*11)%4000-2000, (i*11)%4000-2000, i%9 == 0, false)
	}
}

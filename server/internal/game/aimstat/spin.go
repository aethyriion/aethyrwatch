// SPDX-FileCopyrightText: Copyright (C) 2026 OpenWatch Team
// SPDX-License-Identifier: LicenseRef-OpenWatch-Snapshot-1.0

package aimstat

import (
	"fmt"
	"math"
	"math/bits"
)

// Anti-cheat live violation tiers and detector reasons.
const (
	// TierA marks a confirmed blatant violation suitable for immediate enforcement.
	TierA = "A"
	// TierC marks a soft behavioral alert suitable for manual review only (no automatic enforcement).
	TierC = "C"

	ReasonSpinbot         = "spinbot"
	ReasonBlatantPSilent  = "blatant_psilent"
	ReasonImpossiblePitch = "impossible_pitch"
	ReasonSoftAim         = "soft_aim"
)

const (
	degreesPerUnit = 360.0 / 65536.0

	// Sliding 256-frame (~4.2s at 60 Hz) spinbot window thresholds.
	spinWindowFrames = 256
	spinHistorySize  = 6
	spinQualifyMin   = 4
	spinStepUnits    = 8192 // 45 degrees in 65536-per-turn units
	spinBothMin      = 72
	spinAxisMin      = 112
	spinYawBinsMin   = 10 // >= 10/16 yaw bins (22.5 deg each)
	spinPitchBinsMin = 6  // >= 6/16 pitch bins (22.5 deg each, >= 135 deg vertical sweep)
	spinWinTapsMin   = 1
	spinWinFireMin   = 24
	spinTotalTapsMin = 6
	spinTotalFireMin = 96

	// Single-axis yaw spinbot thresholds (active shooting required; spawn-spinning without firing never triggers).
	spinYawOnlyAxisMin      = 160
	spinYawOnlyBinsMin      = 12 // >= 12/16 yaw bins (270+ deg coverage)
	spinYawOnlyWinTapsMin   = 2
	spinYawOnlyWinFireMin   = 32
	spinYawOnlyTotalTapsMin = 8
	spinYawOnlyTotalFireMin = 128

	// Blatant consecutive-frame silent-aim thresholds.
	blatantPSilentDeg   = 45.0
	blatantPSilentCount = 5

	// Impossible raw wire pitch thresholds (> 90.6 deg; clients clamp to +-89 deg = +-16202).
	impossiblePitchLimit = 16500
	impossiblePitchCount = 10

	// Tier C soft behavioral aim thresholds (all three signals must fire together).
	softSnapTurnDeg    = 10.0
	softDeadStopDeg    = 1.5
	softSnapEpochsMin  = 3
	softExtremeTurnDeg = 25.0
	softExtremeRatio   = 8.0
	softExtremeMinHits = 3
	softFireFramesMin  = 10
	softBaseFramesMin  = 60
	softMouseShareMax  = 0.65
	softMouseTurnsMin  = 100

	spinMaxFrameGap   = 2
	spinInactivityGap = 120 // > 2s inactivity resets the active window
)

// LiveViolation describes a live anti-cheat finding raised during play.
type LiveViolation struct {
	Tier   string // TierA ("A") or TierC ("C")
	Reason string // machine-readable detector reason
	Detail string // human-readable evidence summary
}

type spinWindow struct {
	frames      int
	axisY       int
	axisP       int
	both        int
	yawMask     uint16
	pitchMask   uint16
	taps        int
	fire        int
	snapStops   int
	fireExtreme int
}

type spinSummary struct {
	qualifies    bool
	qualifiesYaw bool
	taps         int
	fire         int
}

// SpinDetector inspects a player's per-frame command stream for live blatant and soft aim anomalies.
//
// It tracks:
//   - Tier A spinbot across rolling 256-frame windows: multi-axis >= 45 deg/frame sweeps across yaw
//     and pitch bins while firing, or single-axis yaw >= 45 deg/frame sweeps across >= 12/16 yaw bins
//     while actively firing (spawn-spinning without firing never triggers).
//   - Tier A blatant silent aim (>= 5 small-gap HoldClick violations >= 45 deg off arc).
//   - Tier A impossible raw wire pitch (>= 10 commands with |Pitch| > 16500).
//   - Tier C soft behavioral aim (repeated fire-aligned snap-stops + extreme fire-aligned turns
//     relative to baseline + low mouse-step share), latched at most once per match for manual review.
//
// The zero value is ready for use. It performs no heap allocations on the hot path and is not safe
// for concurrent use.
type SpinDetector struct {
	started     bool
	lastFrame   uint32
	prevYaw     int
	prevPitch   int
	prevFire    bool
	prevScoped  bool
	hasPrevStep bool
	prevStepDeg float64

	cur     spinWindow
	history [spinHistorySize]spinSummary
	histPos int
	histLen int

	// Match-wide counters.
	blatantPSilent    int
	blatantPSilentMax float64
	impossiblePitch   int
	impossibleMax     int
	snapStopEpochs    int
	fireFrames        int
	fireExtreme       int
	baseFrames        int
	baseExtreme       int

	// Small-turn histogram used for mouse-step quantization analysis (shared with Collector).
	turns turns

	// One-shot latches for per-match alert emission.
	emittedSpin    bool
	emittedPSilent bool
	emittedPitch   bool
	emittedSoftAim bool
}

// NewSpinDetector returns a ready-to-use SpinDetector.
func NewSpinDetector() *SpinDetector { return &SpinDetector{} }

// Break resets the active sliding window and frame continuity state.
// Call on death, respawn, hero switch, teleport, pause, or long inactivity (> 120 frames).
func (d *SpinDetector) Break() {
	d.started = false
	d.hasPrevStep = false
	d.prevFire = false
	d.prevScoped = false
	d.cur = spinWindow{}
}

// Add ingests one command frame (effective view yaw/pitch, raw pre-clamp wire pitch, fire button,
// and scoped flag) and returns the highest-priority LiveViolation triggered on this frame, if any.
func (d *SpinDetector) Add(frame uint32, yaw, pitch, rawPitch int, fire, scoped bool) (LiveViolation, bool) {
	var found LiveViolation
	var has bool
	d.addEach(frame, yaw, pitch, rawPitch, fire, scoped, func(v LiveViolation) {
		if !has || (found.Tier != TierA && v.Tier == TierA) {
			found, has = v, true
		}
	})
	return found, has
}

// addEach ingests one command frame and invokes emit (when non-nil) for each violation triggered.
func (d *SpinDetector) addEach(frame uint32, yaw, pitch, rawPitch int, fire, scoped bool, emit func(LiveViolation)) {
	gapSkip := false
	if d.started {
		if frame <= d.lastFrame || frame-d.lastFrame > spinInactivityGap {
			d.Break()
		} else if frame-d.lastFrame > spinMaxFrameGap {
			// Skip the discontinuous gap transition delta while allowing d.cur to keep accumulating.
			gapSkip = true
			d.hasPrevStep = false
			d.prevFire = false
			d.prevScoped = false
		}
	}

	// Impossible raw wire pitch (> 90.6 deg): clients hard-clamp pitch to +-89 deg (+-16202).
	if ap := absInt(rawPitch); ap > impossiblePitchLimit {
		d.impossiblePitch++
		if ap > d.impossibleMax {
			d.impossibleMax = ap
		}
		if !d.emittedPitch && d.impossiblePitch >= impossiblePitchCount {
			d.emittedPitch = true
			if emit != nil {
				emit(LiveViolation{
					Tier:   TierA,
					Reason: ReasonImpossiblePitch,
					Detail: fmt.Sprintf("%d raw wire commands with |pitch|>%d (max %d)",
						d.impossiblePitch, impossiblePitchLimit, d.impossibleMax),
				})
			}
		}
	}

	// Window coverage and firing activity.
	d.cur.frames++
	d.cur.yawMask |= 1 << (uint16(yaw) >> 12)
	d.cur.pitchMask |= 1 << (uint16(pitch) >> 12)
	if fire {
		d.cur.fire++
		if !d.prevFire {
			d.cur.taps++
		}
	}

	if d.started && !gapSkip {
		dy := wrap(yaw - d.prevYaw)
		dp := pitch - d.prevPitch
		ady := absInt(dy)
		adp := absInt(dp)
		if ady >= spinStepUnits {
			d.cur.axisY++
		}
		if adp >= spinStepUnits {
			d.cur.axisP++
		}
		if ady >= spinStepUnits && adp >= spinStepUnits {
			d.cur.both++
		}
		if frame-d.lastFrame == 1 && !scoped && !d.prevScoped {
			d.turns.add(dy)
		}

		// Spherical step size for fire-aligned snap-stop and extreme-turn classification.
		level := math.Abs(math.Cos(float64(pitch) * turn))
		stepDeg := math.Hypot(float64(dy)*degreesPerUnit*level, float64(dp)*degreesPerUnit)
		if d.hasPrevStep {
			aligned := d.prevFire || fire
			if aligned {
				d.fireFrames++
				if d.prevStepDeg > softExtremeTurnDeg {
					d.fireExtreme++
					d.cur.fireExtreme++
				}
				if d.prevStepDeg > softSnapTurnDeg && stepDeg <= softDeadStopDeg {
					d.cur.snapStops++
				}
			} else {
				d.baseFrames++
				if d.prevStepDeg > softExtremeTurnDeg {
					d.baseExtreme++
				}
			}
		}
		d.prevStepDeg = stepDeg
		d.hasPrevStep = true
	}

	d.started = true
	d.lastFrame = frame
	d.prevYaw = yaw
	d.prevPitch = pitch
	d.prevFire = fire
	d.prevScoped = scoped

	if d.cur.frames >= spinWindowFrames {
		d.finishWindow(emit)
	}
}

func (d *SpinDetector) finishWindow(emit func(LiveViolation)) {
	w := d.cur
	d.cur = spinWindow{}

	yawBins := bits.OnesCount16(w.yawMask)
	pitchBins := bits.OnesCount16(w.pitchMask)
	qualifies := w.both >= spinBothMin &&
		min(w.axisY, w.axisP) >= spinAxisMin &&
		yawBins >= spinYawBinsMin &&
		pitchBins >= spinPitchBinsMin &&
		(w.taps >= spinWinTapsMin || w.fire >= spinWinFireMin)
	qualifiesYaw := w.axisY >= spinYawOnlyAxisMin &&
		yawBins >= spinYawOnlyBinsMin &&
		(w.taps >= spinYawOnlyWinTapsMin || w.fire >= spinYawOnlyWinFireMin)

	d.history[d.histPos] = spinSummary{
		qualifies:    qualifies,
		qualifiesYaw: qualifiesYaw,
		taps:         w.taps,
		fire:         w.fire,
	}
	d.histPos = (d.histPos + 1) % spinHistorySize
	if d.histLen < spinHistorySize {
		d.histLen++
	}

	if !d.emittedSpin {
		qualWins, qualTaps, qualFire := 0, 0, 0
		yawWins, yawTaps, yawFire := 0, 0, 0
		for i := range d.histLen {
			h := d.history[i]
			if h.qualifies {
				qualWins++
				qualTaps += h.taps
				qualFire += h.fire
			}
			if h.qualifiesYaw {
				yawWins++
				yawTaps += h.taps
				yawFire += h.fire
			}
		}
		switch {
		case qualWins >= spinQualifyMin && (qualTaps >= spinTotalTapsMin || qualFire >= spinTotalFireMin):
			d.emittedSpin = true
			if emit != nil {
				emit(LiveViolation{
					Tier:   TierA,
					Reason: ReasonSpinbot,
					Detail: fmt.Sprintf("%d/%d windows qualified (taps=%d fire=%d last_both=%d yaw_bins=%d pitch_bins=%d)",
						qualWins, d.histLen, qualTaps, qualFire, w.both, yawBins, pitchBins),
				})
			}
		case yawWins >= spinQualifyMin && (yawTaps >= spinYawOnlyTotalTapsMin || yawFire >= spinYawOnlyTotalFireMin):
			d.emittedSpin = true
			if emit != nil {
				emit(LiveViolation{
					Tier:   TierA,
					Reason: ReasonSpinbot,
					Detail: fmt.Sprintf("%d/%d yaw-spin windows qualified (taps=%d fire=%d last_axis_y=%d yaw_bins=%d)",
						yawWins, d.histLen, yawTaps, yawFire, w.axisY, yawBins),
				})
			}
		}
	}

	if w.snapStops > 0 {
		d.snapStopEpochs++
	}
	if !d.emittedSoftAim &&
		(w.snapStops > 0 || w.fireExtreme > 0) &&
		d.snapStopEpochs >= softSnapEpochsMin &&
		d.fireExtreme >= softExtremeMinHits &&
		d.fireFrames >= softFireFramesMin &&
		d.baseFrames >= softBaseFramesMin &&
		d.turns.n >= softMouseTurnsMin {
		fireRate := float64(d.fireExtreme) / float64(d.fireFrames)
		baseRate := float64(d.baseExtreme+1) / float64(d.baseFrames+1)
		if fireRate >= softExtremeRatio*baseRate {
			_, share := d.turns.steps()
			if share < softMouseShareMax {
				d.emittedSoftAim = true
				if emit != nil {
					emit(LiveViolation{
						Tier:   TierC,
						Reason: ReasonSoftAim,
						Detail: fmt.Sprintf("snap_stop_epochs=%d extreme_fire=%d/%d (%.1fx base) mouse_share=%.2f",
							d.snapStopEpochs, d.fireExtreme, d.fireFrames, fireRate/baseRate, share),
					})
				}
			}
		}
	}
}

// NoteClick records a HoldClick check (degrees off crosshair arc, whether clamped, and command frame gap)
// and returns Tier A blatant_psilent once >= 5 small-gap (frameGap 1..2) violations reach >= 45 degrees.
func (d *SpinDetector) NoteClick(off float64, held bool, frameGap int) (LiveViolation, bool) {
	if !held || frameGap < 1 || frameGap > spinMaxFrameGap || off < blatantPSilentDeg {
		return LiveViolation{}, false
	}
	d.blatantPSilent++
	if off > d.blatantPSilentMax {
		d.blatantPSilentMax = off
	}
	if !d.emittedPSilent && d.blatantPSilent >= blatantPSilentCount {
		d.emittedPSilent = true
		return LiveViolation{
			Tier:   TierA,
			Reason: ReasonBlatantPSilent,
			Detail: fmt.Sprintf("%d clicks (frame gap <=%d) >=%.0fdeg off crosshair (max %.1fdeg)",
				d.blatantPSilent, spinMaxFrameGap, blatantPSilentDeg, d.blatantPSilentMax),
		}, true
	}
	return LiveViolation{}, false
}

// ImpossiblePitchCount returns how many raw wire commands exceeded the wire pitch bound.
func (d *SpinDetector) ImpossiblePitchCount() int { return d.impossiblePitch }

// BlatantPSilentCount returns how many small-gap HoldClick violations reached >= 45 degrees.
func (d *SpinDetector) BlatantPSilentCount() int { return d.blatantPSilent }

// SnapStopEpochs returns how many 256-frame epochs recorded at least one fire-aligned snap-stop.
func (d *SpinDetector) SnapStopEpochs() int { return d.snapStopEpochs }

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

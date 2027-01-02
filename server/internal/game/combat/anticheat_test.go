// SPDX-FileCopyrightText: Copyright (C) 2026 OpenWatch Team
// SPDX-License-Identifier: LicenseRef-OpenWatch-Snapshot-1.0

package combat

import (
	"math"
	"strings"
	"testing"

	"openwatch/internal/game/aimstat"
	"openwatch/internal/game/bots"
	"openwatch/internal/game/clientconst"
	"openwatch/internal/game/commands"
	"openwatch/internal/game/mover"
	"openwatch/internal/game/script/roles"
)

type aimProbePlayer struct {
	*told
	team   int
	feet   Vec
	bodyID uint64
	mv     *mover.Mover
}

func (p *aimProbePlayer) Team() int               { return p.team }
func (p *aimProbePlayer) HasBody() bool           { return true }
func (p *aimProbePlayer) Spawned() bool           { return true }
func (p *aimProbePlayer) HasClient() bool         { return true }
func (p *aimProbePlayer) Crouched() bool          { return false }
func (p *aimProbePlayer) Feet() Vec               { return p.feet }
func (p *aimProbePlayer) BodyGUID() uint64        { return p.bodyID }
func (p *aimProbePlayer) Quanta() int             { return 16000 }
func (p *aimProbePlayer) Pools() [3]float64       { return [3]float64{200, 0, 0} }
func (p *aimProbePlayer) BodyMover() *mover.Mover { return p.mv }

type aimProbeArena struct {
	Arena
	players []Combatant
}

func (a *aimProbeArena) Combatants() []Combatant { return a.players }
func (a *aimProbeArena) Bots() []*bots.Bot       { return nil }
func (a *aimProbeArena) FreeForAll() bool        { return false }
func (a *aimProbeArena) Collision() Collision    { return nil }

func testCombatMover() *mover.Mover {
	ms := mover.NewMovers(nil, mover.Config{Constants: clientconst.Default(), Roles: roles.Default()})
	data := ms.Default()
	data.Eye = 1.55
	return ms.New([3]float64{}, 0, nil, data, 0)
}

// TestCombatCommandClampsClickPitchAndFeedsAimToAimstat verifies that:
// 1. Combat.Command clamps out-of-range ClickPitch to +-89 degrees.
// 2. probeAim inspects command.Aim() (ClickYaw/ClickPitch when HasClick is set) rather than raw
// command.Yaw/Pitch, so silent-aim click shots cannot bypass aimstat PressesOn / PSilent detection.
func TestCombatCommandClampsClickPitchAndFeedsAimToAimstat(t *testing.T) {
	t.Parallel()
	shooter := &aimProbePlayer{told: newTold(0, 0x101), team: 0, feet: Vec{0, 0, 0}, mv: testCombatMover()}
	// Enemy directly at +X (yaw = +90 deg = 16384 units, pitch = 0).
	enemy := &aimProbePlayer{told: newTold(1, 0x102), team: 1, feet: Vec{20, 0, 0}}
	arena := &aimProbeArena{players: []Combatant{shooter, enemy}}
	c := &Combat{
		cfg:    Config{Arena: arena},
		tick:   100,
		vitals: map[uint32]*Vitals{enemy.Body(): NewVitals(enemy.Body(), 200, 0, 0)},
		aimTargets: []Target{{
			Entity: enemy.Body(), Team: enemy.Team(), Player: enemy,
			Feet: enemy.Feet(), Height: 1.8, Radius: 0.45, Eye: 1.6,
		}},
		aimTick: 100,
	}

	// Verify ClampCommand through Combat.clampCommandAim clamps ClickPitch > 89 deg.
	clamped := c.clampCommandAim(shooter, commands.Command{
		Frame: 100, Yaw: 0, Pitch: 25000, HasClick: true, ClickYaw: 16384, ClickPitch: 25000,
	})
	if clamped.Pitch != 16202 || clamped.ClickPitch != 16202 {
		t.Fatalf("clampCommandAim did not clamp Pitch/ClickPitch to 16202 (+89 deg): got Pitch=%d ClickPitch=%d",
			clamped.Pitch, clamped.ClickPitch)
	}

	// Feed a sequence where camera view stays at Yaw=0 (+Z), while HasClick snaps to Yaw=16384 (+X, right on enemy).
	frame := uint32(1000)
	for range 4 {
		// Idle view facing +Z (90 deg away from enemy).
		c.Command(shooter, commands.Command{Frame: frame, Yaw: 0, Pitch: 0, Subframe: commands.NoSubframe})
		frame++
		// Silent-aim click shot facing +X (directly on enemy), camera still at +Z.
		c.Command(shooter, commands.Command{
			Frame: frame, Yaw: 0, Pitch: 0,
			Buttons: commands.Fire | 0x10000, Subframe: 128,
			HasClick: true, ClickYaw: 16384, ClickPitch: 0,
		})
		frame++
		// Release fire back at +Z.
		c.Command(shooter, commands.Command{Frame: frame, Yaw: 0, Pitch: 0, Subframe: commands.NoSubframe})
		frame++
	}

	summaries := c.AimSummaries()
	if len(summaries) != 1 {
		t.Fatalf("got %d aim summaries, want 1", len(summaries))
	}
	s := summaries[0]
	if s.PressesOn != 4 {
		t.Errorf("PressesOn = %d, want 4 (probeAim must inspect command.Aim() so click shots cannot bypass)", s.PressesOn)
	}
	if s.PSilent != 4 {
		t.Errorf("PSilent = %d, want 4", s.PSilent)
	}
	if !s.Review || !strings.Contains(strings.Join(s.Flags, ";"), "psilent:") {
		t.Errorf("expected psilent review flag, got Review=%v Flags=%v", s.Review, s.Flags)
	}
}

func TestClampCommandAimRespectsViewLockAndSteer(t *testing.T) {
	t.Parallel()
	mv := testCombatMover()
	rad := math.Pi / 180
	mv.TrackViewLock(&mover.ViewLock{
		Yaw: 0, YawLow: -10 * rad, YawHigh: 10 * rad, PitchLow: -5 * rad, PitchHigh: 5 * rad,
	}, 49)

	shooter := &aimProbePlayer{told: newTold(0, 0x201), team: 0, mv: mv}
	c := &Combat{}
	got := c.clampCommandAim(shooter, commands.Command{
		Frame: 50, Yaw: 0, Pitch: 0, HasClick: true, ClickYaw: 16384, ClickPitch: 8192,
	})
	if math.Abs(float64(got.ClickYaw))*360.0/65536.0 > 10.1 || math.Abs(float64(got.ClickPitch))*360.0/65536.0 > 5.1 {
		t.Fatalf("ViewLock did not clamp ClickAim through Combat: got (%d, %d)", got.ClickYaw, got.ClickPitch)
	}

	// Bare mover (nil rules) still safely clamps ClickPitch to +-89 degrees.
	bare := &aimProbePlayer{told: newTold(1, 0x202), team: 0, mv: &mover.Mover{}}
	gotBare := c.clampCommandAim(bare, commands.Command{
		Frame: 50, Yaw: 0, Pitch: -30000, HasClick: true, ClickYaw: 0, ClickPitch: -30000,
	})
	if gotBare.ClickPitch != -16202 || gotBare.Pitch != -16202 {
		t.Fatalf("bare mover clamp: got Pitch=%d ClickPitch=%d, want -16202", gotBare.Pitch, gotBare.ClickPitch)
	}
}

func TestCommandRawPreservesImpossiblePitchBeforeClamp(t *testing.T) {
	t.Parallel()
	shooter := &aimProbePlayer{told: newTold(0, 0x301), team: 0, feet: Vec{0, 0, 0}, mv: testCombatMover()}
	arena := &aimProbeArena{players: []Combatant{shooter}}
	var violations []aimstat.LiveViolation
	c := &Combat{
		cfg: Config{
			Arena: arena,
			OnAimViolation: func(_ Combatant, v aimstat.LiveViolation) {
				violations = append(violations, v)
			},
		},
		tick:       100,
		vitals:     map[uint32]*Vitals{},
		aimTargets: []Target{},
		aimTick:    100,
	}

	for frame := uint32(1); frame <= 10; frame++ {
		c.Command(shooter, commands.Command{Frame: frame, Yaw: 0, Pitch: 20000, Subframe: commands.NoSubframe})
	}
	if len(violations) != 1 || violations[0].Tier != aimstat.TierA || violations[0].Reason != aimstat.ReasonImpossiblePitch {
		t.Fatalf("impossible wire pitch violations = %+v, want 1 Tier A %q", violations, aimstat.ReasonImpossiblePitch)
	}
}

func TestSuppressOutgoingBlanksDamageAndRestores(t *testing.T) {
	t.Parallel()
	shooter := &aimProbePlayer{told: newTold(0, 0x401), team: 0, feet: Vec{0, 0, 0}}
	victim := &aimProbePlayer{told: newTold(1, 0x402), team: 1, feet: Vec{10, 0, 0}}
	shooter.told.script, victim.told.script = nil, nil
	suppressed := true
	arena := &aimProbeArena{players: []Combatant{shooter, victim}}
	vVictim := NewVitals(victim.Body(), 200, 0, 0)
	vShooter := NewVitals(shooter.Body(), 200, 0, 0)
	c := &Combat{
		cfg: Config{
			Arena:            arena,
			Movers:           mover.NewMovers(nil, mover.Config{Constants: clientconst.Default(), Roles: roles.Default()}),
			NoMods:           true,
			NoAuras:          true,
			SuppressOutgoing: func(s Combatant) bool { return suppressed && s.Slot() == shooter.Slot() },
		},
		tick: 100,
		vitals: map[uint32]*Vitals{
			victim.Body():  vVictim,
			shooter.Body(): vShooter,
		},
	}
	targetVictim := Target{Entity: victim.Body(), Team: victim.Team(), Player: victim, Feet: victim.Feet(), Height: 1.8, Radius: 0.45, Eye: 1.6}
	targetSelf := Target{Entity: shooter.Body(), Team: shooter.Team(), Player: shooter, Feet: shooter.Feet(), Height: 1.8, Radius: 0.45, Eye: 1.6}

	// While suppressed, outgoing enemy damage is dropped as blanks.
	c.damage(shooter, targetVictim, 50, false, Package{}, 100, false)
	if vVictim.Total() != 200 {
		t.Fatalf("victim health dropped to %.1f while attacker was suppressed, want 200", vVictim.Total())
	}

	// Self-damage is not suppressed.
	c.damage(shooter, targetSelf, 25, false, Package{}, 100, false)
	if vShooter.Total() != 175 {
		t.Fatalf("self-damage was unexpectedly suppressed: health=%.1f, want 175", vShooter.Total())
	}

	// Once suppression expires, outgoing damage applies normally again.
	suppressed = false
	c.damage(shooter, targetVictim, 50, false, Package{}, 101, false)
	if vVictim.Total() != 150 {
		t.Fatalf("victim health after suppression cleared = %.1f, want 150", vVictim.Total())
	}
}

// TestSecondaryFireTapsCaughtWhileHeldSecondaryIgnored verifies that rapid secondary-fire taps
// (e.g. Genji/Roadhog/Torb/Zarya/Mei/Zen/Echo right-click attacks) feed Fire into aimstat so
// secondary-only spinbots cannot evade detection, while continuously held secondary abilities
// (e.g. Reinhardt shield, Mercy beam, D.Va matrix) are ignored after the initial press.
func TestSecondaryFireTapsCaughtWhileHeldSecondaryIgnored(t *testing.T) {
	t.Parallel()

	run := func(t *testing.T, heldContinuously bool) []aimstat.LiveViolation {
		t.Helper()
		shooter := &aimProbePlayer{told: newTold(0, 0x501), team: 0, feet: Vec{0, 0, 0}, mv: testCombatMover()}
		arena := &aimProbeArena{players: []Combatant{shooter}}
		var violations []aimstat.LiveViolation
		c := &Combat{
			cfg: Config{
				Arena: arena,
				OnAimViolation: func(_ Combatant, v aimstat.LiveViolation) {
					violations = append(violations, v)
				},
			},
			tick:       100,
			vitals:     map[uint32]*Vitals{},
			aimTargets: []Target{},
			aimTick:    100,
		}
		yaw := 0
		for frame := uint32(1); frame <= 1200; frame++ {
			yaw = (yaw + 11000) & 0xFFFF // ~60.4 deg/frame across all 16 yaw bins
			buttons := 0
			if heldContinuously {
				buttons = commands.Secondary
			} else if pos := int((frame - 1) % 256); pos == 20 || pos == 120 || pos == 200 {
				// 3 distinct rising-edge secondary-fire taps per 256-frame window.
				buttons = commands.Secondary
			}
			c.Command(shooter, commands.Command{
				Frame: frame, Yaw: yaw, Pitch: 0, Buttons: buttons, Subframe: commands.NoSubframe,
			})
		}
		return violations
	}

	t.Run("repeated secondary-fire taps trigger Tier A spinbot", func(t *testing.T) {
		got := run(t, false)
		if len(got) != 1 || got[0].Tier != aimstat.TierA || got[0].Reason != aimstat.ReasonSpinbot {
			t.Fatalf("secondary-fire tap spinbot violations = %+v, want 1 Tier A %q", got, aimstat.ReasonSpinbot)
		}
	})

	t.Run("continuously held secondary button never triggers spinbot", func(t *testing.T) {
		got := run(t, true)
		if len(got) != 0 {
			t.Fatalf("continuously held secondary while spinning triggered %+v, want none", got)
		}
	})
}

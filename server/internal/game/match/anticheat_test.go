// SPDX-FileCopyrightText: Copyright (C) 2026 OpenWatch Team
// SPDX-License-Identifier: LicenseRef-OpenWatch-Snapshot-1.0

package match

import (
	"math"
	"math/rand"
	"testing"
	"time"

	"openwatch/internal/catalog"
	"openwatch/internal/game/aimstat"
	"openwatch/internal/game/combat"
	"openwatch/internal/game/commands"
	"openwatch/internal/game/guidname"
	"openwatch/internal/game/heroptions"
	"openwatch/internal/game/script/nodes"
	"openwatch/internal/game/server"
	"openwatch/internal/gamehost"
	"openwatch/internal/jamcodec"
)

func TestAntiCheatPauseAFKPerCallClampAndCumulativeBudget(t *testing.T) {
	t.Parallel()
	settings := nodes.AFKSettings{EnableAFK: true, InActiveCombat: true, HasIdleTimeout: true, IdleTimeout: 45}

	t.Run("per-call duration clamped to 30s", func(t *testing.T) {
		m, p, _ := afkTracker(settings, 1)
		m.stepAFKAt(0)
		// Malicious single huge PauseAFK(500s) must clamp to 30s.
		m.PauseAFK(p, 500)
		for at := 1.0; at <= 70; at++ {
			m.stepAFKAt(at)
		}
		if p.afk.booted {
			t.Fatalf("player booted too early at 70s (30s pause + 40s idle < 45s)")
		}
		for at := 71.0; at <= 76; at++ {
			m.stepAFKAt(at)
		}
		if !p.afk.booted {
			t.Fatalf("player with single PauseAFK(500) was not booted by 76s; used=%.1f until=%.1f",
				m.afkClientPauseUsed(p), p.afk.clientPauseUntil)
		}
	})

	t.Run("spamming 21627 cannot bypass AFK past 90s cumulative budget", func(t *testing.T) {
		m, p, _ := afkTracker(settings, 1)
		m.stepAFKAt(0)
		// Spam PauseAFK(20) every 15s indefinitely.
		for at := 1.0; at <= 150; at++ {
			if int(at)%15 == 1 {
				m.PauseAFK(p, 20)
			}
			m.stepAFKAt(at)
			if at == 89 && p.afk.booted {
				t.Fatalf("legitimate pause booted before 90s budget elapsed at t=%.0f", at)
			}
		}
		if !p.afk.booted {
			t.Fatalf("spamming PauseAFK(20) bypassed AFK for 150s; used=%.1f lastIdle=%.1f",
				m.afkClientPauseUsed(p), p.afk.lastIdle)
		}
		if used := m.afkClientPauseUsed(p); used < afkPauseBudgetSecs-0.01 || used > afkPauseBudgetSecs+0.01 {
			t.Fatalf("cumulative pause credit used = %.2f, want %.2f", used, afkPauseBudgetSecs)
		}
	})

	t.Run("mode pause does not burn client budget and rejoin keeps used budget", func(t *testing.T) {
		m, p, _ := afkTracker(settings, 1)
		m.phase = combat.PhaseAssemble // modePaused = true
		m.stepAFKAt(0)
		m.PauseAFK(p, 30)
		for at := 1.0; at <= 30; at++ {
			m.stepAFKAt(at)
		}
		if used := m.afkClientPauseUsed(p); used != 0 {
			t.Fatalf("modePaused consumed %.2f s of client pause budget, want 0", used)
		}
		// Now play and burn the full 90s budget.
		m.phase = combat.PhasePlaying
		for at := 31.0; at <= 135; at++ {
			if int(at)%10 == 1 {
				m.PauseAFK(p, 15)
			}
			m.stepAFKAt(at)
		}
		if used := m.afkClientPauseUsed(p); used < afkPauseBudgetSecs-0.01 {
			t.Fatalf("expected budget exhausted, got %.2f", used)
		}
		// A rejoined Player with the same account inherits the exhausted budget.
		rejoined := &Player{m: m, name: "Rejoined", account: p.account, spawned: true, out: &testBox{}}
		m.players = append(m.players, rejoined)
		m.PauseAFK(rejoined, 30)
		if rejoined.afk.clientPauseUntil != 0 {
			t.Fatalf("rejoined player got fresh PauseAFK credit until %.1f", rejoined.afk.clientPauseUntil)
		}
	})
}

func TestAntiCheatChangeSettingRateLimitAndKeyCap(t *testing.T) {
	t.Parallel()
	m := &Match{deps: &Deps{Log: quiet{}}}
	p := &Player{m: m, name: "SettingsSpammer", account: 10}
	m.players = []*Player{p}

	// Burst of 64 distinct keys at t=0 must all succeed (zero FP on initial join sync).
	for i := range settingBurst {
		m.ChangeSetting(p, jamcodec.Message{"+0x80": uint32(1000 + i), "+0x78": uint64(i + 1)})
	}
	if len(p.settings) != settingBurst {
		t.Fatalf("initial burst stored %d keys, want %d", len(p.settings), settingBurst)
	}

	// Next call at same timestamp must be rate-limited.
	m.ChangeSetting(p, jamcodec.Message{"+0x80": uint32(9999), "+0x78": uint64(42)})
	if _, ok := p.settings[9999]; ok {
		t.Fatal("65th ChangeSetting at t=0 bypassed rate limit")
	}

	// Advance time to refill and fill up to maxSavedSettings (256) unique keys.
	key := uint32(2000)
	for len(p.settings) < maxSavedSettings {
		m.now += 1.0 // refills 20 tokens
		for range 20 {
			if len(p.settings) >= maxSavedSettings {
				break
			}
			m.ChangeSetting(p, jamcodec.Message{"+0x80": key, "+0x78": uint64(1)})
			key++
		}
	}
	if len(p.settings) != maxSavedSettings {
		t.Fatalf("stored %d keys, want %d", len(p.settings), maxSavedSettings)
	}

	// Adding a brand-new key past maxSavedSettings must be rejected.
	m.now += 5.0
	m.ChangeSetting(p, jamcodec.Message{"+0x80": uint32(999999), "+0x78": uint64(7)})
	if _, ok := p.settings[999999]; ok {
		t.Fatalf("new setting key past cap %d was accepted", maxSavedSettings)
	}

	// Updating an existing key at the cap must still succeed.
	m.ChangeSetting(p, jamcodec.Message{"+0x80": uint32(1000), "+0x78": uint64(777)})
	if p.settings[1000] != 777 {
		t.Fatalf("updating existing setting at cap failed: got %d, want 777", p.settings[1000])
	}
}

func TestAntiCheatHeroOptionsRateLimitAndEntryCap(t *testing.T) {
	t.Parallel()
	table := &heroptions.Table{Heroes: map[uint64]map[int]heroptions.Option{0: {10: {}}}}
	m := &Match{deps: &Deps{Log: quiet{}, HeroOptions: table}}
	p := &Player{m: m, name: "OptionsSpammer", account: 20}
	m.players = []*Player{p}

	// 1. Entry cap: a single 21604 payload with 300 entries must be bounded to maxHeroOptions (128).
	items := make([]any, 300)
	for i := range items {
		hero := uint64(1 + i/50)
		if table.Heroes[hero] == nil {
			table.Heroes[hero] = map[int]heroptions.Option{}
		}
		table.Heroes[hero][100+i] = heroptions.Option{}
		items[i] = jamcodec.Message{
			"+0x0":  uint64(1 + i/50),
			"+0x8":  uint64(100 + i),
			"+0x10": uint64(1),
		}
	}
	m.HeroOptions(p, jamcodec.Message{"+0x90": true, "+0x91": true, "+0x78": items})
	if got := p.heroOptions.count(); got != maxHeroOptions {
		t.Fatalf("hero options stored %d entries, want cap %d", got, maxHeroOptions)
	}

	// 2. Rate limit: remaining 31 burst calls at t=0 succeed, 33rd is dropped.
	for i := 1; i < heroOptionsBurst; i++ {
		m.HeroOptions(p, jamcodec.Message{"+0x90": true, "+0x91": true, "+0x78": []any{
			jamcodec.Message{"+0x0": uint64(0), "+0x8": uint64(10), "+0x10": uint64(i)},
		}})
	}
	if p.heroOptions[0][10] != uint64(heroOptionsBurst-1) {
		t.Fatalf("burst HeroOptions did not apply: got %d", p.heroOptions[0][10])
	}
	m.HeroOptions(p, jamcodec.Message{"+0x90": true, "+0x91": true, "+0x78": []any{
		jamcodec.Message{"+0x0": uint64(0), "+0x8": uint64(10), "+0x10": uint64(9999)},
	}})
	if p.heroOptions[0][10] == 9999 {
		t.Fatal("HeroOptions past burst at t=0 bypassed rate limit")
	}

	// Advancing by 0.25s refills >1 token at 5/sec -> next update succeeds.
	m.now += 0.25
	m.HeroOptions(p, jamcodec.Message{"+0x90": true, "+0x91": true, "+0x78": []any{
		jamcodec.Message{"+0x0": uint64(0), "+0x8": uint64(10), "+0x10": uint64(9999)},
	}})
	if p.heroOptions[0][10] != 9999 {
		t.Fatal("HeroOptions did not recover after token refill")
	}

	// 3. A multi-message list whose middle chunk is rate-limited must be discarded, not partially applied.
	m.now += 0.25
	m.HeroOptions(p, jamcodec.Message{"+0x90": true, "+0x91": false, "+0x78": []any{
		jamcodec.Message{"+0x0": uint64(0), "+0x8": uint64(10), "+0x10": uint64(7777)},
	}})
	// Second message arrives at the same timestamp with 0 tokens left -> dropped and clears nextOptions.
	m.HeroOptions(p, jamcodec.Message{"+0x90": false, "+0x91": false, "+0x78": []any{
		jamcodec.Message{"+0x0": uint64(0), "+0x8": uint64(10), "+0x10": uint64(8888)},
	}})
	m.now += 1.0
	m.HeroOptions(p, jamcodec.Message{"+0x90": false, "+0x91": true, "+0x78": []any{
		jamcodec.Message{"+0x0": uint64(0), "+0x8": uint64(10), "+0x10": uint64(6666)},
	}})
	if p.heroOptions[0][10] != 9999 {
		t.Fatalf("partial hero options list was applied after dropped chunk: got %d, want 9999", p.heroOptions[0][10])
	}
}

func TestAntiCheatSaveCameraRateLimitDedupeAndCap(t *testing.T) {
	t.Parallel()
	m := &Match{
		deps: &Deps{Log: quiet{}},
		maps: catalog.GameMap{MapGUID: guidname.MapKingsRow},
	}
	makeSpec := func(account uint64, name string) *Player {
		cmd := commands.Command{Frame: 100, Yaw: 1000, Pitch: 200}
		p := &Player{
			m:           m,
			identity:    identity{account: account, name: name},
			team:        gamehost.SpectatorTeam,
			cameraKnown: true,
			cameraAt:    [3]float64{1, 2, 3},
			lastCommand: &cmd,
			out:         &testBox{},
		}
		m.players = append(m.players, p)
		return p
	}
	spec := makeSpec(101, "Spec1")

	// Burst of 10 saves on the same index deduplicates into a single pending camera save.
	for i := range saveCameraBurst {
		spec.cameraAt = [3]float64{float64(i), 2, 3}
		m.SaveCamera(spec, jamcodec.Message{"+0x78": uint64(2), "+0x7c": float64(50 + i)})
	}
	if len(m.cameraSaves) != 1 {
		t.Fatalf("duplicate saves for same (account, index) produced %d entries, want 1", len(m.cameraSaves))
	}
	if m.cameraSaves[0].Camera.FOV != float64(50+saveCameraBurst-1) {
		t.Fatalf("deduplicated save did not keep latest FOV: got %v", m.cameraSaves[0].Camera.FOV)
	}

	// 11th save at same timestamp must be rate-limited.
	m.SaveCamera(spec, jamcodec.Message{"+0x78": uint64(3), "+0x7c": 70.0})
	if len(m.cameraSaves) != 1 {
		t.Fatalf("11th SaveCamera at t=0 bypassed rate limit: cameraSaves=%d", len(m.cameraSaves))
	}

	// Across many spectators saving all 10 bookmark indices, pending cameraSaves caps at maxCameraSaves (64).
	for acct := uint64(200); acct < 210; acct++ {
		sp := makeSpec(acct, "SpecN")
		for idx := 0; idx <= maxBookmark; idx++ {
			m.SaveCamera(sp, jamcodec.Message{"+0x78": uint64(idx), "+0x7c": 70.0})
		}
	}
	saves := m.TakeCameraSaves()
	if len(saves) != maxCameraSaves {
		t.Fatalf("pending camera saves = %d, want cap %d", len(saves), maxCameraSaves)
	}
}

func TestAntiCheatGameMessageFallbackRateLimit(t *testing.T) {
	t.Parallel()
	m := &Match{deps: &Deps{Log: quiet{}}}
	p := &Player{m: m, identity: identity{account: 30, name: "MsgFlood"}, entity: 0xA0000100}
	m.players = []*Player{p}

	// Flood an unhandled/unlisted 21616 game message ID.
	msg := jamcodec.Message{
		"+0x78": jamcodec.Message{"+0x0": uint64(p.entity)},
		"+0x80": []byte{},
		"+0xA8": uint64(0x0240000000009999),
		"+0xB0": uint64(0),
	}
	for range gameMessageBurst + 50 {
		m.GameMessage(p, msg, 10.0)
	}
	if p.refused.total != gameMessageBurst {
		t.Fatalf("unhandled GameMessage reached refusedReason %d times at t=10s, want burst cap %d",
			p.refused.total, gameMessageBurst)
	}

	// After 1 second at 30/sec refill, 30 more messages pass (total = burst + 30).
	for range 40 {
		m.GameMessage(p, msg, 11.0)
	}
	if p.refused.total != gameMessageBurst+30 {
		t.Fatalf("after 1s refill refused.total = %d, want %d", p.refused.total, gameMessageBurst+30)
	}
	var _ server.Player = p
}

// TestAntiCheatHoldClickNeutralizesAndDetectsPSilent verifies the HoldClick -> aimstat ordering fix:
// raw >= 45 deg silent-aim clicks are neutralized in gameplay by HoldClick while aimstat still sees
// the raw pre-clamp click angles (incrementing PSilent) and triggers Tier A blatant_psilent after 5
// consecutive-frame hits in PvP (and records stats without firing callbacks in Practice Range / Custom).
func TestAntiCheatHoldClickNeutralizesAndDetectsPSilent(t *testing.T) {
	type alert struct {
		account uint32
		tier    string
		reason  string
		detail  string
	}
	runMode := func(t *testing.T, modeGUID uint64, custom bool) ([]alert, aimstat.Summary) {
		t.Helper()
		var alerts []alert
		s := newSceneTuned(t, [2]int{1, 1}, func(d *Deps) {
			d.OnAntiCheat = func(accountID uint32, tier, reason, detail string) {
				alerts = append(alerts, alert{accountID, tier, reason, detail})
			}
		}, sceneHero{"SilentCheater", strikeHero, 0})
		s.a.m.maps.ModeGUID = modeGUID
		s.a.m.custom.On = custom
		p := s.order[0]
		frame := uint32(s.a.tick + 1)
		send := func(cmd commands.Command) {
			cmd.Frame = frame
			p.TakeCommands([]commands.Command{cmd})
			frame++
			s.a.step()
		}
		// 5 consecutive-frame silent-aim hits ~55 deg (10000 units) off crosshair yaw=1000.
		for i := range 5 {
			send(commands.Command{Yaw: 1000, Pitch: 0, Subframe: commands.NoSubframe})
			send(commands.Command{
				Yaw: 1000, Pitch: 0,
				Buttons: commands.Fire | 0x10000, Subframe: 128,
				HasClick: true, ClickYaw: 11000, ClickPitch: 0,
			})
			if got := p.lastCommand.ClickYaw; got != 1000 {
				t.Fatalf("hit %d: HoldClick did not neutralize gameplay ClickYaw: got %d, want 1000", i+1, got)
			}
			if i < 4 && len(alerts) != 0 {
				t.Fatalf("hit %d: Tier A triggered early before 5th hit: %+v", i+1, alerts)
			}
		}
		all := s.a.m.combat.AimSummaries()
		if len(all) != 1 {
			t.Fatalf("got %d aim summaries, want 1", len(all))
		}
		return alerts, all[0]
	}

	t.Run("PvP neutralizes click, counts psilent, and triggers Tier A on 5th hit", func(t *testing.T) {
		alerts, sum := runMode(t, guidname.ModeControl, false)
		if sum.PSilent != 5 {
			t.Fatalf("PSilent = %d, want 5 (HoldClick must not blind aimstat)", sum.PSilent)
		}
		if sum.OffWay != 5 || sum.Clicks != 5 {
			t.Fatalf("OffWay=%d Clicks=%d, want 5/5", sum.OffWay, sum.Clicks)
		}
		if len(alerts) != 1 || alerts[0].account != 1 || alerts[0].tier != aimstat.TierA || alerts[0].reason != aimstat.ReasonBlatantPSilent {
			t.Fatalf("PvP alerts = %+v, want 1 Tier A %q for account 1", alerts, aimstat.ReasonBlatantPSilent)
		}
	})

	t.Run("Practice Range records stats without live enforcement callback", func(t *testing.T) {
		alerts, sum := runMode(t, guidname.ModePracticeRange, false)
		if sum.PSilent != 5 || sum.OffWay != 5 {
			t.Fatalf("Practice Range stats not recorded: PSilent=%d OffWay=%d", sum.PSilent, sum.OffWay)
		}
		if len(alerts) != 0 {
			t.Fatalf("Practice Range fired live enforcement callback: %+v", alerts)
		}
	})

	t.Run("Custom Game records stats without live enforcement callback", func(t *testing.T) {
		alerts, sum := runMode(t, guidname.ModeControl, true)
		if sum.PSilent != 5 || sum.OffWay != 5 {
			t.Fatalf("Custom Game stats not recorded: PSilent=%d OffWay=%d", sum.PSilent, sum.OffWay)
		}
		if len(alerts) != 0 {
			t.Fatalf("Custom Game fired live enforcement callback: %+v", alerts)
		}
	})
}

// TestAntiCheatImpossibleWirePitchInMatch verifies that raw wire pitch > 16500 triggers Tier A
// after 10 frames in a PvP match even though ClampCommand clamps Pitch to +-89 deg before combat.
func TestAntiCheatImpossibleWirePitchInMatch(t *testing.T) {
	var tier, reason string
	var account uint32
	count := 0
	s := newSceneTuned(t, [2]int{1, 1}, func(d *Deps) {
		d.OnAntiCheat = func(accountID uint32, tr, rsn, _ string) {
			account, tier, reason = accountID, tr, rsn
			count++
		}
	}, sceneHero{"PitchCheater", strikeHero, 0})
	s.a.m.maps.ModeGUID = guidname.ModeControl
	p := s.order[0]

	frame := uint32(s.a.tick + 1)
	for i := range 10 {
		p.TakeCommands([]commands.Command{{Frame: frame, Yaw: 0, Pitch: 17500, Subframe: commands.NoSubframe}})
		frame++
		s.a.step()
		if i < 9 && count != 0 {
			t.Fatalf("impossible_pitch triggered early on frame %d", i+1)
		}
	}
	if count != 1 || account != 1 || tier != aimstat.TierA || reason != aimstat.ReasonImpossiblePitch {
		t.Fatalf("got count=%d account=%d tier=%q reason=%q, want 1 / 1 / A / %q",
			count, account, tier, reason, aimstat.ReasonImpossiblePitch)
	}
}

// TestAntiCheatSuppressPlayerBlanksDamageAndRestores verifies that SuppressPlayer causes an
// attacker's outgoing shots against another player to deal zero damage for its duration,
// without breaking match state, and restores normal damage once the suppression expires.
func TestAntiCheatSuppressPlayerBlanksDamageAndRestores(t *testing.T) {
	a, shooter, victim := soldierFacing(t, [3]float64{0, 0, 10}, nil)
	hp := func() float64 { return a.m.combat.Vitals(victim.body).Total() }

	// Baseline: attacker deals damage before suppression.
	before := hp()
	a.aimed(shooter, commands.Fire, 0, 10)
	afterBaseline := hp()
	if !(afterBaseline < before) {
		t.Fatalf("baseline shot did not hurt victim: before=%.1f after=%.1f", before, afterBaseline)
	}

	// Engage 5s suppression: outgoing shots become blanks.
	acct := uint32(shooter.Account())
	a.m.SuppressPlayer(acct, 5*time.Second)
	if !a.m.IsSuppressed(acct) {
		t.Fatal("IsSuppressed = false immediately after SuppressPlayer")
	}
	a.aimed(shooter, commands.Fire, 0, 15)
	if got := hp(); got != afterBaseline {
		t.Fatalf("suppressed attacker still dealt damage: hp=%.1f, want %.1f", got, afterBaseline)
	}

	// Advance match clock past the 5s window: suppression expires automatically.
	a.run(5.2)
	if a.m.IsSuppressed(acct) {
		t.Fatal("IsSuppressed still true after 5.2s elapsed")
	}

	// After expiry, outgoing damage works normally again.
	hpBeforeRestore := hp()
	a.aimed(shooter, commands.Fire, 0, 10)
	if got := hp(); !(got < hpBeforeRestore) {
		t.Fatalf("damage did not restore after suppression expired: before=%.1f after=%.1f", hpBeforeRestore, got)
	}
}

// TestAntiCheatTierCAlertsOnceWithoutSuppressionAndTierASuppresses verifies that:
//  1. Tier C soft_aim alerts OnAntiCheat at most ONCE per match in PvP and NEVER engages outgoing
//     damage suppression (manual review only; zero silent damage blanking on legit players).
//  2. Tier A alerts immediately engage 5s outgoing damage suppression in PvP and expire cleanly.
func TestAntiCheatTierCAlertsOnceWithoutSuppressionAndTierASuppresses(t *testing.T) {
	t.Run("Tier C emits once per match and does not suppress outgoing damage", func(t *testing.T) {
		var tier, reason string
		count := 0
		s := newSceneTuned(t, [2]int{1, 1}, func(d *Deps) {
			d.OnAntiCheat = func(_ uint32, tr, rsn, _ string) {
				tier, reason = tr, rsn
				count++
			}
		}, sceneHero{"SoftCheater", strikeHero, 0})
		s.a.m.maps.ModeGUID = guidname.ModeControl
		p := s.order[0]
		acct := uint32(p.Account())

		rng := rand.New(rand.NewSource(7))
		frame := uint32(s.a.tick + 1)
		yawF := 0.0
		// Run 5 epochs (all with snap-stops): Tier C must emit on epoch 3 and stay latched on epochs 4..5.
		for range 5 {
			for pos := range 256 {
				buttons := 0
				if pos == 40 || pos == 140 {
					yawF += 5461 // 30 deg snap
					buttons = commands.Fire
				} else if pos == 41 || pos == 141 {
					buttons = commands.Fire // dead-stop
				} else {
					yawF += (rng.Float64() - 0.5) * 40
				}
				yaw := int(math.Round(yawF)) & 0xFFFF
				p.TakeCommands([]commands.Command{{Frame: frame, Yaw: yaw, Pitch: 0, Buttons: buttons, Subframe: commands.NoSubframe}})
				frame++
				s.a.step()
			}
		}

		if count != 1 || tier != aimstat.TierC || reason != aimstat.ReasonSoftAim {
			t.Fatalf("Tier C soft_aim alerts = count:%d tier:%q reason:%q, want 1 / C / %q",
				count, tier, reason, aimstat.ReasonSoftAim)
		}
		if s.a.m.IsSuppressed(acct) {
			t.Fatal("Tier C alert unexpectedly engaged outgoing damage suppression (must be manual-review-only)")
		}
	})

	t.Run("Tier A immediately suppresses outgoing damage in PvP", func(t *testing.T) {
		var tier, reason string
		count := 0
		a, shooter, victim := soldierFacing(t, [3]float64{0, 0, 10}, nil)
		a.m.maps.ModeGUID = guidname.ModeControl
		a.m.OnAntiCheat = func(_ uint32, tr, rsn, _ string) {
			tier, reason = tr, rsn
			count++
		}
		acct := uint32(shooter.Account())
		hp := func() float64 { return a.m.combat.Vitals(victim.body).Total() }

		// Trigger Tier A impossible_pitch via 10 out-of-range wire pitch commands.
		frame := uint32(a.tick + 1)
		if shooter.lastCommand != nil && shooter.lastCommand.Frame >= frame {
			frame = shooter.lastCommand.Frame + 1
		}
		for range 10 {
			shooter.TakeCommands([]commands.Command{{Frame: frame, Yaw: 0, Pitch: 17500, Subframe: commands.NoSubframe}})
			frame++
			a.step()
		}

		if count != 1 || tier != aimstat.TierA || reason != aimstat.ReasonImpossiblePitch {
			t.Fatalf("Tier A alerts = count:%d tier:%q reason:%q, want 1 / A / %q",
				count, tier, reason, aimstat.ReasonImpossiblePitch)
		}
		if !a.m.IsSuppressed(acct) {
			t.Fatal("Tier A alert did not immediately engage outgoing damage suppression")
		}
		hpBefore := hp()
		a.aimed(shooter, commands.Fire, 0, 10)
		if got := hp(); got != hpBefore {
			t.Fatalf("Tier A suppressed attacker dealt damage: hp=%.1f, want %.1f", got, hpBefore)
		}
		a.run(5.2)
		if a.m.IsSuppressed(acct) {
			t.Fatal("Tier A suppression did not expire after 5s")
		}
	})
}

// TestAntiCheatBreakPlayerAimClearsHoldClickBaselinePreventingFalsePSilent verifies that forced
// facing resets (breakPlayerAim / breakAllAim) invalidate the HoldClick baseline without nil-ing
// p.lastCommand, so an immediate post-snap click does not compare against stale pre-snap angles
// and falsely trigger HoldClick or blatant_psilent.
func TestAntiCheatBreakPlayerAimClearsHoldClickBaselinePreventingFalsePSilent(t *testing.T) {
	alerts := 0
	s := newSceneTuned(t, [2]int{1, 1}, func(d *Deps) {
		d.OnAntiCheat = func(_ uint32, _, _, _ string) { alerts++ }
	}, sceneHero{"Teleported", strikeHero, 0})
	s.a.m.maps.ModeGUID = guidname.ModeControl
	p := s.order[0]
	frame := uint32(s.a.tick + 1)

	for i := range 6 {
		// Pre-snap command facing yaw=0.
		p.TakeCommands([]commands.Command{{Frame: frame, Yaw: 0, Pitch: 0, Subframe: commands.NoSubframe}})
		frame++
		s.a.step()
		if p.lastCommand == nil {
			t.Fatalf("cycle %d: lastCommand was nil after normal command", i+1)
		}

		// Forced facing / teleport / respawn reset invalidates the HoldClick baseline while keeping lastCommand readable.
		s.a.m.breakPlayerAim(p)
		if !s.a.m.clickBroken[p] {
			t.Fatalf("cycle %d: breakPlayerAim did not invalidate HoldClick baseline", i+1)
		}
		if p.lastCommand == nil {
			t.Fatalf("cycle %d: breakPlayerAim nil'd p.lastCommand (breaks frame callers)", i+1)
		}

		// Immediate next-frame click at yaw=16384 (90 deg away from stale pre-snap yaw=0).
		p.TakeCommands([]commands.Command{{
			Frame: frame, Yaw: 0, Pitch: 0,
			Buttons: commands.Fire | 0x10000, Subframe: 128,
			HasClick: true, ClickYaw: 16384, ClickPitch: 0,
		}})
		frame++
		s.a.step()
		if got := p.lastCommand.ClickYaw; got != 16384 {
			t.Fatalf("cycle %d: post-break click was falsely clamped by stale lastCommand: got %d, want 16384", i+1, got)
		}
	}

	if alerts != 0 {
		t.Fatalf("post-break clicks falsely triggered %d OnAntiCheat alerts, want 0", alerts)
	}
	all := s.a.m.combat.AimSummaries()
	if len(all) != 1 {
		t.Fatalf("got %d aim summaries, want 1", len(all))
	}
	if all[0].OffWay != 0 || all[0].Clicks != 0 {
		t.Fatalf("post-break clicks counted against stale lastCommand: OffWay=%d Clicks=%d, want 0/0",
			all[0].OffWay, all[0].Clicks)
	}

	// Once a post-break command re-establishes continuity, a subsequent off-crosshair click is still clamped.
	p.TakeCommands([]commands.Command{{
		Frame: frame, Yaw: 0, Pitch: 0,
		Buttons: commands.Fire | 0x10000, Subframe: 128,
		HasClick: true, ClickYaw: 16384, ClickPitch: 0,
	}})
	s.a.step()
	if got := p.lastCommand.ClickYaw; got != 0 {
		t.Fatalf("normal click after continuity resumed was not clamped: got %d, want 0", got)
	}

	// breakAllAim invalidates HoldClick baselines for all players.
	s.a.m.breakAllAim()
	if !s.a.m.clickBroken[p] {
		t.Fatal("breakAllAim did not invalidate HoldClick baseline")
	}
}

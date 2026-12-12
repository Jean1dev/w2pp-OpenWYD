package level

import "testing"

// TestPartyExpReward pins issue #489: each member's share of a general-field
// kill is rated at the member's own level and tier, but capped by the killer's
// GetExpApply (eMob, MobKilled.cpp:405,1360) and boosted by the killer's item
// bonus (:1362). Values are hand-derived; Kefra live, no newbie event.
func TestPartyExpReward(t *testing.T) {
	ev := ExpEvents{KefraLive: true}
	tests := []struct {
		name        string
		mobExp      int64
		memberLevel int32
		mobLevel    int32
		classMaster uint8
		killerCap   int64
		killerBonus int32
		want        int64
	}{
		// isExp 295 → 450*295/33=4022 → ×0.6=2413 → killer cap 194 → −15% = 165.
		// Alone, the same member would be capped at its own 295 (→ 251).
		{name: "low member held to killer cap", mobExp: 295, memberLevel: 3, mobLevel: 3, classMaster: classMortal, killerCap: 194, want: 165},
		// 194 + 20% = 232 → −15% = 198.
		{name: "killer item bonus applies", mobExp: 295, memberLevel: 3, mobLevel: 3, classMaster: classMortal, killerCap: 194, killerBonus: 20, want: 198},
		// Arch rates on half the mob EXP (GetExpApply ×0.50, issue #531): isExp
		// 50000 → 450*50000/280=80357 → ÷0.85f=94537 → ×0.6=56722
		// (cap does not bind) → −15% = 48214.
		{name: "arch member uses arch divisors", mobExp: 100_000, memberLevel: 250, mobLevel: 250, classMaster: classArch, killerCap: 1_000_000, want: 48214},
		{name: "zero killer cap pays nothing", mobExp: 295, memberLevel: 3, mobLevel: 3, classMaster: classMortal, killerCap: 0, want: 0},
		// ExpApply level-gap penalty zeroes the member's own isExp.
		{name: "overleveled member gets nothing", mobExp: 1000, memberLevel: 100, mobLevel: 30, classMaster: classMortal, killerCap: 1000, want: 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := PartyExpReward(tt.mobExp, tt.memberLevel, tt.mobLevel, tt.classMaster, tt.killerCap, tt.killerBonus, ev)
			if got != tt.want {
				t.Errorf("PartyExpReward = %d, want %d", got, tt.want)
			}
		})
	}
	if got := SoloExpReward(295, 3, 3, classMortal, 0, ev); got != 251 {
		t.Errorf("SoloExpReward(member alone) = %d, want 251", got)
	}
}

// TestKillerExpCap: the cap is the killer's GetExpApply value — 295 rated by a
// level-5 killer against a level-3 mob is 66% (MobKilled.cpp:405).
func TestKillerExpCap(t *testing.T) {
	if got := KillerExpCap(295, 5, 3, classMortal, ExpEvents{}); got != 194 {
		t.Errorf("KillerExpCap = %d, want 194", got)
	}
}

// TestPartyTrainingFieldExpReward reproduces the issue #489 capture: a level-3
// member grouped with a level-5 killer on the training grounds gets the
// killer-capped base 194 times the field multiplier, the same as the killer.
func TestPartyTrainingFieldExpReward(t *testing.T) {
	tests := []struct {
		name      string
		killerCap int64
		mult      int64
		want      int64
	}{
		{name: "killer cap binds", killerCap: 194, mult: 6, want: 1164},
		// 2413 after ×0.6, held to the higher cap 1000 → ×6.
		{name: "higher killer cap", killerCap: 1000, mult: 6, want: 6000},
		{name: "multiplier off", killerCap: 194, mult: 0, want: 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := PartyTrainingFieldExpReward(295, 3, 3, classMortal, tt.killerCap, 0, tt.mult); got != tt.want {
				t.Errorf("PartyTrainingFieldExpReward = %d, want %d", got, tt.want)
			}
		})
	}
}

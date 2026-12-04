package level

import "testing"

// celestialMobs are the shipped (issue #43) Release templates used by the
// Celestial balancing table (wyd-automation-tests#17).
var celestialMobs = []struct {
	name     string
	mobExp   int64
	mobLevel int32
}{
	{"Sombra_Novel lvl 100", 25_950, 100},
	{"AranhaAmald lvl 200", 38_643, 200},
	{"ChaosOrc__ lvl 290", 281_560, 290},
	{"Verme_Dourado_ lvl 300", 296_669, 300},
	{"Ciclope_Arq__ lvl 399", 2_990_849, 399},
}

var celestialDefaults = ExpEvents{CelestialExpMult: 10, CelestialExpFloorPct: 100}

// TestSoloExpReward_celestialBalancing pins the per-kill EXP of a fresh
// Celestial (level 0, no item bonus, default server events: Kefra alive ÷2,
// no newbie −15%) with the default knobs (×10, floor 100%) and with both knobs
// at their legacy values, plus the kills needed for the first Celestial level
// (g_pNextLevel_2[1] = 20M; 0 = never). All three celestial tiers share it.
func TestSoloExpReward_celestialBalancing(t *testing.T) {
	first := NextLevelExpTier(0, classCelestial)
	if first != 20_000_000 {
		t.Fatalf("first Celestial level needs %d, want 20M", first)
	}
	want := []struct {
		legacy, legacyKills, def, defKills int64
	}{
		// The 100% floor lifts isExp to the template EXP (ratio 100) for every
		// mob below 399, then x10.
		{0, 0, 220, 90_910},          // ratio 0 -> isExp 25,950 -> 22 -> x10
		{0, 0, 320, 62_500},          // ratio 0 -> isExp 38,643 -> 32 -> x10
		{103, 194_175, 2_350, 8_511}, // ratio 44 -> 100 -> 235 -> x10
		{124, 161_291, 2_480, 8_065}, // ratio 50 -> 100 -> 248 -> x10
		{2_494, 8_020, 24_940, 802},  // ratio 100: floor does not bind, only x10
	}
	kills := func(per int64) int64 {
		if per <= 0 {
			return 0
		}
		return (first + per - 1) / per
	}
	legacies := []ExpEvents{{}, {CelestialExpMult: 1}, {CelestialExpMult: 1, CelestialExpFloorPct: 0}}
	for _, cm := range []uint8{classCelestial, classCelestialCS, classSCelestial} {
		for i, m := range celestialMobs {
			w := want[i]
			for _, ev := range legacies {
				got := SoloExpReward(m.mobExp, 0, m.mobLevel, cm, 0, ev)
				if got != w.legacy || kills(got) != w.legacyKills {
					t.Errorf("cm%d %s legacy %+v: %d EXP (%d kills), want %d (%d kills)", cm, m.name, ev, got, kills(got), w.legacy, w.legacyKills)
				}
			}
			got := SoloExpReward(m.mobExp, 0, m.mobLevel, cm, 0, celestialDefaults)
			if got != w.def || kills(got) != w.defKills {
				t.Errorf("cm%d %s defaults: %d EXP (%d kills), want %d (%d kills)", cm, m.name, got, kills(got), w.def, w.defKills)
			}
		}
	}
}

// TestCelestialExp_knobsIndependent checks each knob alone: the floor without
// the multiplier, and the multiplier without the floor (low mobs stay at 0).
func TestCelestialExp_knobsIndependent(t *testing.T) {
	sombra, ciclope := celestialMobs[0], celestialMobs[4]
	if got := SoloExpReward(sombra.mobExp, 0, sombra.mobLevel, classCelestial, 0, ExpEvents{CelestialExpFloorPct: 10}); got != 2 {
		t.Errorf("floor only: Sombra_Novel = %d, want 2", got)
	}
	if got := SoloExpReward(sombra.mobExp, 0, sombra.mobLevel, classCelestial, 0, ExpEvents{CelestialExpMult: 10}); got != 0 {
		t.Errorf("multiplier only: Sombra_Novel = %d, want 0 (legacy level gap)", got)
	}
	if got := SoloExpReward(ciclope.mobExp, 0, ciclope.mobLevel, classCelestial, 0, ExpEvents{CelestialExpMult: 10}); got != 24_940 {
		t.Errorf("multiplier only: Ciclope_Arq__ = %d, want 24940", got)
	}
	// The floor is a minimum, never a cut: a 100% floor equals the unpenalized
	// ratio, so the level-399 mob (ratio 100) is unchanged.
	if got := SoloExpReward(ciclope.mobExp, 0, ciclope.mobLevel, classCelestial, 0, ExpEvents{CelestialExpFloorPct: 100}); got != 2_494 {
		t.Errorf("floor 100%%: Ciclope_Arq__ = %d, want 2494", got)
	}
}

// TestCelestialExp_mortalArchUnaffected: the knobs only touch celestial-tier
// recipients. Mortal/Arch keep the legacy reward, including the ExpApply
// level-gap zero (the guard pinned by TrainingFieldExpReward's "overleveled
// killer gets zero").
func TestCelestialExp_mortalArchUnaffected(t *testing.T) {
	for _, cm := range []uint8{classMortal, classArch} {
		for _, lv := range []int32{0, 150, 399} {
			for _, m := range celestialMobs {
				legacy := SoloExpReward(m.mobExp, lv, m.mobLevel, cm, 0, ExpEvents{})
				if got := SoloExpReward(m.mobExp, lv, m.mobLevel, cm, 0, celestialDefaults); got != legacy {
					t.Errorf("cm%d lv%d %s: %d, want legacy %d", cm, lv, m.name, got, legacy)
				}
				cap0 := WaterExpKillerCap(m.mobExp, lv, m.mobLevel, cm, ExpEvents{})
				if got := WaterExpKillerCap(m.mobExp, lv, m.mobLevel, cm, celestialDefaults); got != cap0 {
					t.Errorf("cm%d lv%d %s water cap: %d, want legacy %d", cm, lv, m.name, got, cap0)
				}
				for kind := range 3 {
					n0 := NightmareExpReward(kind, m.mobExp, lv, m.mobLevel, cm, 0, ExpEvents{})
					if got := NightmareExpReward(kind, m.mobExp, lv, m.mobLevel, cm, 0, celestialDefaults); got != n0 {
						t.Errorf("cm%d lv%d %s nightmare %d: %d, want legacy %d", cm, lv, m.name, kind, got, n0)
					}
				}
			}
		}
	}
	// A Mortal 399 against a level-100 mob still gets nothing.
	if got := SoloExpReward(25_950, 399, 100, classMortal, 0, celestialDefaults); got != 0 {
		t.Errorf("mortal 399 vs lvl 100 = %d, want 0", got)
	}
}

// TestWaterExp_celestialBalancing: in the Water party branch the celestial
// killer's eMob cap gets the same floor (a zero cap would void the whole
// party), and each celestial member gets the floor and multiplier on its own
// reward; a Mortal member of the same kill is unchanged.
func TestWaterExp_celestialBalancing(t *testing.T) {
	sombra, ciclope := celestialMobs[0], celestialMobs[4]
	if got := WaterExpKillerCap(sombra.mobExp, 0, sombra.mobLevel, classCelestial, ExpEvents{}); got != 0 {
		t.Fatalf("legacy celestial cap vs Sombra_Novel = %d, want 0", got)
	}
	capExp := WaterExpKillerCap(sombra.mobExp, 0, sombra.mobLevel, classCelestial, celestialDefaults)
	if capExp != 25_950 {
		t.Fatalf("floored celestial cap = %d, want 25950", capExp)
	}
	for _, tier := range []WaterTier{WaterNormal, WaterMystic, WaterArcane} {
		if got := WaterExpReward(tier, sombra.mobExp, 0, sombra.mobLevel, classCelestial, capExp, 0, celestialDefaults); got != 220 {
			t.Errorf("tier %d celestial vs Sombra_Novel = %d, want 220", tier, got)
		}
		if got := WaterExpReward(tier, sombra.mobExp, 0, sombra.mobLevel, classCelestial, capExp, 0, ExpEvents{}); got != 0 {
			t.Errorf("tier %d celestial vs Sombra_Novel, legacy knobs = %d, want 0 (member's own GetExpApply)", tier, got)
		}
		capC := WaterExpKillerCap(ciclope.mobExp, 0, ciclope.mobLevel, classCelestial, celestialDefaults)
		legacy := WaterExpReward(tier, ciclope.mobExp, 0, ciclope.mobLevel, classCelestial, capC, 0, ExpEvents{})
		if got := WaterExpReward(tier, ciclope.mobExp, 0, ciclope.mobLevel, classCelestial, capC, 0, celestialDefaults); got != 10*legacy || legacy <= 0 {
			t.Errorf("tier %d celestial vs Ciclope_Arq__ = %d, want 10×%d", tier, got, legacy)
		}
		mortal := WaterExpReward(tier, ciclope.mobExp, 150, ciclope.mobLevel, classMortal, capC, 0, ExpEvents{})
		if got := WaterExpReward(tier, ciclope.mobExp, 150, ciclope.mobLevel, classMortal, capC, 0, celestialDefaults); got != mortal {
			t.Errorf("tier %d mortal member = %d, want legacy %d", tier, got, mortal)
		}
	}
}

// TestNightmareExp_celestialMultiplier: Nightmare rewards of celestial-tier
// members are multiplied too.
func TestNightmareExp_celestialMultiplier(t *testing.T) {
	ev := ExpEvents{KefraLive: true}
	legacy := NightmareExpReward(2, 32_000, 50, 50, classCelestial, 0, ev)
	ev.CelestialExpMult, ev.CelestialExpFloorPct = 10, 10
	if got := NightmareExpReward(2, 32_000, 50, 50, classCelestial, 0, ev); legacy != 51 || got != 510 {
		t.Errorf("arcane celestial: legacy %d → %d, want 51 → 510", legacy, got)
	}
}

// TestCelestialExpScale_gate caps the multiplied reward at the award gate.
func TestCelestialExpScale_gate(t *testing.T) {
	if got := celestialExpScale(soloExpGate/2, classCelestial, ExpEvents{CelestialExpMult: 10}); got != soloExpGate {
		t.Errorf("scale over the gate = %d, want %d", got, soloExpGate)
	}
	if got := celestialExpScale(7, classCelestial, ExpEvents{CelestialExpMult: 1}); got != 7 {
		t.Errorf("multiplier 1 = %d, want 7", got)
	}
}

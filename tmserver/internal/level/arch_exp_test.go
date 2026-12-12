package level

import "testing"

// TestArchExpBase covers the ARCH branch of GetExpApply (GetFunc.cpp:1028-1038,
// issue #531): `exp = (int)(exp * 0.50)` for an Arch, before the level ratio;
// every other tier keeps the mob's EXP.
func TestArchExpBase(t *testing.T) {
	for _, tc := range []struct {
		name  string
		exp   int64
		class uint8
		want  int64
	}{
		{"arch even", 1000, classArch, 500},
		{"arch odd truncates", 1001, classArch, 500},
		{"arch zero", 0, classArch, 0},
		{"arch negative untouched", -10, classArch, -10},
		{"mortal", 1001, classMortal, 1001},
		{"celestial", 1001, classCelestial, 1001},
	} {
		if got := archExpBase(tc.exp, tc.class); got != tc.want {
			t.Errorf("%s: archExpBase(%d) = %d, want %d", tc.name, tc.exp, got, tc.want)
		}
	}
}

// TestArchKillRatedOnHalfExp: the Arch killer's GetExpApply value (the eMob
// cap), its own general-field share and the Nightmare reward all start from
// half the mob EXP (issue #531).
func TestArchKillRatedOnHalfExp(t *testing.T) {
	const mobExp, mobLvl = 100_000, 250
	for _, lvl := range []int32{150, 250, 353, 368} {
		half := ExpApply(mobExp/2, lvl, mobLvl)
		if got := KillerExpCap(mobExp, lvl, mobLvl, classArch, ExpEvents{}); got != half {
			t.Errorf("lvl %d: arch KillerExpCap = %d, want %d", lvl, got, half)
		}
		if got := KillerExpCap(mobExp, lvl, mobLvl, classMortal, ExpEvents{}); got != ExpApply(mobExp, lvl, mobLvl) {
			t.Errorf("lvl %d: mortal KillerExpCap = %d, want the full rating", lvl, got)
		}

		want := applyTierDivisors(450*half/(30+int64(lvl)), int64(lvl), classArch)
		want = min(6*want/10, half)
		if got := soloBaseExp(mobExp, lvl, mobLvl, classArch, half, 0, ExpEvents{}); got != want {
			t.Errorf("lvl %d: arch soloBaseExp = %d, want %d", lvl, got, want)
		}

		// Nightmare Normal (kind 0) leaves a non-celestial isExp untouched by
		// divisors, so the reward before the event stages is the rating itself.
		ev := ExpEvents{KefraLive: true}
		if got, mortal := NightmareExpReward(0, mobExp, lvl, mobLvl, classArch, 0, ev), NightmareExpReward(0, mobExp/2, lvl, mobLvl, classMortal, 0, ev); got != mortal {
			t.Errorf("lvl %d: arch nightmare = %d, want the mortal reward on half EXP %d", lvl, got, mortal)
		}
	}
}

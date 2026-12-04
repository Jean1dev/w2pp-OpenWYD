package level

import "testing"

// TestNextLevel2Table pins the transcription of g_pNextLevel_2[MAX_CLEVEL + 202]
// (Basedef.cpp:696): legacy length (401), anchors at the start, the 198→199 step
// (the only +40M step), the cap ceiling at MaxCLevel+1 and the tail, plus strict
// monotonicity. It replaces TestNextLevel2Placeholder, which only guarded the
// synthetic ramp used before the literal was available (issue #437).
func TestNextLevel2Table(t *testing.T) {
	if len(nextLevel2) != int(MaxCLevel)+202 {
		t.Fatalf("nextLevel2 has %d entries, want %d (MAX_CLEVEL + 202)", len(nextLevel2), MaxCLevel+202)
	}
	anchors := map[int]int64{
		0: 0, 1: 20_000_000, 2: 40_000_000, 100: 2_000_000_000,
		198: 3_960_000_000, 199: 4_000_000_000, 200: 4_020_000_000,
		399: 8_000_000_000, 400: 8_200_000_000,
	}
	for i, want := range anchors {
		if nextLevel2[i] != want {
			t.Errorf("nextLevel2[%d] = %d, want %d", i, nextLevel2[i], want)
		}
	}
	for i := 1; i < len(nextLevel2); i++ {
		if nextLevel2[i] <= nextLevel2[i-1] {
			t.Fatalf("nextLevel2 not strictly increasing at %d: %d <= %d", i, nextLevel2[i], nextLevel2[i-1])
		}
	}
	// Every level the legacy can read (0..MaxCLevel+1) fits under the Exp cap.
	if nextLevel2[MaxCLevel+1] > MaxExp {
		t.Errorf("nextLevel2[MaxCLevel+1] = %d exceeds MaxExp %d", nextLevel2[MaxCLevel+1], MaxExp)
	}
}

func TestMaxLevelForTier(t *testing.T) {
	tests := []struct {
		classMaster uint8
		want        int32
	}{
		{classMortal, MaxLevel},
		{classArch, MaxLevel},
		{classCelestial, MaxCLevel},
		{classCelestialCS, MaxCLevel},
		{classSCelestial, MaxCLevel},
	}
	for _, tt := range tests {
		if got := MaxLevelForTier(tt.classMaster); got != tt.want {
			t.Errorf("MaxLevelForTier(%d) = %d, want %d", tt.classMaster, got, tt.want)
		}
	}
}

// TestNextLevelExpTier checks curve selection: Mortal/Arch ride g_pNextLevel, the
// celestial tiers ride g_pNextLevel_2, and each clamps to its own cap.
func TestNextLevelExpTier(t *testing.T) {
	// Mortal path matches the Mortal curve exactly.
	if got, want := NextLevelExpTier(1, classMortal), NextLevelExp(1); got != want {
		t.Errorf("NextLevelExpTier(1, mortal) = %d, want %d (mortal curve)", got, want)
	}
	// Arch also rides the Mortal curve (CMob.cpp:1082).
	if got, want := NextLevelExpTier(50, classArch), NextLevelExp(50); got != want {
		t.Errorf("NextLevelExpTier(50, arch) = %d, want %d (mortal curve)", got, want)
	}
	// Celestial rides the second curve.
	if got, want := NextLevelExpTier(1, classCelestial), nextLevel2[2]; got != want {
		t.Errorf("NextLevelExpTier(1, celestial) = %d, want %d (curve2[2])", got, want)
	}
	// A fresh Celestial (level 0) needs g_pNextLevel_2[1] = 20M to reach level 1.
	if got := NextLevelExpTier(0, classCelestial); got != 20_000_000 {
		t.Errorf("NextLevelExpTier(0, celestial) = %d, want 20000000", got)
	}
	// At/above the celestial cap it returns g_pNextLevel_2[MAX_CLEVEL+1], the
	// highest index the legacy reads — not the unused tail at index 400.
	for _, lvl := range []int32{MaxCLevel, MaxCLevel + 50} {
		if got, want := NextLevelExpTier(lvl, classCelestial), nextLevel2[MaxCLevel+1]; got != want {
			t.Errorf("NextLevelExpTier(%d, celestial) = %d, want ceiling %d", lvl, got, want)
		}
	}
}

package handler

import "testing"

// TestProcessSecTimerPeriods pins the conversion of the legacy SecCounter%N
// gates: ProcessSecTimer fires every 500 ms (Server.cpp:4086) and the world
// tick is 1 s, so each period is N/2 ticks (issue #530; the Água timer of
// issue #473 is the same conversion).
func TestProcessSecTimerPeriods(t *testing.T) {
	for _, tc := range []struct {
		name      string
		ticks     int
		legacyMod int
	}{
		{"item expiry sweep (ProcessSecMinTimer.cpp:585)", expirySweepTicks, 120},
		{"kingdom wall pulse (ProcessSecMinTimer.cpp:1702)", kingdomTickPeriod, 6},
		{"agua timer (ProcessSecMinTimer.cpp:1573)", waterTickPeriod, 4},
	} {
		if tc.ticks*2 != tc.legacyMod {
			t.Errorf("%s = %d ticks, want SecCounter%%%d / 2 = %d", tc.name, tc.ticks, tc.legacyMod, tc.legacyMod/2)
		}
	}
}

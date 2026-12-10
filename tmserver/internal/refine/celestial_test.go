package refine

import "testing"

func TestCelestialRate(t *testing.T) {
	cases := []struct {
		level, want int
	}{
		{-1, 0},
		{0, 100},
		{7, 100},
		{8, 70},
		{9, 50},
		{10, 40},
		{12, 40},
		{13, 10},
		{14, 5},
		{15, 0}, // past the table: the legacy refuses before indexing it
	}
	for _, tt := range cases {
		if got := CelestialRate(tt.level); got != tt.want {
			t.Errorf("CelestialRate(%d) = %d, want %d", tt.level, got, tt.want)
		}
	}
}

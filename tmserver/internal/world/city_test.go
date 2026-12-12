package world

import "testing"

func TestVillage(t *testing.T) {
	cases := []struct {
		x, y int16
		want int
	}{
		{2096, 2096, 0}, // Armia (player default spawn area)
		{2086, 2093, 0}, // Armia spawn point
		{2494, 1707, 1}, // Azran
		{2453, 2000, 2}, // Erion
		{3652, 3122, 3}, // Nippleheim
		{1050, 1706, 4}, // Noatum
		{0, 0, -1},      // wilderness
		{3000, 3000, -1},
	}
	for _, c := range cases {
		if got := Village(c.x, c.y); got != c.want {
			t.Errorf("Village(%d,%d) = %d, want %d", c.x, c.y, got, c.want)
		}
	}
}

func TestPvPZone(t *testing.T) {
	cases := []struct {
		name      string
		x, y      int16
		wantArena int
		wantZone  bool
	}{
		{"armia pvp arena", 2135, 2147, -1, true}, // inside the Armia city limits
		{"armia square", 2110, 2095, -1, true},
		{"field east of armia", 2185, 2100, -1, false},
		{"armia guild war area", 220, 220, 0, true},
		{"noatum war area", 4005, 4005, 4, true},
		{"duel arena", 160, 4044, -1, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := Arena(c.x, c.y); got != c.wantArena {
				t.Errorf("Arena(%d,%d) = %d, want %d", c.x, c.y, got, c.wantArena)
			}
			if got := PvPZone(c.x, c.y); got != c.wantZone {
				t.Errorf("PvPZone(%d,%d) = %v, want %v", c.x, c.y, got, c.wantZone)
			}
		})
	}
}

func TestCitySpawn(t *testing.T) {
	// Spawn is CitySpawn base + rand%15 → must land in the city and on Armia for
	// out-of-range ids (the saved last-city only holds 2 bits; Noatum=4 → Armia).
	for city := 0; city < 4; city++ {
		for i := 0; i < 50; i++ {
			x, y := CitySpawn(city)
			base := cities[city]
			if x < base.spawnX || x >= base.spawnX+15 || y < base.spawnY || y >= base.spawnY+15 {
				t.Fatalf("CitySpawn(%d) = %d,%d out of [%d,%d)+15", city, x, y, base.spawnX, base.spawnY)
			}
			if Village(x, y) != city {
				t.Fatalf("CitySpawn(%d) landed in village %d", city, Village(x, y))
			}
		}
	}
	x, y := CitySpawn(4) // Noatum not savable → Armia
	if Village(x, y) != 0 {
		t.Errorf("CitySpawn(4) should fall back to Armia, got village %d", Village(x, y))
	}
}

func TestSpawnMobClassifiesTownNPCsAsNonCombat(t *testing.T) {
	w := New(Config{GridDim: 4096}, slogDiscard(), nil, nil)

	neutral := w.SpawnMob(genMobTemplate(3), 2086, 2093) // friendly city actor
	if neutral < 0 {
		t.Fatal("neutral town NPC did not spawn")
	}
	if e := w.Entity(neutral); e == nil || !e.NonCombatNPC {
		t.Fatalf("neutral town NPC NonCombatNPC = %v, want true", e)
	}

	hostile := w.SpawnMob(genMobTemplate(1), 2087, 2093) // hostile mob inside a city rectangle
	if hostile < 0 {
		t.Fatal("hostile city mob did not spawn")
	}
	if e := w.Entity(hostile); e == nil || e.NonCombatNPC {
		t.Fatalf("hostile city mob NonCombatNPC = %v, want false", e)
	}

	merchant := w.SpawnMob(genMerchantTemplate(1), 0, 0) // merchants are non-combat anywhere
	if merchant < 0 {
		t.Fatal("merchant NPC did not spawn")
	}
	if e := w.Entity(merchant); e == nil || !e.NonCombatNPC {
		t.Fatalf("merchant NonCombatNPC = %v, want true", e)
	}

	// Issue #529: only STRUCT_MOB.Merchant (byte 17) protects. The Zakum/guard
	// monsters and every BaseSummon pet carry a CurrentScore.Merchant flag with
	// byte 17 at 0 and must fight; Torre_de_Thor is the reverse (byte 17 = 4).
	scoreOnly := genMobTemplate(0)
	scoreOnly[92+12] = 64
	if e := w.Entity(w.SpawnMob(scoreOnly, 0, 0)); e == nil || e.NonCombatNPC {
		t.Fatalf("Score.Merchant-only monster NonCombatNPC = %v, want false", e)
	}
	mobOnly := genMobTemplate(0)
	mobOnly[17] = 4
	if e := w.Entity(w.SpawnMob(mobOnly, 0, 0)); e == nil || !e.NonCombatNPC || e.MobMerchant != 4 || e.Merchant != 0 {
		t.Fatalf("MOB.Merchant-only NPC = %+v, want NonCombatNPC with MobMerchant 4", e)
	}
}

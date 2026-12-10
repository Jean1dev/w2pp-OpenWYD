package handler

import (
	"io"
	"log/slog"
	"testing"

	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/world"
)

// TestPvpExpLoss locks in the victim EXP-loss formula (MobKilled.cpp "Lose EXP"
// region): at level 1, alpha = nextLevel[2]-nextLevel[1] = 1124-500 = 624, the
// base divisor is /20 (no tier threshold crossed yet), then ×3 or ×5 depending
// on the victim's own chaos bucket, then a flat /6.
func TestPvpExpLoss(t *testing.T) {
	tests := []struct {
		name          string
		victimPKPoint uint8
		want          int64
	}{
		// 624/20=31 (truncated); victim clean (not in (10,25]) ⇒ ×5=155; /6=25.
		{"clean victim (x5 bucket)", 75, 25},
		// 624/20=31; victim in the mild-chaos band (10,25] ⇒ ×3=93; /6=15.
		{"mildly chaotic victim (x3 bucket)", 20, 15},
		// boundary: PKPoint==10 is NOT in (10,25], falls to the x5 bucket.
		{"boundary at 10 (x5 bucket)", 10, 25},
		// boundary: PKPoint==25 IS in (10,25], x3 bucket.
		{"boundary at 25 (x3 bucket)", 25, 15},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Arch shares the Mortal exp table but not the FREEEXP gate (issue #492).
			if got := pvpExpLoss(1, classMasterArch, tt.victimPKPoint); got != tt.want {
				t.Errorf("pvpExpLoss(1, arch, %d) = %d, want %d", tt.victimPKPoint, got, tt.want)
			}
		})
	}
}

// TestPvpLostPk locks in the killer's PKPoint transfer (MobKilled.cpp:3316-3334):
// scaled by the victim's own chaos, clamped to [-9,0], and zeroed entirely
// against an already-guilty victim or during a guild war.
func TestPvpLostPk(t *testing.T) {
	tests := []struct {
		name                string
		victimPKPoint       uint8
		victimGuilty, atWar bool
		cape                bool
		want                int
	}{
		{"clean victim (max span) hits the -9 floor", 75, false, false, false, -9},
		{"max chaos victim (150) still floored at -9", 150, false, false, false, -9},
		{"mildly chaotic victim", 20, false, false, false, -2},
		{"already-guilty victim costs nothing", 75, true, false, false, 0},
		{"guild war costs nothing", 75, false, true, false, 0},
		{"very chaotic victim (near-zero span) costs nothing", 1, false, false, false, 0},
		// 548/549 cape: x3 after the clamp, so the floor becomes -27 (issue #494 PK-02).
		{"cape triples past the -9 floor", 75, false, false, true, -27},
		{"cape triples a mild loss", 20, false, false, true, -6},
		{"cape on a guilty victim still costs nothing", 75, true, false, true, 0},
		{"cape during guild war still costs nothing", 75, false, true, true, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := pvpLostPk(tt.victimPKPoint, tt.victimGuilty, tt.atWar, tt.cape); got != tt.want {
				t.Errorf("pvpLostPk(%d, guilty=%v, atWar=%v, cape=%v) = %d, want %d",
					tt.victimPKPoint, tt.victimGuilty, tt.atWar, tt.cape, got, tt.want)
			}
		})
	}
}

// TestClampPKPoint guards the legacy SetPKPoint write bounds ([1,150]) — 0 must
// never come out, since it's reserved elsewhere to mean "never persisted".
func TestClampPKPoint(t *testing.T) {
	tests := []struct {
		v    int
		want uint8
	}{
		{-20, 1}, {0, 1}, {1, 1}, {75, 75}, {150, 150}, {151, 150}, {500, 150},
	}
	for _, tt := range tests {
		if got := clampPKPoint(tt.v); got != tt.want {
			t.Errorf("clampPKPoint(%d) = %d, want %d", tt.v, got, tt.want)
		}
	}
}

// pvpKilledWorld builds a non-serving world plus two detached players (no
// sessions — pvpKilled's message sends are skipped, the state math is the
// same), mirroring mobKilledWorld's pattern for pure death-logic tests.
func pvpKilledWorld(t *testing.T) (*Dispatcher, *world.World, *world.Entity, *world.Entity) {
	t.Helper()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	d := New(Config{Log: log})
	w := world.New(world.Config{GridDim: 16}, log, nil, d.Handle)
	killer := &world.Entity{ID: 1, Mode: world.MobUser, Name: "Killer", Level: 50, PKPoint: 75}
	victim := &world.Entity{
		ID: 2, Mode: world.MobUser, Name: "Victim", Level: 1, ClassMaster: classMasterArch,
		Exp: 10_000, PKPoint: 75,
	}
	return d, w, killer, victim
}

// TestPvpKilledAppliesAllPenalties is the end-to-end mutation test for a normal
// (no guild war, no pre-existing guilty state) PvP kill: victim loses EXP and
// PKPoint recovers +1, killer loses PKPoint and gains a kill-streak point.
func TestPvpKilledAppliesAllPenalties(t *testing.T) {
	d, w, killer, victim := pvpKilledWorld(t)
	victim.CurKill = 3  // an in-progress streak that must reset on death
	victim.PKPoint = 60 // below neutral, so the death-recovery path is exercised
	// pvpLostPk(60,...) = clamp(3*60/-25, -9, 0) = clamp(-7, -9, 0) = -7.

	d.pvpKilled(w, killer, victim)

	if want := int64(10_000 - 25); victim.Exp != want {
		t.Errorf("victim.Exp = %d, want %d (25 = pvpExpLoss(1,arch,60), same x5 bucket as 75)", victim.Exp, want)
	}
	if killer.PKPoint != 75-7 {
		t.Errorf("killer.PKPoint = %d, want %d (victim.PKPoint=60 ⇒ LostPk=-7)", killer.PKPoint, 75-7)
	}
	if victim.PKPoint != 61 {
		t.Errorf("victim.PKPoint = %d, want 61 (dying recovers +1 toward neutral)", victim.PKPoint)
	}
	if killer.CurKill != 1 || killer.TotKill != 1 {
		t.Errorf("killer streak = cur=%d tot=%d, want 1/1", killer.CurKill, killer.TotKill)
	}
	if victim.CurKill != 0 {
		t.Errorf("victim.CurKill = %d, want reset to 0", victim.CurKill)
	}
}

// TestPvpKilledNoPenaltyDuringGuildWar verifies the only implemented AtWar
// bypass: a mutual guild war zeroes the killer's PKPoint loss and the victim's
// recovery (MobKilled.cpp:3113-3125/3465-3469), while EXP loss and streak
// bookkeeping (not gated on AtWar in the reliable part of the source) still
// apply.
func TestPvpKilledNoPenaltyDuringGuildWar(t *testing.T) {
	d, w, killer, victim := pvpKilledWorld(t)
	killer.Guild, victim.Guild = 1, 2
	d.guildWars = map[uint16]uint16{1: 2, 2: 1}

	d.pvpKilled(w, killer, victim)

	if killer.PKPoint != 75 {
		t.Errorf("killer.PKPoint = %d, want unchanged 75 (guild war ⇒ no PKPoint cost)", killer.PKPoint)
	}
	if victim.PKPoint != 75 {
		t.Errorf("victim.PKPoint = %d, want unchanged 75 (guild war ⇒ no recovery either)", victim.PKPoint)
	}
	if want := int64(10_000 - 25); victim.Exp != want {
		t.Errorf("victim.Exp = %d, want %d (EXP loss still applies during a guild war)", victim.Exp, want)
	}
}

// TestPvpKilledNoPKPenaltyAgainstAlreadyGuiltyVictim mirrors MobKilled.cpp's
// `if (killed_guilty > 0) LostPk = 0`: finishing off an already-chaotic target
// costs the killer nothing extra.
func TestPvpKilledNoPKPenaltyAgainstAlreadyGuiltyVictim(t *testing.T) {
	d, w, killer, victim := pvpKilledWorld(t)
	victim.Guilty = 8

	d.pvpKilled(w, killer, victim)

	if killer.PKPoint != 75 {
		t.Errorf("killer.PKPoint = %d, want unchanged 75 (victim already guilty ⇒ no cost)", killer.PKPoint)
	}
}

// TestPvpKilledKillStreakCaps guards SetCurKill/SetTotKill's legacy clamps
// (GetFunc.cpp: CurKill<=200, TotKill<=32767) so a very long streak can't wrap.
func TestPvpKilledKillStreakCaps(t *testing.T) {
	d, w, killer, victim := pvpKilledWorld(t)
	killer.CurKill = maxCurKill
	killer.TotKill = maxTotKill

	d.pvpKilled(w, killer, victim)

	if killer.CurKill != maxCurKill {
		t.Errorf("killer.CurKill = %d, want capped at %d", killer.CurKill, maxCurKill)
	}
	if killer.TotKill != maxTotKill {
		t.Errorf("killer.TotKill = %d, want capped at %d", killer.TotKill, maxTotKill)
	}
}

// TestGuildsAtWar guards the mutual guild-war check (MobKilled.cpp:3113-3125),
// the only AtWar bypass this port implements.
func TestGuildsAtWar(t *testing.T) {
	d, _, _, _ := pvpKilledWorld(t)
	d.guildWars = map[uint16]uint16{1: 2, 2: 1, 3: 4} // 3→4 one-directional only

	tests := []struct {
		name string
		a, b uint16
		want bool
	}{
		{"mutual war", 1, 2, true},
		{"reversed order still mutual", 2, 1, true},
		{"one-directional only", 3, 4, false},
		{"no relation", 5, 6, false},
		{"guildless (0) never at war", 0, 2, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := d.guildsAtWar(tt.a, tt.b); got != tt.want {
				t.Errorf("guildsAtWar(%d,%d) = %v, want %v", tt.a, tt.b, got, tt.want)
			}
		})
	}
}

// TestPvpKilledCapeAndKingdoms covers issue #494 end to end in the field branch
// (the detached test entities sit at (0,0), outside every city/arena): the
// 548/549 cape on either side triples the killer's CP loss after the -9 clamp
// (MobKilled.cpp:3329), and a Clan 7 x 8 kill takes the SameClan branch's
// /-20 rate with no cape multiplier (:3278-3293).
func TestPvpKilledCapeAndKingdoms(t *testing.T) {
	tests := []struct {
		name                   string
		killerClan, victimClan uint8
		killerCape, victimCape int16
		victimPKPoint          uint8
		victimGuilty           uint8
		wantKillerPK           uint8
	}{
		// PK-02: PK 75 victim with 548 ⇒ -9 x3 = -27 (75 → 48).
		{"cape 548 on the victim", 0, 0, 0, 548, 75, 0, 48},
		{"cape 549 on the killer", 0, 0, 549, 0, 75, 0, 48},
		{"cape on both still only x3", 0, 0, 548, 549, 75, 0, 48},
		{"other cape does not triple", 0, 0, 545, 0, 75, 0, 66},
		{"cape against a guilty victim costs nothing", 0, 0, 548, 0, 75, 8, 75},
		// PK-06: Clan 7 killer, Clan 8 victim PK 50 ⇒ 3*50/-20 = -7 (75 → 68).
		{"clan 7 kills clan 8", clanHekalotia, clanAkelonia, 0, 0, 50, 0, 68},
		{"clan 8 kills clan 7", clanAkelonia, clanHekalotia, 0, 0, 50, 0, 68},
		{"opposite kingdoms clamp at -9", clanHekalotia, clanAkelonia, 0, 0, 75, 0, 66},
		{"opposite kingdoms ignore the cape", clanHekalotia, clanAkelonia, 548, 548, 75, 0, 66},
		{"opposite kingdoms vs guilty victim cost nothing", clanHekalotia, clanAkelonia, 0, 0, 75, 8, 75},
		// Same kingdom is NOT SameClan: field rate 3*50/-25 = -6.
		{"same kingdom uses the field rate", clanHekalotia, clanHekalotia, 0, 0, 50, 0, 69},
		{"clan 0 vs clan 8 uses the field rate", 0, clanAkelonia, 0, 0, 50, 0, 69},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d, w, killer, victim := pvpKilledWorld(t)
			killer.Clan, victim.Clan = tt.killerClan, tt.victimClan
			killer.Equip[capeEquipSlot].Index = tt.killerCape
			victim.Equip[capeEquipSlot].Index = tt.victimCape
			victim.PKPoint = tt.victimPKPoint
			victim.Guilty = tt.victimGuilty

			d.pvpKilled(w, killer, victim)

			if killer.PKPoint != tt.wantKillerPK {
				t.Errorf("killer.PKPoint = %d, want %d", killer.PKPoint, tt.wantKillerPK)
			}
		})
	}
}

// TestPvpKilledOppositeKingdomsExpAndStreak checks the rest of SameClan in the
// field: the victim's pre-death streak inflates the EXP loss by a quarter per
// kill (MobKilled.cpp:3238-3239); the killer's streak grows and the victim's
// resets (:3268-3275, :3462-3463).
func TestPvpKilledOppositeKingdomsExpAndStreak(t *testing.T) {
	tests := []struct {
		name                   string
		killerClan, victimClan uint8
		victimCurKill          uint8
		wantExpLoss            int64
	}{
		// base 25 (see TestPvpExpLoss); 25 + 4*25/4 = 50.
		{"opposite kingdoms add the streak bonus", clanHekalotia, clanAkelonia, 4, 50},
		{"opposite kingdoms without a streak", clanAkelonia, clanHekalotia, 0, 25},
		{"same kingdom has no streak bonus", clanAkelonia, clanAkelonia, 4, 25},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d, w, killer, victim := pvpKilledWorld(t)
			killer.Clan, victim.Clan = tt.killerClan, tt.victimClan
			victim.CurKill = tt.victimCurKill

			d.pvpKilled(w, killer, victim)

			if got := 10_000 - victim.Exp; got != tt.wantExpLoss {
				t.Errorf("EXP loss = %d, want %d", got, tt.wantExpLoss)
			}
			if killer.CurKill != 1 || killer.TotKill != 1 || victim.CurKill != 0 {
				t.Errorf("streaks killer=%d/%d victim=%d, want 1/1 and 0",
					killer.CurKill, killer.TotKill, victim.CurKill)
			}
		})
	}
}

// TestPvpFieldExpLoss locks in the SameClan streak bonus and the 30000 cap that
// follows it (MobKilled.cpp:3238-3242).
func TestPvpFieldExpLoss(t *testing.T) {
	tests := []struct {
		name     string
		base     int64
		curKill  uint8
		sameClan bool
		want     int64
	}{
		{"plain kill", 1000, 10, false, 1000},
		{"same-clan streak bonus", 1000, 10, true, 3500},
		{"bonus capped at 30000", 20000, 4, true, 30000},
		{"plain kill capped at 30000", 125000, 0, false, 30000},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := pvpFieldExpLoss(tt.base, tt.curKill, tt.sameClan); got != tt.want {
				t.Errorf("pvpFieldExpLoss(%d, %d, %v) = %d, want %d", tt.base, tt.curKill, tt.sameClan, got, tt.want)
			}
		})
	}
}

// TestPvpKilledOppositeKingdomsInArenaKeepsKillerStreak guards the arena
// branch's brace-less `if (SameClan) SetCurKill(target, 0); else ++killer_curkill;`
// (MobKilled.cpp:3202-3206): across kingdoms the killer's streak does not grow.
func TestPvpKilledOppositeKingdomsInArenaKeepsKillerStreak(t *testing.T) {
	d, w, killer, victim := pvpKilledWorld(t)
	killer.Clan, victim.Clan = clanHekalotia, clanAkelonia
	killer.CurKill, victim.CurKill = 2, 3
	victim.X, victim.Y = 150, 4050 // duel arena, map block (1,31)

	d.pvpKilled(w, killer, victim)

	if killer.CurKill != 2 || killer.TotKill != 1 || victim.CurKill != 0 {
		t.Errorf("streaks killer=%d/%d victim=%d, want 2/1 and 0", killer.CurKill, killer.TotKill, victim.CurKill)
	}
}

package handler

import (
	"net"
	"testing"

	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/protocol"
	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/world"
)

// TestFreeExpProtected locks the FREEEXP gate (MobKilled.cpp:3248): only a
// Mortal below level 35 is spared.
func TestFreeExpProtected(t *testing.T) {
	tests := []struct {
		name        string
		level       int32
		classMaster uint8
		want        bool
	}{
		{"mortal 34", 34, classMasterMortal, true},
		{"mortal 1", 1, classMasterMortal, true},
		{"mortal 35", 35, classMasterMortal, false},
		{"arch 20", 20, classMasterArch, false},
		{"celestial 10", 10, classMasterCelestial, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := freeExpProtected(tt.level, tt.classMaster); got != tt.want {
				t.Errorf("freeExpProtected(%d, %d) = %v, want %v", tt.level, tt.classMaster, got, tt.want)
			}
		})
	}
}

// TestPvpExpLossFreeExp: the FREEEXP gate applies to PvP deaths as well.
func TestPvpExpLossFreeExp(t *testing.T) {
	if got := pvpExpLoss(34, classMasterMortal, 75); got != 0 {
		t.Errorf("pvpExpLoss(34, mortal) = %d, want 0", got)
	}
	if got := pvpExpLoss(35, classMasterMortal, 75); got == 0 {
		t.Error("pvpExpLoss(35, mortal) = 0, want a loss")
	}
}

func sancItem(index int16, effects ...world.Effect) world.Item {
	it := world.Item{Index: index}
	copy(it.Effects[:], effects)
	return it
}

// TestSpendDeathCharm covers MobKilled.cpp:3485-3503: 753/1726 lose one charge
// per death and vanish once empty; any other Equip[13] item is untouched.
func TestSpendDeathCharm(t *testing.T) {
	tests := []struct {
		name     string
		in, want world.Item
		spent    bool
	}{
		{"753 +1 drops to +0", sancItem(753, world.Effect{Effect: efSanc, Value: 1}), sancItem(753, world.Effect{Effect: efSanc, Value: 0}), true},
		{"753 +0 is cleared", sancItem(753, world.Effect{Effect: efSanc, Value: 0}), world.Item{}, true},
		{"753 without EF_SANC is cleared", sancItem(753), world.Item{}, true},
		{"1726 +3 in effect slot 1", sancItem(1726, world.Effect{Effect: 2, Value: 5}, world.Effect{Effect: efSanc, Value: 3}),
			sancItem(1726, world.Effect{Effect: 2, Value: 5}, world.Effect{Effect: efSanc, Value: 2}), true},
		// The legacy writes the decoded level back, dropping the pity tens.
		{"pity is dropped", sancItem(753, world.Effect{Effect: efSanc, Value: 22}), sancItem(753, world.Effect{Effect: efSanc, Value: 1}), true},
		{"other fairy untouched", sancItem(786, world.Effect{Effect: efSanc, Value: 3}), sancItem(786, world.Effect{Effect: efSanc, Value: 3}), false},
		{"empty slot", world.Item{}, world.Item{}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			it := tt.in
			if spent := spendDeathCharm(&it); spent != tt.spent {
				t.Errorf("spent = %v, want %v", spent, tt.spent)
			}
			if it != tt.want {
				t.Errorf("item = %+v, want %+v", it, tt.want)
			}
		})
	}
}

// deathFrames reads what c receives until the line goes quiet: the panel texts
// and the Equip[13] SendItem item indexes (-1 if none was sent).
func deathFrames(t *testing.T, c net.Conn) (panels []string, equip13 int) {
	t.Helper()
	equip13 = -1
	for range 20 {
		ty, p, ok := readMaybe(t, c)
		if !ok {
			break
		}
		switch ty {
		case protocol.MsgMessagePanel:
			panels = append(panels, cstr(p))
		case protocol.MsgSendItem:
			if le16(p[0:2]) == world.ItemPlaceEquip && le16(p[2:4]) == fairyEquipSlot {
				equip13 = int(le16(p[4:6]))
			}
		}
	}
	return panels, equip13
}

// TestPlayerDeathAftermath is issue #492 end to end on a live session: the
// field notice for a protected Mortal (MO-01) and the charm charge (MO-08), on
// both the mob path (playerDeathAftermath, as mobai.go calls it) and pvpKilled.
func TestPlayerDeathAftermath(t *testing.T) {
	const fieldX, fieldY, cityX, cityY = 2216, 2140, 2135, 2147
	tests := []struct {
		name        string
		pvp         bool
		x, y        int16
		level       int32
		classMaster uint8
		charm       world.Item
		wantNotice  bool
		wantEquip13 int // -1: no SendItem for Equip[13]
		wantExp     int64
	}{
		{"mob kills mortal 34 in field", false, fieldX, fieldY, 34, classMasterMortal, world.Item{}, true, -1, 590000},
		{"mob kills mortal 35 in field", false, fieldX, fieldY, 35, classMasterMortal, world.Item{}, false, -1, 590000},
		{"mob kills arch 20 in field", false, fieldX, fieldY, 20, classMasterArch, world.Item{}, false, -1, 590000},
		{"mob kills mortal 34 in city", false, cityX, cityY, 34, classMasterMortal, world.Item{}, false, -1, 590000},
		{"pvp kills mortal 34 in field", true, fieldX, fieldY, 34, classMasterMortal, world.Item{}, true, -1, 590000},
		{"pvp kills mortal 34 in city", true, cityX, cityY, 34, classMasterMortal, world.Item{}, false, -1, 590000},
		{"mob spends charm +1", false, fieldX, fieldY, 50, classMasterArch,
			sancItem(753, world.Effect{Effect: efSanc, Value: 1}), false, 753, 590000},
		{"mob clears empty charm", false, fieldX, fieldY, 50, classMasterArch,
			sancItem(753, world.Effect{Effect: efSanc, Value: 0}), false, 0, 590000},
		{"pvp spends 1726 in city", true, cityX, cityY, 50, classMasterArch,
			sancItem(1726, world.Effect{Effect: efSanc, Value: 2}), false, 1726, 590000},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d, w, conns, run := pvpKilledFixture(t, tt.x, tt.y)
			var exp int64
			var equip13 world.Item
			run(func(_, _ *world.Session, killer, victim *world.Entity) {
				victim.Level, victim.ClassMaster = tt.level, tt.classMaster
				victim.Equip[fairyEquipSlot] = tt.charm
				if tt.pvp {
					d.pvpKilled(w, killer, victim)
				} else {
					d.playerDeathAftermath(w, victim)
				}
				exp, equip13 = victim.Exp, victim.Equip[fairyEquipSlot]
			})
			panels, sent := deathFrames(t, conns[1])
			if got := containsText(panels, belowLv20NoExpLoss); got != tt.wantNotice {
				t.Errorf("below-lv20 notice = %v, want %v (panels %q)", got, tt.wantNotice, panels)
			}
			if sent != tt.wantEquip13 {
				t.Errorf("Equip[13] SendItem = %d, want %d", sent, tt.wantEquip13)
			}
			if tt.charm.Index != 0 {
				want := tt.charm
				spendDeathCharm(&want)
				if equip13 != want {
					t.Errorf("Equip[13] = %+v, want %+v", equip13, want)
				}
			}
			if tt.wantNotice && exp != tt.wantExp {
				t.Errorf("victim EXP = %d, want %d (protected)", exp, tt.wantExp)
			}
		})
	}
}

package handler

import (
	"testing"

	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/world"
)

// summonGuildCase puts "Hero" (tester) at (ax,ay) with guild rank level and
// "HeroB" (tradeb), a plain member of the same guild, at (1690,1618), on a
// full-size grid whose AttributeMap tile under Hero carries attr. Hero sends
// /summonguild; the test reads Hero's panel (or none) and HeroB's position.
func summonGuildCase(t *testing.T, ax, ay int16, level uint8, attr byte) (panel string, gotPanel bool, bx, by int16) {
	t.Helper()
	db := newDB()
	db.loads = map[int64]world.CharacterState{
		7:  {Slot: 0, Name: "Hero", X: ax, Y: ay, HP: 1000, MaxHP: 1000, Level: 50, Clan: 1, GuildID: 5, GuildLevel: level},
		11: {Slot: 0, Name: "HeroB", X: 1690, Y: 1618, HP: 1000, MaxHP: 1000, Level: 50, Clan: 1, GuildID: 5},
	}
	addr, _, w := startServerPvP(t, db, ax, ay, attr)
	a := enterWorldAs(t, addr, "tester")
	defer a.Close()
	b := enterWorldAs(t, addr, "tradeb")
	defer b.Close()
	drainRaw(t, a)
	drainRaw(t, b)

	whisperFrame(t, a, "summonguild", "")
	_, panels := drainTexts(t, a)
	if len(panels) > 0 {
		panel, gotPanel = panels[0], true
	}
	runInLoop(t, w, func() {
		_, e := w.SessionByName("HeroB")
		bx, by = e.X, e.Y
	})
	return panel, gotPanel, bx, by
}

// TestSummonGuildMemberRefused: a member without guild rank (GuildLevel 0) gets
// _NN_Only_Guild_Master_Can (_MSG_MessageWhisper.cpp:910-914), issue #552.
func TestSummonGuildMemberRefused(t *testing.T) {
	panel, ok, bx, by := summonGuildCase(t, 2097, 2093, 0, 0)
	if !ok || panel != onlyGuildMasterCan {
		t.Fatalf("panel = %q (ok=%v), want %q", panel, ok, onlyGuildMasterCan)
	}
	if bx != 1690 || by != 1618 {
		t.Fatalf("member moved to (%d,%d), want (1690,1618)", bx, by)
	}
}

// TestSummonGuildOutsideVillageRefused: the leader outside the five villages
// gets _NN_Cant_Use_That_Here and summons nobody (:918-922), issue #552.
func TestSummonGuildOutsideVillageRefused(t *testing.T) {
	panel, ok, bx, by := summonGuildCase(t, 1700, 1630, guildLeaderLevel, 0)
	if !ok || panel != cantUseThatHere {
		t.Fatalf("panel = %q (ok=%v), want %q", panel, ok, cantUseThatHere)
	}
	if bx != 1690 || by != 1618 {
		t.Fatalf("member moved to (%d,%d), want (1690,1618)", bx, by)
	}
}

// TestSummonGuildBlockedTileRefused: inside a village, an AttributeMap 0x04 or
// 0x40 tile under the leader refuses with _NN_Cant_Use_That_Here (:924-925).
func TestSummonGuildBlockedTileRefused(t *testing.T) {
	for _, attr := range []byte{0x04, 0x40} {
		panel, ok, bx, by := summonGuildCase(t, 2097, 2093, guildLeaderLevel, attr)
		if !ok || panel != cantUseThatHere {
			t.Fatalf("attr %#x: panel = %q (ok=%v), want %q", attr, panel, ok, cantUseThatHere)
		}
		if bx != 1690 || by != 1618 {
			t.Fatalf("attr %#x: member moved to (%d,%d), want (1690,1618)", attr, bx, by)
		}
	}
}

// TestSummonGuildLeaderInVillage: the control — the leader in Armia brings the
// member next to him, with no panel (SummonGuild2, Server.cpp:6174).
func TestSummonGuildLeaderInVillage(t *testing.T) {
	panel, ok, bx, by := summonGuildCase(t, 2097, 2093, guildLeaderLevel, 0)
	if ok {
		t.Fatalf("got panel %q, want none", panel)
	}
	if bx < 2097 || bx > 2101 || by < 2093 || by > 2097 {
		t.Fatalf("member at (%d,%d), want next to (2097,2093)", bx, by)
	}
}

package handler

import (
	"testing"
	"time"

	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/protocol"
	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/world"
)

func legacyDated(index int16, day, month, year uint8) world.Item {
	return world.Item{Index: index, Effects: [3]world.Effect{
		{Effect: efDate, Value: day}, {Effect: efMonth, Value: month}, {Effect: efYear, Value: year},
	}}
}

func TestStampCostumeExpiry(t *testing.T) {
	now := time.Date(2026, 12, 4, 10, 0, 0, 0, time.Local)
	it := world.Item{Index: 4150}
	if !stampCostumeExpiry(&it, now) {
		t.Fatal("fresh costume was not stamped")
	}
	want := now.Add(30 * 24 * time.Hour)
	if it.ExpiresAt != want.Unix() {
		t.Errorf("ExpiresAt = %d, want %d (now+30d)", it.ExpiresAt, want.Unix())
	}
	// The client tooltip reads the legacy date effects (2027-01-03).
	if it.Effects != legacyDated(4150, 3, 1, 27).Effects {
		t.Errorf("date effects = %+v, want EF_DATE 3 / EF_MONTH 1 / EF_YEAR 27", it.Effects)
	}
	if stampCostumeExpiry(&it, now.Add(time.Hour)) {
		t.Error("an already-stamped costume was re-stamped (would extend its life)")
	}

	for _, it := range []world.Item{
		{Index: 4189},                 // outside the costume range
		{Index: 1100},                 // regular gear
		{Index: 4150, ExpiresAt: 123}, // already timed
		legacyDated(4160, 1, 1, 27),   // legacy-dated
		{Index: 4150, Effects: [3]world.Effect{{Effect: 43, Value: 1}}}, // legacy only stamps effect-less costumes
	} {
		before := it
		if stampCostumeExpiry(&it, now) || it != before {
			t.Errorf("stamped %+v, want untouched", before)
		}
	}
}

func TestItemExpired(t *testing.T) {
	now := time.Date(2026, 12, 4, 10, 0, 0, 0, time.Local)
	cases := []struct {
		name string
		it   world.Item
		want bool
	}{
		{"empty", world.Item{}, false},
		{"permanent", world.Item{Index: 4150}, false},
		{"ExpiresAt past", world.Item{Index: 1100, ExpiresAt: now.Unix() - 1}, true},
		{"ExpiresAt now", world.Item{Index: 1100, ExpiresAt: now.Unix()}, true},
		{"ExpiresAt future", world.Item{Index: 1100, ExpiresAt: now.Unix() + 1}, false},
		{"legacy costume date today", legacyDated(4150, 4, 12, 26), true},
		{"legacy costume date past", legacyDated(4188, 30, 11, 26), true},
		{"legacy costume date tomorrow", legacyDated(4150, 5, 12, 26), false},
		{"legacy premium mount past", legacyDated(3985, 1, 1, 26), true},
		{"legacy wanderer bag past", legacyDated(itemWandererBag, 1, 1, 26), true},
		{"legacy layout on a non-timed item", legacyDated(1100, 1, 1, 20), false},
		{"ExpiresAt wins over legacy date", func() world.Item {
			it := legacyDated(4150, 1, 1, 20)
			it.ExpiresAt = now.Unix() + 60
			return it
		}(), false},
	}
	for _, c := range cases {
		if got := itemExpired(c.it, now); got != c.want {
			t.Errorf("%s: itemExpired = %v, want %v", c.name, got, c.want)
		}
	}
}

func TestDropExpiredLegacyDate(t *testing.T) {
	now := time.Now()
	items := []world.Item{
		legacyDated(4150, 1, 1, 20),               // legacy-dated costume from 2020 — dropped
		{Index: 4151, ExpiresAt: now.Unix() - 10}, // expired stamped costume — dropped
		{Index: 4152, ExpiresAt: now.Unix() + 60}, // valid — kept
		{Index: 4153}, // never moved yet — kept
	}
	dropExpired(items, now.Unix())
	if !items[0].Empty() || !items[1].Empty() {
		t.Errorf("expired costumes kept on load: %+v", items[:2])
	}
	if items[2].Index != 4152 || items[3].Index != 4153 {
		t.Errorf("valid costumes dropped on load: %+v", items[2:])
	}
}

func costumeDB(equip, carry map[int]world.Item) *fakeDB {
	db := newDB()
	st := world.CharacterState{Slot: 0, Name: "Hero", X: 5, Y: 5, HP: 1000, MaxHP: 1000}
	for slot, it := range equip {
		st.Equip[slot] = it
	}
	for slot, it := range carry {
		st.Carry[slot] = it
	}
	db.loadResult = st
	return db
}

// TestTradingItemStampsCostume: moving a fresh costume gives it 30 days, both in
// the persisted ExpiresAt and in the date effects the client shows.
func TestTradingItemStampsCostume(t *testing.T) {
	db := costumeDB(nil, map[int]world.Item{0: {Index: 4150}})
	addr, stop, _ := startServerClock(t, db)
	defer stop()
	c := enterWorld(t, addr)
	defer c.Close()

	tradeItemFrame(t, c, world.ItemPlaceCarry, 0, world.ItemPlaceCarry, 1, 0)
	expect(t, c, protocol.MsgTradingItem)
	expect(t, c, protocol.MsgSendItem)
	dst := expect(t, c, protocol.MsgSendItem)
	if got := le16(dst[4:6]); got != 4150 {
		t.Fatalf("moved item = %d, want 4150", got)
	}
	if dst[6] != efDate || dst[8] != efMonth || dst[10] != efYear {
		t.Fatalf("moved costume effects = % x, want EF_DATE/EF_MONTH/EF_YEAR", dst[6:12])
	}

	send(t, c, protocol.MsgCharacterLogout, nil)
	expect(t, c, protocol.MsgCNFCharacterLogout)
	save, n := db.lastSavedChar()
	if n == 0 {
		t.Fatal("character was not saved on logout")
	}
	got, ok := savedItemAt(save.Carry, 1)
	want := time.Now().Add(30 * 24 * time.Hour).Unix()
	if !ok || got.Index != 4150 || got.ExpiresAt < want-60 || got.ExpiresAt > want+60 {
		t.Fatalf("saved costume = %+v ok=%v, want ExpiresAt ≈ now+30d (%d)", got, ok, want)
	}
}

// TestTradingItemDeletesExpiredCostume: moving a costume whose date has passed
// deletes it (_MSG_TradingItem.cpp:301-311). It is still in the inventory because
// it expired while the character was online.
func TestTradingItemDeletesExpiredCostume(t *testing.T) {
	db := costumeDB(nil, map[int]world.Item{0: {Index: 4150, ExpiresAt: time.Now().Unix() + 3600}})
	addr, stop, _, w := startServerWeather(t, db, nil)
	defer stop()
	c := enterWorld(t, addr)
	defer c.Close()
	runInLoop(t, w, func() {
		w.ForEachPlayer(func(_ *world.Session, e *world.Entity) { e.Carry[0].ExpiresAt = time.Now().Unix() - 1 })
	})

	tradeItemFrame(t, c, world.ItemPlaceCarry, 0, world.ItemPlaceCarry, 1, 0)
	expect(t, c, protocol.MsgTradingItem)
	expect(t, c, protocol.MsgSendItem)
	dst := expect(t, c, protocol.MsgSendItem)
	if got := le16(dst[4:6]); got != 0 {
		t.Fatalf("expired costume moved as %d, want deleted", got)
	}
}

// TestSweepExpiredItems: the 120 s sweep removes an expired costume (Equip[12]),
// premium mount (Equip[14]) and wanderer bag (Carry[60]) from an online player,
// tells the client and persists the character, leaving valid items alone.
func TestSweepExpiredItems(t *testing.T) {
	later := time.Now().Unix() + 3600
	db := costumeDB(
		map[int]world.Item{
			0:                {Index: 1100},
			costumeEquipSlot: {Index: 4150, ExpiresAt: later},
			mountEquipSlot:   {Index: 3985, ExpiresAt: later},
		},
		map[int]world.Item{
			wandererBagSlot1: {Index: itemWandererBag, ExpiresAt: later},
			0:                {Index: 4151, ExpiresAt: later}, // stays valid
		},
	)
	addr, stop, d, w := startServerWeather(t, db, nil)
	defer stop()
	c := enterWorld(t, addr)
	defer c.Close()

	past := time.Now().Unix() - 1
	runInLoop(t, w, func() {
		w.ForEachPlayer(func(_ *world.Session, e *world.Entity) {
			e.Equip[costumeEquipSlot].ExpiresAt = past
			e.Equip[mountEquipSlot].ExpiresAt = past
			e.Carry[wandererBagSlot1].ExpiresAt = past
		})
		d.tickCount = expirySweepTicks - 1
	})
	_, savesBefore := db.lastSavedChar()
	runInLoop(t, w, func() { d.Tick(w) })

	cleared := map[[2]int]bool{}
	for len(cleared) < 3 {
		p, ok := readUntilType(t, c, protocol.MsgSendItem)
		if !ok {
			t.Fatalf("sweep sent only %v, want equip 12/14 and carry 60 cleared", cleared)
		}
		if le16(p[4:6]) != 0 {
			continue
		}
		cleared[[2]int{int(le16(p[0:2])), int(le16(p[2:4]))}] = true
	}
	for _, k := range [][2]int{{world.ItemPlaceEquip, costumeEquipSlot}, {world.ItemPlaceEquip, mountEquipSlot}, {world.ItemPlaceCarry, wandererBagSlot1}} {
		if !cleared[k] {
			t.Errorf("slot %v not cleared on the client (got %v)", k, cleared)
		}
	}

	var e0 world.Entity
	runInLoop(t, w, func() { w.ForEachPlayer(func(_ *world.Session, e *world.Entity) { e0 = *e }) })
	if !e0.Equip[costumeEquipSlot].Empty() || !e0.Equip[mountEquipSlot].Empty() || !e0.Carry[wandererBagSlot1].Empty() {
		t.Errorf("expired items still live: equip12=%+v equip14=%+v carry60=%+v",
			e0.Equip[costumeEquipSlot], e0.Equip[mountEquipSlot], e0.Carry[wandererBagSlot1])
	}
	if e0.Carry[0].Index != 4151 || e0.Equip[0].Index != 1100 {
		t.Errorf("valid items touched by the sweep: carry0=%+v equip0=%+v", e0.Carry[0], e0.Equip[0])
	}

	deadline := time.Now().Add(2 * time.Second)
	for {
		save, n := db.lastSavedChar()
		if n > savesBefore {
			if _, ok := savedItemAt(save.Equip, costumeEquipSlot); ok {
				t.Fatalf("persisted save still holds the expired costume")
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("sweep did not persist the character")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// TestSweepOnlyEvery120Ticks: off-cadence ticks leave an expired item alone (the
// login/move paths and the next sweep handle it).
func TestSweepOnlyEvery120Ticks(t *testing.T) {
	db := costumeDB(map[int]world.Item{costumeEquipSlot: {Index: 4150, ExpiresAt: time.Now().Unix() + 3600}}, nil)
	addr, stop, d, w := startServerWeather(t, db, nil)
	defer stop()
	c := enterWorld(t, addr)
	defer c.Close()

	var still bool
	runInLoop(t, w, func() {
		w.ForEachPlayer(func(_ *world.Session, e *world.Entity) { e.Equip[costumeEquipSlot].ExpiresAt = time.Now().Unix() - 1 })
		d.tickCount = 0 // next Tick is 1, not a multiple of expirySweepTicks
		d.Tick(w)
		w.ForEachPlayer(func(_ *world.Session, e *world.Entity) { still = !e.Equip[costumeEquipSlot].Empty() })
	})
	if !still {
		t.Fatal("costume removed off the 120-tick cadence")
	}
}

package handler

import (
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"log/slog"
	"net"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/level"
	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/protocol"
	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/world"
	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/worldcfg"
)

// TestAddClamp guards the per-level HP/MP accumulation against int32 overflow and
// the engine cap (the level-up loop can add to an already-large MaxHp).
func TestAddClamp(t *testing.T) {
	tests := []struct {
		name          string
		v, inc, limit int32
		want          int32
	}{
		{"normal add", 800, 3, level.MaxHPCap, 803},
		{"clamp at cap", level.MaxHPCap - 1, 5, level.MaxHPCap, level.MaxHPCap},
		{"no negative", 0, -10, level.MaxHPCap, 0},
		{"overflow guarded", 2_000_000_000, 2_000_000_000, level.MaxHPCap, level.MaxHPCap},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := addClamp(tt.v, tt.inc, tt.limit); got != tt.want {
				t.Errorf("addClamp(%d,%d,%d) = %d, want %d", tt.v, tt.inc, tt.limit, got, tt.want)
			}
		})
	}
}

// expMobTemplate builds an 816-byte STRUCT_MOB monster template (Merchant=0)
// with the given level, kill reward and clan.
func expMobTemplate(lvl int32, exp int64, clan uint8) []byte {
	b := make([]byte, 816)
	copy(b[0:16], "Cobaia")
	b[16] = clan
	binary.LittleEndian.PutUint64(b[32:], uint64(exp))
	const cs = 92
	binary.LittleEndian.PutUint32(b[cs+0:], uint32(lvl))
	binary.LittleEndian.PutUint32(b[cs+16:], 100) // MaxHp
	binary.LittleEndian.PutUint32(b[cs+24:], 100) // Hp
	return b
}

func mobTemplateWithDrop(slot int, item world.Item) []byte {
	b := expMobTemplate(100, 0, 0)
	o := 268 + slot*8 // STRUCT_MOB.Carry[64]
	binary.LittleEndian.PutUint16(b[o:], uint16(item.Index))
	for i, ef := range item.Effects {
		b[o+2+i*2] = ef.Effect
		b[o+3+i*2] = ef.Value
	}
	return b
}

// mobKilledWorld builds a non-serving world plus a detached mortal killer (no
// session — grantExp's packet sends are skipped, the state math is the same).
func mobKilledWorld(t *testing.T) (*Dispatcher, *world.World, *world.Entity) {
	t.Helper()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	d := New(Config{Log: log})
	w := world.New(world.Config{GridDim: 16}, log, nil, d.Handle)
	killer := &world.Entity{
		ID: 0, Mode: world.MobUser, Name: "Heroi",
		Level: 1, ClassMaster: classMasterMortal,
		BaseMaxHP: 80, BaseMaxMP: 45, HP: 40, MaxHP: 80, MP: 20, MaxMP: 45,
		// TK class-base attributes, no allocated points and no gear, so the live
		// CurrentScore (Str/…) equals the equipment-free BaseScore (BaseStr/…).
		Str: 8, Int: 4, Dex: 7, Con: 6,
		BaseStr: 8, BaseInt: 4, BaseDex: 7, BaseCon: 6,
	}
	return d, w, killer
}

// TestMobKilledGrantsExp is the issue #43 end-to-end: a default (mortal)
// level-1 character killing a same-level mob must gain the general-field
// branch reward — not the near-zero celestial routing, not dozens of levels.
func TestMobKilledGrantsExp(t *testing.T) {
	d, w, killer := mobKilledWorld(t)
	mobID := w.SpawnMob(expMobTemplate(1, 1000, 0), 6, 5)
	if mobID < 0 {
		t.Fatal("SpawnMob failed")
	}

	d.mobKilled(w, killer, w.Entity(mobID))
	// 450*1000/31=14516 → ÷1 → ×0.6=8709 → eMob cap 1000 → Kefra down 500 → −15%.
	if killer.Exp != 425 {
		t.Errorf("killer.Exp = %d, want 425", killer.Exp)
	}
	if killer.Level != 1 {
		t.Errorf("killer.Level = %d, want 1 (425 < nextLevel[2]=1124)", killer.Level)
	}
}

// TestMobKilledLevelUp crosses one threshold and checks the level-up grants.
func TestMobKilledLevelUp(t *testing.T) {
	d, w, killer := mobKilledWorld(t)
	killer.Exp = 1100 // nextLevel[2]=1124: the next kill must cross exactly one level
	mobID := w.SpawnMob(expMobTemplate(1, 1000, 0), 6, 5)

	d.mobKilled(w, killer, w.Entity(mobID))
	if killer.Exp != 1525 {
		t.Fatalf("killer.Exp = %d, want 1525", killer.Exp)
	}
	if killer.Level != 2 {
		t.Fatalf("killer.Level = %d, want 2 (1525 < nextLevel[3]=1826)", killer.Level)
	}
	if killer.SkillBonus != 3 || killer.SpecialBonus != 2 {
		t.Errorf("SkillBonus/SpecialBonus = %d/%d, want 3/2", killer.SkillBonus, killer.SpecialBonus)
	}
	// A TK at the class base with nothing allocated gets level*5 free attribute
	// points (B10): 2 levels → 10. Zero here is the "no points on level-up" bug.
	if killer.ScoreBonus != 10 {
		t.Errorf("ScoreBonus = %d, want 10 (level 2 × 5, nothing spent)", killer.ScoreBonus)
	}
	if killer.BaseMaxHP != 83 { // TK IncHP = 3
		t.Errorf("BaseMaxHP = %d, want 83", killer.BaseMaxHP)
	}
	if killer.HP != killer.MaxHP || killer.MP != killer.MaxMP || killer.MaxHP <= 0 {
		t.Errorf("HP/MP = %d/%d of %d/%d, want full heal", killer.HP, killer.MP, killer.MaxHP, killer.MaxMP)
	}
}

// TestMobKilledLevelUpPointsIgnoreEquipAttributes is the regression guard for the
// "no attribute points on level-up while wearing gear" bug: BASE_GetBonusScorePoint
// must read the equipment-free BaseScore. Here the live CurrentScore attributes are
// inflated far above the class base by equipment (Str 8→108), while the allocated
// BaseScore is untouched. The free-point grant must stay level*5 (nothing allocated);
// the pre-fix code fed the inflated e.Str in, counted 100 points as "spent", and
// handed the player ZERO.
func TestMobKilledLevelUpPointsIgnoreEquipAttributes(t *testing.T) {
	d, w, killer := mobKilledWorld(t)
	// +100 Str from equipment: CurrentScore diverges from the allocated BaseScore.
	killer.Str = killer.BaseStr + 100
	killer.Exp = 1100 // crosses exactly one level (nextLevel[2]=1124)
	mobID := w.SpawnMob(expMobTemplate(1, 1000, 0), 6, 5)

	d.mobKilled(w, killer, w.Entity(mobID))
	if killer.Level != 2 {
		t.Fatalf("killer.Level = %d, want 2", killer.Level)
	}
	if killer.ScoreBonus != 10 {
		t.Errorf("ScoreBonus = %d, want 10 — equipment attribute bonus must not consume free points", killer.ScoreBonus)
	}
}

// TestMobKilledLevelUpPointsAfterAllocation: points already spent into the
// BaseScore reduce the grant (the idempotent BASE_GetBonusScorePoint identity),
// while equipment on top of them still does not. Level 2 grants 10; 4 allocated
// into Str leaves 6 free even with gear inflating the live Str further.
func TestMobKilledLevelUpPointsAfterAllocation(t *testing.T) {
	d, w, killer := mobKilledWorld(t)
	killer.BaseStr = 8 + 4           // 4 points allocated above the TK base
	killer.Str = killer.BaseStr + 30 // plus equipment on top
	killer.Exp = 1100
	mobID := w.SpawnMob(expMobTemplate(1, 1000, 0), 6, 5)

	d.mobKilled(w, killer, w.Entity(mobID))
	if killer.ScoreBonus != 6 {
		t.Errorf("ScoreBonus = %d, want 6 (level 2 × 5 − 4 allocated)", killer.ScoreBonus)
	}
}

// TestMobKilledClan4NoExp: clan-4 mobs sit outside the whole EXP distribution
// (MobKilled.cpp:402) but still drop gold/items.
func TestMobKilledClan4NoExp(t *testing.T) {
	d, w, killer := mobKilledWorld(t)
	mobID := w.SpawnMob(expMobTemplate(1, 1000, 4), 6, 5)

	d.mobKilled(w, killer, w.Entity(mobID))
	if killer.Exp != 0 {
		t.Errorf("killer.Exp = %d, want 0 for a clan-4 mob", killer.Exp)
	}
}

// TestMobKilledDropsTemplateGold: a mob spawned from a template with Coin can
// pay out gold (GoldDrop, MobKilled.cpp), always within the legacy formula's
// range; a template without Coin never does.
func TestMobKilledDropsTemplateGold(t *testing.T) {
	d, w, killer := mobKilledWorld(t)
	gremlin := expMobTemplate(4, 0, 0)
	binary.LittleEndian.PutUint32(gremlin[28:], 50) // the shipped Gremlin's Coin
	paid := 0
	for i := 0; i < 60; i++ {
		before := killer.Coin
		d.mobKilled(w, killer, w.Entity(w.SpawnMob(gremlin, 6, 5)))
		if gain := killer.Coin - before; gain != 0 {
			// 4 × (rand(q+1) + q + Coin), q = (Coin+1)/4 = 12 → [248, 296].
			if gain < 248 || gain > 296 {
				t.Fatalf("gold gain = %d, want within [248, 296]", gain)
			}
			paid++
		}
	}
	if paid == 0 {
		t.Fatal("60 kills of a Coin=50 mob paid no gold")
	}

	d, w, killer = mobKilledWorld(t)
	for i := 0; i < 60; i++ {
		d.mobKilled(w, killer, w.Entity(w.SpawnMob(expMobTemplate(4, 0, 0), 6, 5)))
	}
	if killer.Coin != 0 {
		t.Fatalf("Coin=0 template paid %d gold", killer.Coin)
	}
}

func TestMobKilledDeliversCommonDropToCarry(t *testing.T) {
	d, w, killer := mobKilledWorld(t)
	want := world.Item{Index: 777, Effects: [3]world.Effect{
		{Effect: 43, Value: 7},
		{Effect: 2, Value: 20},
		{Effect: 3, Value: 5},
	}}
	mobID := w.SpawnMob(mobTemplateWithDrop(11, want), 6, 5) // slot 11 always drops

	d.mobKilled(w, killer, w.Entity(mobID))

	if got := killer.Carry[0]; got != want {
		t.Fatalf("killer.Carry[0] = %+v, want %+v", got, want)
	}
	if gi := w.GroundItemAt(6, 5); gi != nil {
		t.Fatalf("common mob drop was incorrectly placed on the ground: %+v", gi)
	}
}

func TestMobKilledFullCarryLosesCommonDrop(t *testing.T) {
	d, w, killer := mobKilledWorld(t)
	for i := 0; i < baseCarrySlots; i++ {
		killer.Carry[i] = world.Item{Index: int16(1000 + i)}
	}
	mobID := w.SpawnMob(mobTemplateWithDrop(11, world.Item{Index: 777}), 6, 5)

	d.mobKilled(w, killer, w.Entity(mobID))

	for i := 0; i < baseCarrySlots; i++ {
		if killer.Carry[i].Index != int16(1000+i) {
			t.Fatalf("full Carry slot %d changed to %+v", i, killer.Carry[i])
		}
	}
	if gi := w.GroundItemAt(6, 5); gi != nil {
		t.Fatalf("full Carry fell back to ground: %+v", gi)
	}
}

// TestMobKilledFullCarryPanel: a drop lost to a full Carry tells the player with
// the legacy _NN_You_Have_No_Space_To_Trade panel, as PutItem does
// (Server.cpp:1082 SendClientMessage), not with the server-local notice code 45
// that the web client could only print as a number (WebClient issue #46).
func TestMobKilledFullCarryPanel(t *testing.T) {
	addr, d, w, _ := startKefraServer(t, perzenDB(0))
	c := enterWorld(t, addr)
	defer c.Close()
	drainTexts(t, c)

	runInLoop(t, w, func() {
		_, e := w.SessionByName("Hero")
		for i := 0; i < baseCarrySlots; i++ {
			e.Carry[i] = world.Item{Index: int16(1000 + i)}
		}
		mob := w.Entity(w.SpawnMob(mobTemplateWithDrop(11, world.Item{Index: 777}), 6, 6))
		d.mobKilled(w, e, mob)
	})

	var panels []string
	for {
		h, p, ok := readMaybeHeader(t, c)
		if !ok {
			break
		}
		switch h.Type {
		case protocol.MsgMessageBoxOk:
			t.Fatalf("got a MessageBoxOk notice %d, want the legacy text panel", binary.LittleEndian.Uint32(p))
		case protocol.MsgMessagePanel:
			if h.ID != 0 {
				t.Fatalf("panel HEADER.ID = %d, want 0 (the client drops any other)", h.ID)
			}
			panels = append(panels, cstr(p))
		}
	}
	if len(panels) != 1 || panels[0] != noSpaceToTrade {
		t.Fatalf("panels = %q, want [%q]", panels, noSpaceToTrade)
	}
}

func TestMobKilledRejectsNonDroppableCatalogEntries(t *testing.T) {
	for _, index := range []int16{390, 454, 30000} {
		t.Run(fmt.Sprintf("item_%d", index), func(t *testing.T) {
			d, w, killer := mobKilledWorld(t)
			mobID := w.SpawnMob(mobTemplateWithDrop(11, world.Item{Index: index}), 6, 5)

			d.mobKilled(w, killer, w.Entity(mobID))

			if !killer.Carry[0].Empty() {
				t.Fatalf("non-droppable item %d delivered as %+v", index, killer.Carry[0])
			}
		})
	}
}

func TestApplyWorldEventConfigUpdatesExpAndDropState(t *testing.T) {
	d, w, _ := mobKilledWorld(t)
	snap := worldcfg.Snapshot{
		Version: 9,
		Event: worldcfg.EventConfig{
			Enabled: true, ItemIndex: 777, Rate: 10,
			StartIndex: 100, CurrentIndex: 101, EndIndex: 200,
			Indexed: true, NoticeEnabled: true,
			DoubleExpEnabled: true, NewbieEventEnabled: true,
		},
	}

	d.applyWorldEventConfig(w, snap)
	if !d.expEvents.DoubleMode || !d.expEvents.NewbieEvent {
		t.Fatalf("exp events = %+v, want double+newbie enabled", d.expEvents)
	}
	if !w.NewbieEvent() {
		t.Fatal("world newbie spawn handicap was not enabled")
	}
	got := w.WorldEventConfig()
	if got.Version != 9 || !got.Enabled || got.ItemIndex != 777 || got.CurrentIndex != 101 || !got.Indexed {
		t.Errorf("world event config = %+v, want snapshot applied", got)
	}
}

func TestMobKilledWorldEventDropIndexed(t *testing.T) {
	d, w, killer := mobKilledWorld(t)
	w.SetWorldEventConfig(world.EventConfig{
		Version: 3, Enabled: true, ItemIndex: 777, Rate: 1,
		StartIndex: 100, CurrentIndex: 100, EndIndex: 101,
		Indexed: true,
	})
	mobID := w.SpawnMob(expMobTemplate(1, 1000, 0), 6, 5)

	d.mobKilled(w, killer, w.Entity(mobID))

	if got := w.WorldEventConfig().CurrentIndex; got != 101 {
		t.Fatalf("CurrentIndex = %d, want 101", got)
	}
	if gi := w.GroundItemAt(6, 5); gi != nil {
		t.Fatalf("event drop was placed on the ground: %+v", gi)
	}
	it := killer.Carry[0]
	if it.Index != 777 {
		t.Fatalf("event item index = %d, want 777 in carry slot 0", it.Index)
	}
	want := [2]world.Effect{{Effect: eventSerialHi, Value: 0}, {Effect: eventSerialLo, Value: 100}}
	if it.Effects[0] != want[0] || it.Effects[1] != want[1] || it.Effects[2].Effect != eventSerialRand {
		t.Errorf("event effects = %+v, want serial hi/lo and rand effect", it.Effects)
	}
}

func TestMobKilledWorldEventDropFullCarryDoesNotAdvance(t *testing.T) {
	d, w, killer := mobKilledWorld(t)
	for i := 0; i < baseCarrySlots; i++ {
		killer.Carry[i] = world.Item{Index: int16(1000 + i)}
	}
	w.SetWorldEventConfig(world.EventConfig{
		Version: 3, Enabled: true, ItemIndex: 777, Rate: 1,
		StartIndex: 100, CurrentIndex: 100, EndIndex: 101,
		Indexed: true,
	})
	mobID := w.SpawnMob(expMobTemplate(1, 1000, 0), 6, 5)

	d.mobKilled(w, killer, w.Entity(mobID))

	if got := w.WorldEventConfig().CurrentIndex; got != 100 {
		t.Fatalf("CurrentIndex = %d, want unchanged 100", got)
	}
	if gi := w.GroundItemAt(6, 5); gi != nil {
		t.Fatalf("full carry event placed ground item %+v", gi)
	}
}

func TestMobKilledWorldEventDropExhaustedDoesNothing(t *testing.T) {
	d, w, killer := mobKilledWorld(t)
	w.SetWorldEventConfig(world.EventConfig{
		Version: 3, Enabled: true, ItemIndex: 777, Rate: 1,
		StartIndex: 100, CurrentIndex: 101, EndIndex: 101,
		Indexed: true,
	})
	mobID := w.SpawnMob(expMobTemplate(1, 1000, 0), 6, 5)

	d.mobKilled(w, killer, w.Entity(mobID))

	if gi := w.GroundItemAt(6, 5); gi != nil {
		t.Fatalf("exhausted event placed ground item %+v", gi)
	}
	if got := w.WorldEventConfig().CurrentIndex; got != 101 {
		t.Errorf("CurrentIndex = %d, want unchanged 101", got)
	}
}

func TestApplyBabyMountKillGrowth(t *testing.T) {
	mount := babyMountItem(2330, 80)
	mount.Effects[1].Effect = 5
	mount.Effects[2].Value = 1

	changed, leveled := applyBabyMountKill(&mount, 6)
	if !changed || leveled {
		t.Fatalf("applyBabyMountKill changed/leveled = %v/%v, want true/false", changed, leveled)
	}
	if got := mount.Effects[2].Value; got != 2 {
		t.Errorf("growth = %d, want 2", got)
	}
	if got := mount.Effects[1].Effect; got != 5 {
		t.Errorf("level = %d, want unchanged 5", got)
	}
}

func TestApplyBabyMountKillLevelUp(t *testing.T) {
	mount := babyMountItem(2330, 80)
	mount.Effects[1].Effect = 5
	mount.Effects[2].Value = 29 // threshold for 2330 at level 5 is 30.

	changed, leveled := applyBabyMountKill(&mount, 6)
	if !changed || !leveled {
		t.Fatalf("applyBabyMountKill changed/leveled = %v/%v, want true/true", changed, leveled)
	}
	if got := mount.Effects[1].Effect; got != 6 {
		t.Errorf("level = %d, want 6", got)
	}
	if got := mount.Effects[2].Value; got != 1 {
		t.Errorf("growth after level-up = %d, want 1", got)
	}
}

func TestApplyBabyMountKillDefaultThreshold(t *testing.T) {
	mount := babyMountItem(2336, 80)
	mount.Effects[1].Effect = 5
	mount.Effects[2].Value = 104 // default threshold is XP+100 = 105.

	changed, leveled := applyBabyMountKill(&mount, 6)
	if !changed || !leveled {
		t.Fatalf("applyBabyMountKill changed/leveled = %v/%v, want true/true", changed, leveled)
	}
	if got := mount.Effects[1].Effect; got != 6 {
		t.Errorf("level = %d, want 6", got)
	}
}

func TestApplyBabyMountKillRejectsIneligible(t *testing.T) {
	tests := []struct {
		name     string
		mount    world.Item
		mobLevel int
	}{
		{name: "not mount", mount: babyMountItem(2329, 80), mobLevel: 6},
		{name: "mob level too low", mount: babyMountItem(2330, 80), mobLevel: 5},
		{name: "level cap", mount: func() world.Item {
			it := babyMountItem(2330, 80)
			it.Effects[1].Effect = 100
			return it
		}(), mobLevel: 101},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			before := tt.mount
			changed, leveled := applyBabyMountKill(&tt.mount, tt.mobLevel)
			if changed || leveled {
				t.Fatalf("applyBabyMountKill changed/leveled = %v/%v, want false/false", changed, leveled)
			}
			if tt.mount != before {
				t.Errorf("mount changed from %+v to %+v", before, tt.mount)
			}
		})
	}
}

func TestBabyMountKillEligible(t *testing.T) {
	killer := &world.Entity{
		ID:          world.MaxUser,
		Clan:        summonClan,
		Summoner:    1,
		EquipVisual: [world.MaxEquip]uint16{babyMountFaceLo},
	}
	mob := &world.Entity{ID: world.MaxUser + 1, Clan: 0}
	if !babyMountKillEligible(killer, mob) {
		t.Fatal("babyMountKillEligible = false, want true")
	}

	for _, tc := range []struct {
		name string
		k    *world.Entity
		m    *world.Entity
	}{
		{"player killer", &world.Entity{ID: 1, Clan: summonClan, Summoner: 1, EquipVisual: killer.EquipVisual}, mob},
		{"non summon clan", &world.Entity{ID: world.MaxUser, Clan: 0, Summoner: 1, EquipVisual: killer.EquipVisual}, mob},
		{"non mount face", &world.Entity{ID: world.MaxUser, Clan: summonClan, Summoner: 1}, mob},
		{"player victim", killer, &world.Entity{ID: 2, Clan: 0}},
		{"summon victim", killer, &world.Entity{ID: world.MaxUser + 1, Clan: summonClan}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if babyMountKillEligible(tc.k, tc.m) {
				t.Fatal("babyMountKillEligible = true, want false")
			}
		})
	}
}

// startServerExpMob is a serving harness with one killable (1 HP) exp-bearing
// monster next to the player spawn.
func startServerExpMob(t *testing.T, persist world.Persistence, mob []byte, configure ...func(*Dispatcher, *world.World)) (string, func()) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	clock := &atomic.Uint32{}
	clock.Store(serverTime)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	d := New(Config{Log: log})
	w := world.New(world.Config{GridDim: 16, Now: clock.Load}, log, persist, d.Handle)
	w.SpawnMob(mob, 6, 5) // adjacent to the player spawn (5,5)
	for _, fn := range configure {
		fn(d, w)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { _ = w.Serve(ctx, ln); close(done) }()
	return ln.Addr().String(), func() {
		cancel()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Error("server did not stop")
		}
	}
}

// TestKillGrantsExpOverWire is the full issue #43 regression through the wire:
// a freshly loaded character (the DB contract carries no ClassMaster) kills a
// same-level mob and the MSG_Attack echo must carry the MORTAL-path reward. If
// character load ever stops defaulting ClassMaster to mortal, the celestial
// divisors turn this exact gain into 0.
func TestKillGrantsExpOverWire(t *testing.T) {
	mob := expMobTemplate(10, 1000, 0)            // same level as skillCombatDB's char
	binary.LittleEndian.PutUint32(mob[92+16:], 1) // 1 HP: first melee kills
	binary.LittleEndian.PutUint32(mob[92+24:], 1)
	addr, stop := startServerExpMob(t, skillCombatDB(0), mob)
	defer stop()
	c := enterWorld(t, addr)
	defer c.Close()

	skillAttackFrame(t, c, serverTime, world.MaxUser, -1, -2) // plain melee

	for i := 0; i < 10; i++ {
		ty, payload, ok := readMaybe(t, c)
		if !ok {
			t.Fatal("no MsgAttack echo after the killing blow")
		}
		if ty != protocol.MsgAttack {
			continue // skip the despawn/etc noise
		}
		var got protocol.MsgAttackBody
		if err := got.Decode(payload); err != nil {
			t.Fatal(err)
		}
		// 450*1000/40=11250 → ÷1 → ×0.6 → eMob cap 1000 → Kefra down 500 → −15%.
		if got.CurrentExp != 425 {
			t.Fatalf("CurrentExp = %d, want 425 (mortal general-field reward)", got.CurrentExp)
		}
		return
	}
	t.Fatal("never received the MsgAttack echo")
}

func TestKillWorldEventDropSendsCarrySlot(t *testing.T) {
	mob := expMobTemplate(10, 1000, 0)
	binary.LittleEndian.PutUint32(mob[92+16:], 1)
	binary.LittleEndian.PutUint32(mob[92+24:], 1)
	addr, stop := startServerExpMob(t, skillCombatDB(0), mob, func(_ *Dispatcher, w *world.World) {
		w.SetWorldEventConfig(world.EventConfig{
			Version: 3, Enabled: true, ItemIndex: 777, Rate: 1,
			StartIndex: 100, CurrentIndex: 100, EndIndex: 101,
			Indexed: true,
		})
	})
	defer stop()
	c := enterWorld(t, addr)
	defer c.Close()

	skillAttackFrame(t, c, serverTime, world.MaxUser, -1, -2)

	for i := 0; i < 12; i++ {
		ty, payload, ok := readMaybe(t, c)
		if !ok {
			t.Fatal("no MsgSendItem after world event drop")
		}
		if ty != protocol.MsgSendItem {
			continue
		}
		if place, slot, idx := le16(payload[0:2]), le16(payload[2:4]), le16(payload[4:6]); place != world.ItemPlaceCarry || slot != 0 || idx != 777 {
			t.Fatalf("event SendItem = place %d slot %d index %d, want carry/0/777", place, slot, idx)
		}
		if payload[6] != eventSerialHi || payload[7] != 0 ||
			payload[8] != eventSerialLo || payload[9] != 100 ||
			payload[10] != eventSerialRand {
			t.Fatalf("event SendItem effects = [%d:%d %d:%d %d:%d], want serial hi/lo/rand",
				payload[6], payload[7], payload[8], payload[9], payload[10], payload[11])
		}
		return
	}
	t.Fatal("never received world event SendItem")
}

func TestKillCommonMobDropSendsCarrySlot(t *testing.T) {
	want := world.Item{Index: 777, Effects: [3]world.Effect{
		{Effect: 43, Value: 7},
		{Effect: 2, Value: 20},
		{Effect: 3, Value: 5},
	}}
	mob := mobTemplateWithDrop(11, want) // slot 11 is the legacy guaranteed slot
	binary.LittleEndian.PutUint32(mob[92+16:], 1)
	binary.LittleEndian.PutUint32(mob[92+24:], 1)
	addr, stop := startServerExpMob(t, skillCombatDB(0), mob)
	defer stop()
	c := enterWorld(t, addr)
	defer c.Close()

	skillAttackFrame(t, c, serverTime, world.MaxUser, -1, -2)

	for i := 0; i < 12; i++ {
		ty, payload, ok := readMaybe(t, c)
		if !ok {
			t.Fatal("no MsgSendItem after common mob drop")
		}
		if ty != protocol.MsgSendItem {
			continue
		}
		if place, slot, idx := le16(payload[0:2]), le16(payload[2:4]), le16(payload[4:6]); place != world.ItemPlaceCarry || slot != 0 || idx != uint16(want.Index) {
			t.Fatalf("common drop SendItem = place %d slot %d index %d, want carry/0/%d", place, slot, idx, want.Index)
		}
		for i, effect := range want.Effects {
			o := 6 + i*2
			if payload[o] != effect.Effect || payload[o+1] != effect.Value {
				t.Fatalf("common drop effect %d = %d:%d, want %d:%d", i, payload[o], payload[o+1], effect.Effect, effect.Value)
			}
		}
		return
	}
	t.Fatal("never received MsgSendItem for common mob drop")
}

// TestGrantExpTrainingField covers issue #383: kills from a training-grounds
// generator pay the event-free reward times the field multiplier, but only to
// mortals the field still admits and only while the multiplier is on.
func TestGrantExpTrainingField(t *testing.T) {
	const mobExp, mult = 1000, 6
	field := level.TrainingFieldExpReward(mobExp, 10, 10, classMasterMortal, 0, mult)
	plain := level.SoloExpReward(mobExp, 10, 10, classMasterMortal, 0, level.ExpEvents{})
	if field <= plain {
		t.Fatalf("field reward %d not above plain %d", field, plain)
	}
	tests := []struct {
		name        string
		genIndex    int16
		killerLevel int32
		classMaster uint8
		mult        int64
		want        int64
	}{
		{name: "field generator mortal", genIndex: 0, killerLevel: 10, classMaster: classMasterMortal, mult: mult, want: field},
		{name: "ordinary generator", genIndex: 1, killerLevel: 10, classMaster: classMasterMortal, mult: mult, want: plain},
		{name: "no generator", genIndex: -1, killerLevel: 10, classMaster: classMasterMortal, mult: mult, want: plain},
		{name: "multiplier off", genIndex: 0, killerLevel: 10, classMaster: classMasterMortal, mult: 0, want: plain},
		{name: "stored level 35 is past the field", genIndex: 0, killerLevel: 35, classMaster: classMasterMortal, mult: mult,
			want: level.SoloExpReward(mobExp, 35, 10, classMasterMortal, 0, level.ExpEvents{})},
		{name: "non-mortal", genIndex: 0, killerLevel: 10, classMaster: classMasterArch, mult: mult,
			want: level.SoloExpReward(mobExp, 10, 10, classMasterArch, 0, level.ExpEvents{})},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d, w, killer := mobKilledWorld(t)
			w.RegisterGenerators([]*world.Generator{{TrainingField: true}, {}})
			d.fieldExp = tt.mult
			killer.Level, killer.ClassMaster = tt.killerLevel, tt.classMaster
			killer.Exp = level.NextLevelExp(tt.killerLevel - 1)
			before := killer.Exp
			d.grantExp(w, nil, killer, &world.Entity{Level: 10, Exp: mobExp, GenIndex: tt.genIndex})
			if got := killer.Exp - before; got != tt.want {
				t.Errorf("gain = %d, want %d", got, tt.want)
			}
		})
	}
}

// TestBabyMountLevelUpSendsLegacyText is issue #545: a cria that levels up by a
// kill tells its summoner with the _NN_Mount_Level panel (MobKilled.cpp:312),
// not a MessageBoxOk with the port's local notice code.
func TestBabyMountLevelUpSendsLegacyText(t *testing.T) {
	addr, stop, d, w := startServerWeather(t, newDB(), nil)
	defer stop()
	c := enterWorld(t, addr)
	defer c.Close()

	runInLoop(t, w, func() {
		var owner *world.Entity
		w.ForEachPlayer(func(_ *world.Session, e *world.Entity) { owner = e })
		mount := babyMountItem(2330, 80)
		mount.Effects[1].Effect = 5
		mount.Effects[2].Value = 29 // one kill short of level 6
		owner.Equip[mountEquipSlot] = mount
		killer := &world.Entity{
			ID:          world.MaxUser,
			Clan:        summonClan,
			Summoner:    owner.ID,
			EquipVisual: [world.MaxEquip]uint16{babyMountFaceLo},
		}
		d.growBabyMountOnKill(w, killer, &world.Entity{ID: world.MaxUser + 1, Level: 6})
	})

	panel := false
	for {
		h, p, ok := readMaybeHeader(t, c)
		if !ok {
			t.Fatal("stream went quiet before the mount SendItem")
		}
		switch h.Type {
		case protocol.MsgMessageBoxOk:
			t.Fatalf("got MessageBoxOk %v, want the _NN_Mount_Level panel", p)
		case protocol.MsgMessagePanel:
			if got := cstr(p); got != mountLevel {
				t.Fatalf("panel = %q, want %q", got, mountLevel)
			}
			panel = true
		case protocol.MsgSendItem:
			if !panel {
				t.Fatal("mount SendItem arrived before the _NN_Mount_Level panel")
			}
			return
		}
	}
}

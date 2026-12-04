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

	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/content"
	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/protocol"
	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/world"
)

// bmEntity builds a BM with fixed post-equip flats, so the transform's
// multiplicative deltas are hand-checkable against pTransBonus.
func bmEntity(learned int32) *world.Entity {
	e := &world.Entity{Class: 2, AC: 100, MaxHP: 1000, LearnedSkill: learned}
	e.Equip[0].Index = 21 // the BM body/class item
	return e
}

func TestTransformCostumeVisual(t *testing.T) {
	for value, mesh := range []uint16{22, 23, 24, 25, 32} {
		for _, index := range []int16{0, 4149, 4150, 4175, 4188, 4189} {
			t.Run(fmt.Sprintf("form%d/item%d", value+1, index), func(t *testing.T) {
				e := bmEntity(0)
				e.Equip[12] = world.Item{Index: index, Effects: [3]world.Effect{{Effect: efSanc, Value: 9}}, ExpiresAt: 2000000000}
				before := e.Equip
				baseV, baseA := equipVisual(e)
				e.Affect[0] = world.Affect{Type: 16, Value: uint8(value + 1), Time: 10}
				v, a := equipVisual(e)
				wantV, wantA := baseV, baseA
				wantV[0], wantA[0] = mesh, 0
				if index >= 4150 && index <= 4188 {
					wantV[12], wantA[12] = 0, 0
				}
				if v != wantV || a != wantA {
					t.Fatalf("transformed visual = %v/%v, want %v/%v", v, a, wantV, wantA)
				}
				e.Affect[0] = world.Affect{}
				if v, a := equipVisual(e); v != baseV || a != baseA {
					t.Fatal("removing transform did not restore equipment and glow")
				}
				if e.Equip != before {
					t.Fatal("visual derivation mutated real equipment")
				}
			})
		}
	}
}

func TestTransformCostumeGuard(t *testing.T) {
	for _, class := range []uint8{0, 1, 2, 3} {
		for _, value := range []uint8{0, 1, 6, 200} {
			if class == 2 && value == 1 {
				continue
			}
			e := bmEntity(0)
			e.Class = class
			e.Equip[12] = world.Item{Index: 4150, Effects: [3]world.Effect{{Effect: efSanc, Value: 9}}}
			wantV, wantA := equipVisual(e)
			e.Affect[0] = world.Affect{Type: 16, Value: value, Time: 10}
			if v, a := equipVisual(e); v != wantV || a != wantA {
				t.Errorf("class %d value %d changed equipment appearance", class, value)
			}
		}
	}
}

func TestTransformCostumeChangeRetainsBonuses(t *testing.T) {
	d := New(Config{})
	e := bmEntity(0)
	e.BaseStr = 100
	e.Affect[0] = world.Affect{Type: 16, Value: 2, Time: 10}
	for _, item := range []world.Item{
		{Index: 4150, Effects: [3]world.Effect{{Effect: efStr, Value: 20}}},
		{Index: 4188, Effects: [3]world.Effect{{Effect: efStr, Value: 30}}},
		{},
	} {
		e.Equip[12] = item
		e.EquipVisual, e.EquipAnct = equipVisual(e)
		d.refreshScore(e)
		if e.Str != 100+int16(item.Effects[0].Value) {
			t.Fatalf("costume %d: Str = %d, costume bonus lost", item.Index, e.Str)
		}
		if e.EquipVisual[12] != 0 || e.EquipAnct[12] != 0 || e.Equip[12] != item {
			t.Fatal("costume change did not preserve hidden real equipment")
		}
		data := New(Config{}).createMobFrom(e, 0)
		if data.Equip[0] != 23 || data.Equip[12] != 0 || data.AnctCode[12] != 0 {
			t.Fatal("new observer would see costume instead of transformed appearance")
		}
		e.Affect[0] = world.Affect{}
		v, a := equipVisual(e)
		wantV, wantA := protocol.VisualEquip(itemToSel(item), 12)
		if v[12] != wantV || a[12] != wantA {
			t.Fatal("transform removal restored stale costume")
		}
		e.Affect[0] = world.Affect{Type: 16, Value: 2, Time: 10}
	}
}

func TestApplyTransformScore(t *testing.T) {
	tests := []struct {
		name    string
		value   uint8 // Affect.Value (beast+1)
		level   uint16
		learned int32
		wantPct int32 // AffDamageMultiPct
		wantDam int32 // AffDamage (flat)
		wantAC  int32
		wantHP  int32
		wantRes int16
		wantRun int32
		wantAtt int32
		wantCri int16
		wantVis uint16 // equipVisual slot 0
	}{
		// Lobo learned (bit 0x20000), Level 200: adds Dam10/Hp5/Ac3; dam 120..140
		// →140; AC 98..108 →108 (+8 on 100) +5 flat; HP 100..110 →110 (+100).
		{"lobo learned", 1, 200, learnedWolf, 140, 10, 13, 100, 0, 1, 20, 5, 22},
		// Lobo unlearned: per-beast adds gated off, but the mesh-22 flat +10 dam /
		// +5 AC are NOT gated (Basedef.cpp:4176/4190). dam 110..130 →130; AC
		// 95..105 →105 (+5+5); HP 95..105 →105 (+50).
		{"lobo unlearned", 1, 200, 0, 130, 10, 10, 50, 0, 1, 20, 0, 22},
		// Urso learned (0x80000), Level 100: Hp15/Reg40; dam 80..100 →90; AC
		// 100..110 →105 (+5); HP 125..155 →140 (+400).
		{"urso learned", 2, 100, learnedBear, 90, 0, 5, 400, 40, 0, 40, 0, 23},
		// Astaroth learned (0x200000), Level 0: Dam10/Ac5/Hp5/Reg15; min of every
		// range: dam →110; AC →110 (+10); HP →105 (+50).
		{"astaroth learned level0", 3, 0, learnedAstaroth, 110, 0, 10, 50, 15, 1, 40, 5, 24},
		// Titã (no learned gate), Level 200: Hp5/Ac10; dam 90..110 →110; AC
		// 120..135 →135 (+35); HP 110..115 →115 (+150).
		{"tita", 4, 200, 0, 110, 0, 35, 150, 0, 0, 50, 0, 25},
		// Éden (no learned gate), Level 100: Dam10/Ac5/Hp10/Reg10; dam 115..130
		// →122; AC 115..125 →120 (+20); HP 115..125 →120 (+200).
		{"eden", 5, 100, 0, 122, 0, 20, 200, 10, 3, 40, 6, 32},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := bmEntity(tt.learned)
			e.Affect[0] = world.Affect{Type: 16, Value: tt.value, Level: tt.level, Time: 10}
			applyAffectScore(e)
			if e.AffDamageMultiPct != tt.wantPct {
				t.Errorf("AffDamageMultiPct = %d, want %d", e.AffDamageMultiPct, tt.wantPct)
			}
			if e.AffDamage != tt.wantDam {
				t.Errorf("AffDamage = %d, want %d", e.AffDamage, tt.wantDam)
			}
			if e.AffAC != tt.wantAC {
				t.Errorf("AffAC = %d, want %d", e.AffAC, tt.wantAC)
			}
			if e.AffMaxHP != tt.wantHP {
				t.Errorf("AffMaxHP = %d, want %d", e.AffMaxHP, tt.wantHP)
			}
			for k, r := range e.AffResist {
				if r != tt.wantRes {
					t.Errorf("AffResist[%d] = %d, want %d", k, r, tt.wantRes)
				}
			}
			if e.AffRunSpeed != tt.wantRun || e.AffAttackSpeed != tt.wantAtt || e.AffCritical != tt.wantCri {
				t.Errorf("AffRun/AffAttack/AffCritical = %d/%d/%d, want %d/%d/%d",
					e.AffRunSpeed, e.AffAttackSpeed, e.AffCritical, tt.wantRun, tt.wantAtt, tt.wantCri)
			}
			if v, _ := equipVisual(e); v[0] != tt.wantVis {
				t.Errorf("equipVisual[0] = %d, want %d (beast mesh)", v[0], tt.wantVis)
			}
		})
	}
}

// TestTransformRoundingBelow100 is the issue #394 regression: with a multiplier
// under 100 the legacy truncates X*multi/100, which lands 1 point below the
// delta form X + X*(multi-100)/100. Cases are the Railway capture.
func TestTransformRoundingBelow100(t *testing.T) {
	tests := []struct {
		name          string
		learned       int32
		ac, maxHP     int32
		wantAC, wantH int32 // final AC / MaxHP
	}{
		// Lobo Level 0 unlearned: multi 95. AC 46*95/100 = 43, +5 flat = 48;
		// MaxHP 116*95/100 = 110.
		{"lobo unlearned multi 95", 0, 46, 116, 48, 110},
		// Lobo Level 0 with Coração de Lobo: AC multi 98. 61*98/100 = 59, +5 = 64.
		{"lobo learned ac multi 98", learnedWolf, 61, 116, 64, 116},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := bmEntity(tt.learned)
			e.AC, e.MaxHP = tt.ac, tt.maxHP
			e.Affect[0] = world.Affect{Type: 16, Value: 1, Level: 0, Time: 10}
			applyAffectScore(e)
			if got := e.AC + e.AffAC; got != tt.wantAC {
				t.Errorf("AC = %d, want %d", got, tt.wantAC)
			}
			if got := e.MaxHP + e.AffMaxHP; got != tt.wantH {
				t.Errorf("MaxHP = %d, want %d", got, tt.wantH)
			}
		})
	}
}

// TestTransformMaxHPWithHpAdd is the issue #430 regression: the transform
// multiplies MaxHp already raised by EF_HPADD (Basedef.cpp:3886-3895 runs before
// :4194-4200). Titã Level 200 is HP multi 115; flat 305 with +5% shows 320, and
// ⌊320×115/100⌋ = 368, where the swapped order gives 367.
func TestTransformMaxHPWithHpAdd(t *testing.T) {
	e := bmEntity(0)
	e.MaxHP, e.HpAddPct = 305, 5
	if got := effectiveMaxHP(e); got != 320 {
		t.Fatalf("effectiveMaxHP before = %d, want 320", got)
	}
	e.Affect[0] = world.Affect{Type: 16, Value: 4, Level: 200, Time: 10}
	applyAffectScore(e)
	if got := effectiveMaxHP(e); got != 368 {
		t.Errorf("effectiveMaxHP = %d, want 368 (320*115/100)", got)
	}
}

// TestTransformClassGuard is the issue #21 regression: a Type-16 affect on a
// non-BM (e.g. leaked onto a TransKnight) must neither change the score nor
// render the beast mesh.
func TestTransformClassGuard(t *testing.T) {
	e := bmEntity(learnedWolf)
	e.Class = 0 // TransKnight
	e.Affect[0] = world.Affect{Type: 16, Value: 1, Level: 200, Time: 10}
	applyAffectScore(e)
	if e.AffDamageMultiPct != 100 || e.AffDamage != 0 || e.AffAC != 0 || e.AffMaxHP != 0 {
		t.Errorf("non-BM transform changed the score: pct=%d dam=%d ac=%d hp=%d",
			e.AffDamageMultiPct, e.AffDamage, e.AffAC, e.AffMaxHP)
	}
	if v, _ := equipVisual(e); v[0] != 21 {
		t.Errorf("equipVisual[0] = %d, want the real body item 21 (no beast mesh on a TK)", v[0])
	}
}

// TestTransformOutOfRangeValueInert covers Affect.Value 0 / >5 (corrupt or
// unknown beast): the slot is ignored rather than crashing or half-applying.
func TestTransformOutOfRangeValueInert(t *testing.T) {
	for _, v := range []uint8{0, 6, 200} {
		e := bmEntity(0)
		e.Affect[0] = world.Affect{Type: 16, Value: v, Level: 100, Time: 10}
		applyAffectScore(e)
		if e.AffDamageMultiPct != 100 || e.AffAC != 0 || e.AffMaxHP != 0 {
			t.Errorf("value %d: transform applied, want inert", v)
		}
		if vis, _ := equipVisual(e); vis[0] != 21 {
			t.Errorf("value %d: equipVisual[0] = %d, want 21", v, vis[0])
		}
	}
}

// TestTransformDamageMultiplier checks effectiveDamage applies the DAMAGEMULTI
// percentage over Damage+AffDamage (Basedef.cpp:4654) — and that entities whose
// affect pass never ran (zero-value AffDamageMultiPct) are untouched.
func TestTransformDamageMultiplier(t *testing.T) {
	d := New(Config{Log: slog.New(slog.NewTextHandler(io.Discard, nil))})
	e := &world.Entity{Damage: 200}
	e.AffDamage = 10
	e.AffDamageMultiPct = 140
	if got := d.effectiveDamage(e); got != 294 { // (200+10)*140/100
		t.Errorf("effectiveDamage = %d, want 294", got)
	}
	mob := &world.Entity{Damage: 500} // mob: applyAffectScore never ran, pct == 0
	if got := d.effectiveDamage(mob); got != 500 {
		t.Errorf("mob effectiveDamage = %d, want 500 (zero-value pct must be neutral)", got)
	}
}

// startServerAffectTick is startServerClock plus the dispatcher tick (10ms), so
// the affect sweep runs — the transform-expiry path needs it.
func startServerAffectTick(t *testing.T, persist world.Persistence) (string, func()) {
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
	w.SetTickHandler(10*time.Millisecond, d.Tick)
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

// TestTransformCastBroadcastsMesh drives the cast flow on the wire: a BM
// self-casts a transform skill (66 = Urso, AffectType 16/Value 2) and the
// server must push _MSG_UpdateEquip with the beast mesh 23 in slot 0 — the
// legacy GetCurrentScore+SendScore+SendEquip after the SetAffect
// (_MSG_Attack.cpp:1242-1248).
func TestTransformCastBroadcastsMesh(t *testing.T) {
	db := newDB()
	st := world.CharacterState{
		Slot: 0, Name: "Beast", Class: 2, X: 5, Y: 5,
		HP: 500, MaxHP: 500, MP: 500, MaxMP: 500, Level: 50,
		LearnedSkill: 1 << 18, // skill 66 learned (66%24 = bit 18)
	}
	st.Equip[0] = world.Item{Index: 21}
	st.Equip[12] = world.Item{Index: 4150, Effects: [3]world.Effect{{Effect: efSanc, Value: 9}}}
	db.loadResult = st

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	clock := &atomic.Uint32{}
	clock.Store(serverTime)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	spells := []content.Spell{{Index: 66, ManaSpent: 10, AffectType: 16, AffectValue: 2,
		AffectTime: 600, MaxTarget: 1, Name: "Urso"}}
	d := New(Config{Log: log, Spells: content.NewSkillData(spells)})
	w := world.New(world.Config{GridDim: 16, Now: clock.Load}, log, db, d.Handle)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { _ = w.Serve(ctx, ln); close(done) }()
	defer func() {
		cancel()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Error("server did not stop")
		}
	}()

	c := enterWorld(t, ln.Addr().String())
	defer c.Close()
	observer := enterWorldAs(t, ln.Addr().String(), "tradeb")
	defer observer.Close()

	skillAttackFrame(t, c, serverTime, 1, 66, damSkill) // self-cast (conn 1)

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		ty, payload, ok := readMaybe(t, c)
		if !ok {
			continue
		}
		if ty != protocol.MsgUpdateEquip {
			continue
		}
		if got := binary.LittleEndian.Uint16(payload[0:2]); got != 23 {
			t.Fatalf("post-cast UpdateEquip slot0 = %d, want 23 (Urso mesh)", got)
		}
		if binary.LittleEndian.Uint16(payload[24:26]) != 0 || payload[44] != 0 {
			t.Fatal("post-cast costume visual/glow is still visible")
		}
		assertTransformEquip(t, observer, 1, 23, 0, 0)
		return
	}
	t.Fatal("transform cast landed but no UpdateEquip mesh broadcast was sent")
}

// TestTransformExpiryRevertsMesh drives the wire flow: a BM enters the world
// with a nearly-expired persisted transform; when the affect sweep zeroes it,
// the server must broadcast _MSG_UpdateEquip with the REAL body item back in
// slot 0 (the legacy FaceChange → SendEquip revert, Server.cpp:5836-5886).
func TestTransformExpiryRevertsMesh(t *testing.T) {
	db := newDB()
	st := world.CharacterState{
		Slot: 0, Name: "Beast", Class: 2, X: 2100, Y: 2100,
		HP: 500, MaxHP: 500, Level: 50,
		Affects: []world.Affect{{Type: 16, Value: 2, Level: 100, Time: 1}},
	}
	st.Equip[0] = world.Item{Index: 21}
	st.Equip[12] = world.Item{Index: 4188, Effects: [3]world.Effect{{Effect: efSanc, Value: 9}}}
	db.loadResult = st
	addr, stop := startServerAffectTick(t, db)
	defer stop()

	c := enterWorld(t, addr)
	defer c.Close()
	observer := enterWorldAs(t, addr, "tradeb")
	defer observer.Close()

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		ty, payload, ok := readMaybe(t, c)
		if !ok {
			continue
		}
		if ty != protocol.MsgUpdateEquip {
			continue
		}
		if got := binary.LittleEndian.Uint16(payload[0:2]); got != 21 {
			t.Fatalf("post-expiry UpdateEquip slot0 = %d, want 21 (reverted body item)", got)
		}
		wantV, wantA := protocol.VisualEquip(itemToSel(st.Equip[12]), 12)
		if binary.LittleEndian.Uint16(payload[24:26]) != wantV || payload[44] != wantA {
			t.Fatal("expiry did not restore costume visual/glow")
		}
		assertTransformEquip(t, observer, 1, 21, wantV, wantA)
		return
	}
	t.Fatal("transform expired but no UpdateEquip revert was broadcast")
}

func assertTransformEquip(t *testing.T, c net.Conn, id, mesh, costume uint16, glow uint8) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		h, body, ok := readMaybeHeader(t, c)
		if !ok || h.Type != protocol.MsgUpdateEquip || h.ID != id {
			continue
		}
		if len(body) != 48 || binary.LittleEndian.Uint16(body[:2]) != mesh || binary.LittleEndian.Uint16(body[24:26]) != costume || body[44] != glow {
			t.Fatalf("unexpected transform UpdateEquip: %x", body)
		}
		return
	}
	t.Fatal("missing transform UpdateEquip")
}

func TestTransformCostumePersistedLoginAndNewObserver(t *testing.T) {
	db := newDB()
	st := world.CharacterState{
		Slot: 0, Name: "Beast", Class: 2, X: 2100, Y: 2100,
		HP: 500, MaxHP: 500, Level: 50,
		Affects: []world.Affect{{Type: 16, Value: 5, Level: 100, Time: 100}},
	}
	st.Equip[0] = world.Item{Index: 21}
	st.Equip[12] = world.Item{Index: 4150, Effects: [3]world.Effect{{Effect: efSanc, Value: 9}}}
	db.loadResult = st
	addr, stop := startServer(t, db)
	defer stop()
	c := enterWorld(t, addr)
	defer c.Close()
	assertCreate := func(c net.Conn) {
		t.Helper()
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			h, body, ok := readMaybeHeaderRaw(t, c)
			if !ok || h.Type != protocol.MsgCreateMob || len(body) < 190 || binary.LittleEndian.Uint16(body[4:6]) != 1 {
				continue
			}
			if binary.LittleEndian.Uint16(body[22:24]) != 32 || binary.LittleEndian.Uint16(body[46:48]) != 0 || body[186] != 0 {
				t.Fatalf("persisted transform CreateMob has wrong body/costume: %x", body)
			}
			return
		}
		t.Fatal("missing transformed CreateMob")
	}
	assertCreate(c)
	observer := enterWorldAs(t, addr, "tradeb")
	defer observer.Close()
	assertCreate(observer)
}

// TestTransformPersistedLoginSnapshotMesh: a BM that logs in with a live
// transform gets the beast mesh in its own login snapshot (Equip[0].sIndex at
// MOB@140), since the runtime builds its hero from it; a BM without the affect
// keeps its face. The saved body item is never rewritten.
func TestTransformPersistedLoginSnapshotMesh(t *testing.T) {
	for _, tt := range []struct {
		name    string
		affects []world.Affect
		want    uint16
	}{
		{"wolf", []world.Affect{{Type: 16, Value: 1, Level: 100, Time: 100}}, 22},
		{"eden", []world.Affect{{Type: 16, Value: 5, Level: 100, Time: 100}}, 32},
		{"no transform", nil, 21},
	} {
		t.Run(tt.name, func(t *testing.T) {
			db := newDB()
			st := world.CharacterState{Slot: 0, Name: "Beast", Class: 2, X: 2100, Y: 2100,
				HP: 500, MaxHP: 500, Level: 50, Affects: tt.affects}
			st.Equip[0] = world.Item{Index: 21}
			db.loadResult = st
			tmpl := make([]byte, content.BaseMobSize)
			addr, stop := startServerBaseMobs(t, db, map[int][]byte{2: tmpl})
			defer stop()
			c := loginAndSelect(t, addr)
			defer c.Close()
			body := protocol.MsgCharacterLoginBody{Slot: 0}
			send(t, c, protocol.MsgCharacterLogin, body.Encode())
			ty, payload := read(t, c)
			if ty != protocol.MsgCNFCharacterLogin {
				t.Fatalf("got %#x, want CNFCharacterLogin", ty)
			}
			if got := binary.LittleEndian.Uint16(payload[4+140:]); got != tt.want {
				t.Fatalf("snapshot Equip[0] = %d, want %d", got, tt.want)
			}
			if db.loadResult.Equip[0].Index != 21 {
				t.Fatalf("saved body item rewritten to %d", db.loadResult.Equip[0].Index)
			}
		})
	}
}

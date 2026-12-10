package handler

import (
	"testing"

	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/content"
	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/protocol"
	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/refine"
	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/rng"
	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/world"
)

const (
	goldDragonTestWeapon = 900
	goldDragonTestReqLvl = 40
)

// TestGoldDragonRouting: o Dragao_Dourado de Armia tem o byte MOB.Merchant 4;
// NPCs de outros casos não caem nele.
func TestGoldDragonRouting(t *testing.T) {
	_, _, w, _ := startKefraServer(t, perzenDB(0))
	for _, tt := range []struct {
		tmpl string
		want bool
	}{{"Dragao_Dourado", true}, {"Cap.Explor", false}, {"GodGovernment", false}, {"Sobrevivente", false}} {
		runInLoop(t, w, func() {
			id := w.SpawnMob(npcTemplate(t, tt.tmpl), 20, 20)
			if id < world.MaxUser {
				t.Fatal("spawn failed")
			}
			if got := isGoldDragonNPC(w.Entity(id)); got != tt.want {
				t.Errorf("isGoldDragonNPC(%s) = %v, want %v", tt.tmpl, got, tt.want)
			}
		})
	}
}

// goldDragonCrystalBag põe os sete cristais 421..427 a partir do slot 10.
func goldDragonCrystalBag(e *world.Entity) {
	for k := 0; k < goldDragonCrystals; k++ {
		e.Carry[10+k] = world.Item{Index: int16(goldDragonCrystalFirst + k)}
	}
}

// TestGoldDragonEnchantCheck: as recusas do encanto na ordem do legado
// (_MSG_Quest.cpp:1562-1576, casos DD-02/DD-03).
func TestGoldDragonEnchantCheck(t *testing.T) {
	plain := world.Item{Index: goldDragonTestWeapon}
	refined := world.Item{Index: goldDragonTestWeapon, Effects: [3]world.Effect{{Effect: efSanc, Value: 1}}}
	tests := []struct {
		name     string
		crystals bool
		drop     int // índice de cristal retirado (-1 = nenhum)
		weapon   world.Item
		want     string
	}{
		{name: "DD-01 pode encantar", crystals: true, drop: -1, weapon: plain, want: ""},
		{name: "DD-02 arma +1", crystals: true, drop: -1, weapon: refined, want: msgOnlyNormalWeapons},
		{name: "DD-03 sem arma", crystals: true, drop: -1, want: msgEquipWeaponToEnchant},
		{name: "falta o 427", crystals: true, drop: 6, weapon: plain, want: msgGather7Crystals},
		{name: "sem cristais e sem arma", want: msgGather7Crystals},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := &world.Entity{}
			if tt.crystals {
				goldDragonCrystalBag(e)
				if tt.drop >= 0 {
					e.Carry[10+tt.drop] = world.Item{}
				}
			}
			// Um cristal repetido não conta duas vezes: o slot guardado é o primeiro.
			e.Carry[30] = world.Item{Index: goldDragonCrystalFirst}
			e.Equip[goldDragonWeaponSlot] = tt.weapon
			slots, got := goldDragonEnchantCheck(e)
			if got != tt.want {
				t.Errorf("refusal = %q, want %q", got, tt.want)
			}
			if tt.crystals && slots[0] != 10 {
				t.Errorf("crystal 421 slot = %d, want 10", slots[0])
			}
		})
	}
}

// TestGoldDragonEnchant: DD-01 de ponta a ponta com rand() semeado. Os efeitos
// esperados vêm de SetItemBonus(arma, 25*7/10 + ReqLvl, 1, 0) sobre a arma
// zerada, na mesma sequência do LCG; as recusas não consomem nada.
func TestGoldDragonEnchant(t *testing.T) {
	addr, d, w, _ := startKefraServer(t, perzenDB(0))
	c := enterWorld(t, addr)
	defer c.Close()
	var npc int
	runInLoop(t, w, func() {
		npc = w.SpawnMob(npcTemplate(t, "Dragao_Dourado"), 6, 6)
		d.itemReqs = map[int]content.ItemReq{goldDragonTestWeapon: {Lvl: goldDragonTestReqLvl}}
		d.itemPos = map[int]int{goldDragonTestWeapon: 64}
	})

	old := [3]world.Effect{{Effect: 59, Value: 7}, {Effect: 26, Value: 3}, {Effect: 2, Value: 9}}
	tests := []struct {
		name    string
		seed    uint32
		sanc    bool
		weapon  bool
		enchant bool
	}{
		{name: "DD-01 seed 1", seed: 1, weapon: true, enchant: true},
		{name: "DD-01 seed 12345", seed: 12345, weapon: true, enchant: true},
		{name: "DD-02 arma refinada", seed: 1, weapon: true, sanc: true},
		{name: "DD-03 sem arma", seed: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			runInLoop(t, w, func() {
				s, e := w.SessionByName("Hero")
				e.Carry = [world.MaxCarry]world.Item{}
				goldDragonCrystalBag(e)
				e.Equip[goldDragonWeaponSlot] = world.Item{}
				if tt.weapon {
					e.Equip[goldDragonWeaponSlot] = world.Item{Index: goldDragonTestWeapon, Effects: old}
					if tt.sanc {
						e.Equip[goldDragonWeaponSlot].Effects[0] = world.Effect{Effect: efSanc, Value: 1}
					}
				}
				before := e.Equip[goldDragonWeaponSlot]
				*w.Rand() = *rng.NewSeeded(tt.seed)
				ref := rng.NewSeeded(tt.seed)
				want := world.Item{Index: goldDragonTestWeapon}
				if tt.enchant {
					refine.ItemBonus(&want, 17+goldDragonTestReqLvl, true, 0, d.bonusItem(goldDragonTestWeapon), ref.Rand)
				}
				says := w.SentOfType(s, protocol.MsgMessageChat)
				panels := w.SentOfType(s, protocol.MsgMessagePanel)
				motions := w.SentOfType(s, protocol.MsgMotion)

				d.quest(w, s, protocol.Header{}, protocol.EncodeStandardParm2(int32(npc), 0))

				if got := w.SentOfType(s, protocol.MsgMessageChat) - says; got != 1 {
					t.Errorf("NPC lines = %d, want 1", got)
				}
				if !tt.enchant {
					if e.Equip[goldDragonWeaponSlot] != before {
						t.Errorf("weapon changed on refusal: %+v", e.Equip[goldDragonWeaponSlot])
					}
					if e.Carry[10].Index != goldDragonCrystalFirst {
						t.Error("crystals consumed on refusal")
					}
					if w.Rand().Rand() != ref.Rand() {
						t.Error("refusal drew rand()")
					}
					return
				}
				if e.Equip[goldDragonWeaponSlot] != want {
					t.Errorf("weapon = %+v, want %+v", e.Equip[goldDragonWeaponSlot], want)
				}
				if w.Rand().Rand() != ref.Rand() {
					t.Error("rand() call count differs from SetItemBonus")
				}
				for k := 0; k < goldDragonCrystals; k++ {
					if e.Carry[10+k].Index != 0 {
						t.Errorf("crystal slot %d not consumed", 10+k)
					}
				}
				if got := w.SentOfType(s, protocol.MsgMessagePanel) - panels; got != 1 {
					t.Errorf("panels = %d, want 1", got)
				}
				if got := w.SentOfType(s, protocol.MsgMotion) - motions; got != 1 {
					t.Errorf("motions = %d, want 1", got)
				}
			})
		})
	}
}

// TestGoldDragonTreasureMap: CombineTreasureMap (Server.cpp:9337-9435). As seis
// peças na grade somem; peças avulsas viram 485 mantendo os efeitos.
func TestGoldDragonTreasureMap(t *testing.T) {
	addr, d, w, _ := startKefraServer(t, perzenDB(0))
	c := enterWorld(t, addr)
	defer c.Close()
	var npc int
	runInLoop(t, w, func() { npc = w.SpawnMob(npcTemplate(t, "Dragao_Dourado"), 6, 6) })

	runInLoop(t, w, func() {
		s, e := w.SessionByName("Hero")
		e.Carry = [world.MaxCarry]world.Item{}
		for k, off := range treasureMapOffsets {
			e.Carry[2+off] = world.Item{Index: int16(treasureMapFirst + k)}
		}
		e.Carry[40] = world.Item{Index: treasureMapFirst} // peça extra: fica
		panels := w.SentOfType(s, protocol.MsgMessagePanel)
		d.quest(w, s, protocol.Header{}, protocol.EncodeStandardParm2(int32(npc), 0))
		for _, off := range treasureMapOffsets {
			if e.Carry[2+off].Index != 0 {
				t.Errorf("piece at %d not consumed", 2+off)
			}
		}
		if e.Carry[40].Index != treasureMapFirst {
			t.Errorf("extra piece = %d, want kept", e.Carry[40].Index)
		}
		if got := w.SentOfType(s, protocol.MsgMessagePanel) - panels; got != 1 {
			t.Errorf("panels = %d, want 1", got)
		}
	})

	runInLoop(t, w, func() {
		s, e := w.SessionByName("Hero")
		e.Carry = [world.MaxCarry]world.Item{}
		// Grade quebrada: o 790 não está em i+9.
		e.Carry[0] = world.Item{Index: 788, Effects: [3]world.Effect{{Effect: 1, Value: 2}}}
		e.Carry[1] = world.Item{Index: 789}
		e.Carry[5] = world.Item{Index: 790}
		says := w.SentOfType(s, protocol.MsgMessageChat)
		d.quest(w, s, protocol.Header{}, protocol.EncodeStandardParm2(int32(npc), 0))
		want := world.Item{Index: treasureMapLeftover, Effects: [3]world.Effect{{Effect: 1, Value: 2}}}
		if e.Carry[0] != want {
			t.Errorf("Carry[0] = %+v, want %+v", e.Carry[0], want)
		}
		if e.Carry[1].Index != treasureMapLeftover || e.Carry[5].Index != treasureMapLeftover {
			t.Errorf("loose pieces = %d/%d, want 485", e.Carry[1].Index, e.Carry[5].Index)
		}
		if got := w.SentOfType(s, protocol.MsgMessageChat) - says; got != 0 {
			t.Errorf("NPC lines = %d, want 0 (the map branch ends the case)", got)
		}
	})
}

// TestGoldDragonTreasurePrize: o sorteio contra Rate[0..4], incluindo o quirk
// do 2º limiar lido de g_pTreasure[slot] (_MSG_Quest.cpp:1516, caso DD-05).
func TestGoldDragonTreasurePrize(t *testing.T) {
	d := &Dispatcher{}
	tr := treasureEntry{Source: 3000, Rate: [5]int16{100, 300, 600, 800, 900}}
	for k := range tr.Target {
		tr.Target[k] = world.Item{Index: int16(5000 + k)}
	}
	d.treasures[0] = tr
	d.treasures[2] = treasureEntry{Rate: [5]int16{0, 500}}
	tests := []struct {
		name       string
		slot, roll int
		want       int16
	}{
		{name: "1º limiar", slot: 0, roll: 99, want: 5000},
		{name: "2º limiar pela própria entrada (slot 0)", slot: 0, roll: 299, want: 5001},
		{name: "slot 2 lê Rate[1] da entrada 2", slot: 2, roll: 450, want: 5001},
		{name: "slot 1 tem Rate[1] 0: cai no 3º", slot: 1, roll: 200, want: 5002},
		{name: "slot fora da tabela: 2º limiar 0", slot: 20, roll: 150, want: 5002},
		{name: "4º limiar", slot: 0, roll: 799, want: 5003},
		{name: "5º limiar", slot: 0, roll: 899, want: 5004},
		{name: "sem prêmio", slot: 0, roll: 900, want: 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := d.treasurePrize(&d.treasures[0], tt.slot, tt.roll); got.Index != tt.want {
				t.Errorf("prize = %d, want %d", got.Index, tt.want)
			}
		})
	}
}

// TestGoldDragonTreasure: a troca pela tabela. Com a tabela zerada do
// gameconfig (DD-04) a fonte fica e o clique cai no encanto; configurada
// (DD-05), a fonte é consumida e o rand() % 1000 decide.
func TestGoldDragonTreasure(t *testing.T) {
	addr, d, w, _ := startKefraServer(t, perzenDB(0))
	c := enterWorld(t, addr)
	defer c.Close()
	var npc int
	runInLoop(t, w, func() { npc = w.SpawnMob(npcTemplate(t, "Dragao_Dourado"), 6, 6) })

	const source = 3000
	tests := []struct {
		name      string
		table     bool
		rate0     int16
		wantSrc   bool
		wantPrize int16
	}{
		{name: "DD-04 tabela vazia", wantSrc: true},
		{name: "DD-05 prêmio", table: true, rate0: 1000, wantPrize: 5000},
		{name: "DD-05 próxima chance", table: true, rate0: 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			runInLoop(t, w, func() {
				s, e := w.SessionByName("Hero")
				e.Carry = [world.MaxCarry]world.Item{}
				e.Carry[3] = world.Item{Index: source}
				d.treasures = [8]treasureEntry{}
				if tt.table {
					d.treasures[1] = treasureEntry{Source: source, Rate: [5]int16{tt.rate0}}
					d.treasures[1].Target[0] = world.Item{Index: 5000}
				}
				*w.Rand() = *rng.NewSeeded(1)
				ref := rng.NewSeeded(1)
				says := w.SentOfType(s, protocol.MsgMessageChat)

				d.quest(w, s, protocol.Header{}, protocol.EncodeStandardParm2(int32(npc), 0))

				if got := e.Carry[3].Index == source; got != tt.wantSrc {
					t.Errorf("source kept = %v, want %v", got, tt.wantSrc)
				}
				prize := int16(0)
				for _, it := range e.Carry {
					if it.Index == 5000 {
						prize = it.Index
					}
				}
				if prize != tt.wantPrize {
					t.Errorf("prize = %d, want %d", prize, tt.wantPrize)
				}
				if got := w.SentOfType(s, protocol.MsgMessageChat) - says; got != 1 {
					t.Errorf("NPC lines = %d, want 1", got)
				}
				// Um único rand() % 1000 quando a fonte casa; nenhum sem tabela.
				if tt.table {
					ref.Rand()
				}
				if w.Rand().Rand() != ref.Rand() {
					t.Error("rand() call count mismatch")
				}
			})
		})
	}
}

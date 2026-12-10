package handler

import (
	"testing"

	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/content"
	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/protocol"
	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/refine"
	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/world"
)

// Items of the risk branches (issue #483), as the RF-12..RF-14 captures used them.
const (
	itemCelestialAxe = 1005 // Machado_Vanaheim, EF_MOBTYPE 3
	itemSealed       = 1234
	itemEarring      = 591 // Brinco_de_Athena, nPos 256
	celestialSlot    = 6
)

// refinedItem is an item whose refine level sits in an EF_SANC pair in slot 0.
func refinedItem(index int16, level int) world.Item {
	it := world.Item{Index: index, Effects: [3]world.Effect{{Effect: efSanc}}}
	refine.Set(&it, level, 0)
	return it
}

// seekRand burns rand() calls on the world's RNG until the NEXT raw rand()
// satisfies want, so a test can force a branch's single roll either way.
func seekRand(t *testing.T, w *world.World, want func(raw int) bool) {
	t.Helper()
	for range 10000 {
		probe := *w.Rand()
		if want(probe.Rand()) {
			return
		}
		w.Rand().Rand()
	}
	t.Fatal("no rand() in reach satisfies the roll")
}

func TestRefineRiskBranches(t *testing.T) {
	foldedPass := func(rate int) func(int) bool {
		return func(raw int) bool {
			v := raw % riskRollModulo
			if v > riskFoldAbove {
				v -= riskFoldAmount
			}
			return v <= rate
		}
	}
	not := func(f func(int) bool) func(int) bool { return func(raw int) bool { return !f(raw) } }
	earringPass := func(raw int) bool { return raw%earringRollRange <= earringRate }

	cases := []struct {
		name      string
		dust      int16
		place     int
		slot      int
		item      world.Item
		roll      func(raw int) bool // nil = no roll expected
		wantItem  world.Item
		wantRands int
		wantDust  bool // the dust is consumed
	}{
		{
			name: "celestial +8 succeeds to +9", dust: itemPoeiraLac,
			place: world.ItemPlaceEquip, slot: celestialSlot, item: refinedItem(itemCelestialAxe, 8),
			roll: foldedPass(70), wantItem: refinedItem(itemCelestialAxe, 9), wantRands: 1, wantDust: true,
		},
		{
			name: "celestial +8 fails back to +0", dust: itemPoeiraLac,
			place: world.ItemPlaceEquip, slot: celestialSlot, item: refinedItem(itemCelestialAxe, 8),
			roll: not(foldedPass(70)), wantItem: refinedItem(itemCelestialAxe, 0), wantRands: 1, wantDust: true,
		},
		{
			name: "celestial +14 succeeds to +15 and drops the gem", dust: itemPoeiraLac,
			place: world.ItemPlaceEquip, slot: celestialSlot,
			item: func() world.Item { it := refinedItem(itemCelestialAxe, 14); refine.Set(&it, 14, 2); return it }(),
			roll: foldedPass(5), wantItem: refinedItem(itemCelestialAxe, 15), wantRands: 1, wantDust: true,
		},
		{
			name: "celestial +15 is refused without a roll", dust: itemPoeiraLac,
			place: world.ItemPlaceEquip, slot: celestialSlot, item: refinedItem(itemCelestialAxe, 15),
			wantItem: refinedItem(itemCelestialAxe, 15),
		},
		{
			name: "celestial +0 bootstraps and rolls the celestial table", dust: itemPoeiraOri,
			place: world.ItemPlaceEquip, slot: celestialSlot, item: world.Item{Index: itemCelestialAxe},
			roll: foldedPass(100), wantItem: refinedItem(itemCelestialAxe, 1), wantRands: 1, wantDust: true,
		},
		{
			name: "sealed +8 succeeds to +9", dust: itemPoeiraLac,
			place: world.ItemPlaceCarry, slot: 1, item: refinedItem(itemSealed, 8),
			roll: foldedPass(70), wantItem: refinedItem(itemSealed, 9), wantRands: 1, wantDust: true,
		},
		{
			name: "sealed +8 fails and is destroyed", dust: itemPoeiraLac,
			place: world.ItemPlaceCarry, slot: 1, item: refinedItem(itemSealed, 8),
			roll: not(foldedPass(70)), wantItem: world.Item{}, wantRands: 1, wantDust: true,
		},
		{
			name: "sealed +9 is refused without a roll", dust: itemPoeiraLac,
			place: world.ItemPlaceCarry, slot: 1, item: refinedItem(itemSealed, 9),
			wantItem: refinedItem(itemSealed, 9),
		},
		{
			name: "earring +9 succeeds to +10", dust: itemPoeiraLac,
			place: world.ItemPlaceEquip, slot: earringSlot, item: refinedItem(itemEarring, 9),
			roll: earringPass, wantItem: refinedItem(itemEarring, 10), wantRands: 1, wantDust: true,
		},
		{
			name: "earring +9 fails and is destroyed", dust: itemPoeiraLac,
			place: world.ItemPlaceEquip, slot: earringSlot, item: refinedItem(itemEarring, 9),
			roll: not(earringPass), wantItem: world.Item{}, wantRands: 1, wantDust: true,
		},
		{
			name: "earring +14 succeeds to +15", dust: itemLacto100,
			place: world.ItemPlaceEquip, slot: earringSlot, item: refinedItem(itemEarring, 14),
			roll: earringPass, wantItem: refinedItem(itemEarring, 15), wantRands: 1, wantDust: true,
		},
		{
			name: "earring +14 fails and is destroyed", dust: itemPoeiraLac,
			place: world.ItemPlaceEquip, slot: earringSlot, item: refinedItem(itemEarring, 14),
			roll: not(earringPass), wantItem: world.Item{}, wantRands: 1, wantDust: true,
		},
		{
			// The earring branch needs Equip[8]: anywhere else the +9 wall refuses.
			name: "earring +9 outside Equip[8] hits the +9 wall", dust: itemPoeiraLac,
			place: world.ItemPlaceEquip, slot: earringSlot + 1, item: refinedItem(itemEarring, 9),
			wantItem: refinedItem(itemEarring, 9),
		},
		{
			name: "earring +15 hits the standard wall", dust: itemPoeiraLac,
			place: world.ItemPlaceEquip, slot: earringSlot, item: refinedItem(itemEarring, 15),
			wantItem: refinedItem(itemEarring, 15),
		},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			f := newRefineFixture(t, alwaysRate(100), map[int][]content.BaseEffect{
				itemCelestialAxe: {{Eff: efMobType, Val: mobTypeCelestial}},
			})
			f.d.itemPos = map[int]int{itemEarring: earringNPos}
			dst := f.d.itemSlot(f.w, f.s, f.e, tt.place, tt.slot)
			*dst = tt.item
			if tt.roll != nil {
				seekRand(t, f.w, tt.roll)
			}
			before := *f.w.Rand()

			f.e.Carry[0] = world.Item{Index: tt.dust}
			body := protocol.MsgUseItemBody{
				SourType: world.ItemPlaceCarry, SourPos: 0,
				DestType: int32(tt.place), DestPos: int32(tt.slot),
			}
			f.d.refineItem(f.w, f.s, f.e, body, 0, f.d.itemVolatiles[int(tt.dust)])

			if *dst != tt.wantItem {
				t.Errorf("item = %+v, want %+v", *dst, tt.wantItem)
			}
			if got := f.e.Carry[0].Empty(); got != tt.wantDust {
				t.Errorf("dust consumed = %v, want %v", got, tt.wantDust)
			}
			// Exactly wantRands rand() calls: replay them on a copy of the stream
			// taken before the refine and compare the states.
			for range tt.wantRands {
				before.Rand()
			}
			if *f.w.Rand() != before {
				t.Errorf("the refine drew a different number of rand() than %d", tt.wantRands)
			}
			if got := f.w.SentOfType(f.s, protocol.MsgMessagePanel); got != 1 {
				t.Errorf("message panels = %d, want 1", got)
			}
			wantMotions := uint32(0)
			if tt.wantDust {
				wantMotions = 1
			}
			if got := f.w.SentOfType(f.s, protocol.MsgMotion); got != wantMotions {
				t.Errorf("motions = %d, want %d", got, wantMotions)
			}
		})
	}
}

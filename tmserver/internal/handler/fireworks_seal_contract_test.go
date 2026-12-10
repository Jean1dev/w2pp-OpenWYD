package handler

import (
	"testing"

	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/protocol"
	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/world"
)

const (
	itemFireworks       = 1728
	itemSeloDasAlmas    = 3443
	itemContractKnight  = 436 // Vol 41: Evock 0, Clan 7 only
	itemContractAkelon  = 445 // any index works; the test maps it to Vol 46 (Evock 5, Clan 8)
	itemContractTopVol  = 446 // mapped to Vol 49, the last contract
	itemUnmappedToolVol = 447 // mapped to Vol 50, past the contract range
)

// TestUseFireworksSealContract drives _MSG_UseItem through the real
// EF_VOLATILE route for the three families of issue #479 and checks the legacy
// outcome of each (_MSG_UseItem.cpp:1709-1723, 1872-1917, 5788-5820): what the
// carry slot holds afterwards, how many message panels / motions / MessageBoxOk
// went out, and whether rand() was drawn.
func TestUseFireworksSealContract(t *testing.T) {
	addr, d, w, _ := startKefraServer(t, perzenDB(0))
	c := enterWorld(t, addr)
	defer c.Close()

	tests := []struct {
		name        string
		item        int16
		amount      uint8 // EF_AMOUNT; 0 = a single unit
		effect0     uint8 // Effects[0].Effect when amount is 0 (a filled seal)
		clan        uint8
		classMaster uint8
		wantCarry   int16
		wantAmount  int
		wantPanels  uint32
		wantMotions uint32
		wantBoxes   uint32 // MessageBoxOk: the generic NoticeCantUseHere
		wantRand    bool
	}{
		{name: "UI-17 fireworks x10 loses one", item: itemFireworks, amount: 10, wantCarry: itemFireworks, wantAmount: 9, wantMotions: 1, wantRand: true},
		{name: "last firework empties the slot", item: itemFireworks, wantMotions: 1, wantRand: true},
		{name: "UI-15 Hekalotia contract with Clan 8", item: itemContractKnight, clan: clanAkelonia, wantCarry: itemContractKnight, wantAmount: 1, wantPanels: 1},
		{name: "Akelonia contract with Clan 7", item: itemContractAkelon, clan: clanHekalotia, wantCarry: itemContractAkelon, wantAmount: 1, wantPanels: 1},
		{name: "contract without kingdom", item: itemContractKnight, wantCarry: itemContractKnight, wantAmount: 1, wantPanels: 1},
		{name: "own kingdom outside the castle war", item: itemContractKnight, clan: clanHekalotia, wantCarry: itemContractKnight, wantAmount: 1, wantPanels: 1},
		{name: "last contract Vol 49 with Clan 8", item: itemContractTopVol, clan: clanAkelonia, wantCarry: itemContractTopVol, wantAmount: 1, wantPanels: 1},
		{name: "Vol 50 is not a contract", item: itemUnmappedToolVol, clan: clanHekalotia, wantCarry: itemUnmappedToolVol, wantAmount: 1, wantBoxes: 1},
		{name: "UI-12 empty seal on a Celestial", item: itemSeloDasAlmas, classMaster: classMasterCelestial, wantCarry: itemSeloDasAlmas, wantAmount: 1, wantPanels: 1},
		{name: "empty seal on a Mortal", item: itemSeloDasAlmas, classMaster: classMasterMortal, wantCarry: itemSeloDasAlmas, wantAmount: 1, wantPanels: 1},
		{name: "empty seal on a Sub-Celestial awaits the capsule", item: itemSeloDasAlmas, classMaster: classMasterSCelestial, wantCarry: itemSeloDasAlmas, wantAmount: 1, wantBoxes: 1},
		{name: "filled seal is a silent no-op", item: itemSeloDasAlmas, effect0: 1, classMaster: classMasterSCelestial, wantCarry: itemSeloDasAlmas, wantAmount: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			runInLoop(t, w, func() {
				d.itemVolatiles = map[int]int{
					itemFireworks:       volFireworks,
					itemSeloDasAlmas:    volSeloDasAlmas,
					itemContractKnight:  volKingdomContractLo,
					itemContractAkelon:  volKingdomContractLo + kingdomContractRedLow,
					itemContractTopVol:  volKingdomContractHi,
					itemUnmappedToolVol: volKingdomContractHi + 1,
				}
				s, e := w.SessionByName("Hero")
				e.Clan, e.ClassMaster = tt.clan, tt.classMaster
				e.Carry = [world.MaxCarry]world.Item{}
				e.Carry[0] = world.Item{Index: tt.item}
				switch {
				case tt.amount != 0:
					e.Carry[0].Effects[0] = world.Effect{Effect: efAmount, Value: tt.amount}
				case tt.effect0 != 0:
					e.Carry[0].Effects[0] = world.Effect{Effect: tt.effect0, Value: 1}
				}
				panels := w.SentOfType(s, protocol.MsgMessagePanel)
				motions := w.SentOfType(s, protocol.MsgMotion)
				boxes := w.SentOfType(s, protocol.MsgMessageBoxOk)
				next := *w.Rand() // a copy: its next draw is what the handler would see

				body := protocol.MsgUseItemBody{SourType: world.ItemPlaceCarry, SourPos: 0}
				d.useItem(w, s, protocol.Header{}, body.Encode())

				if e.Carry[0].Index != tt.wantCarry {
					t.Errorf("Carry[0] = %d, want %d", e.Carry[0].Index, tt.wantCarry)
				}
				if tt.wantCarry != 0 {
					if got := itemAmount(e.Carry[0]); got != tt.wantAmount {
						t.Errorf("amount = %d, want %d", got, tt.wantAmount)
					}
				}
				if got := w.SentOfType(s, protocol.MsgMessagePanel) - panels; got != tt.wantPanels {
					t.Errorf("message panels = %d, want %d", got, tt.wantPanels)
				}
				if got := w.SentOfType(s, protocol.MsgMotion) - motions; got != tt.wantMotions {
					t.Errorf("motions = %d, want %d", got, tt.wantMotions)
				}
				if got := w.SentOfType(s, protocol.MsgMessageBoxOk) - boxes; got != tt.wantBoxes {
					t.Errorf("MessageBoxOk = %d, want %d", got, tt.wantBoxes)
				}
				// One rand() drawn iff the legacy draws one: the copy, advanced by
				// that many draws, must agree with the world's generator.
				if tt.wantRand {
					next.Rand()
				}
				if got, want := w.Rand().Rand(), next.Rand(); got != want {
					t.Errorf("rand() drawn = %v mismatch: world next %d, want %d", tt.wantRand, got, want)
				}
			})
		})
	}
}

// TestKingdomContractMessages pins which Language.txt text each contract case
// sends (_MSG_UseItem.cpp:1876-1903): the kingdom refusals before the castle-war
// one, the Evock split at 5.
func TestKingdomContractMessages(t *testing.T) {
	tests := []struct {
		name string
		vol  int
		clan uint8
		want string
	}{
		{"no kingdom", volKingdomContractLo, 0, onlySameKingdom},
		{"Evock 4 with Clan 8", volKingdomContractLo + 4, clanAkelonia, onlySameKingdom},
		{"Evock 5 with Clan 7", volKingdomContractLo + 5, clanHekalotia, onlySameKingdom},
		{"Evock 4 with Clan 7", volKingdomContractLo + 4, clanHekalotia, onlyWhenCastleWar},
		{"Evock 5 with Clan 8", volKingdomContractLo + 5, clanAkelonia, onlyWhenCastleWar},
		{"Evock 8 with Clan 8", volKingdomContractHi, clanAkelonia, onlyWhenCastleWar},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := kingdomContractRefusal(tt.vol, tt.clan); got != tt.want {
				t.Errorf("refusal = %q, want %q", got, tt.want)
			}
		})
	}
}

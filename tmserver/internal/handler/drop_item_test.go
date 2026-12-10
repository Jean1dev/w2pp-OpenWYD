package handler

import (
	"testing"

	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/protocol"
	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/world"
)

// TestDropItemGate covers issue #487: the legacy isDropItem gate
// (_MSG_DropItem.cpp:52-53). With it off — the reference "DropItem 0" and this
// port's default — MSG_DropItem changes nothing: the item stays in the
// inventory, nothing lands on the floor and no CNFDropItem is sent. The guards
// before the gate still run: autotrade still answers _NN_CantWhenAutoTrade
// (:39-43) and a bad coordinate is only logged (:45-50).
func TestDropItemGate(t *testing.T) {
	d, w, s, e := startOnePlayer(t)
	const item = 1101
	for _, tc := range []struct {
		name       string
		dropItem   bool
		tradeMode  int
		x, y       uint16
		wantFloor  bool
		wantPanels uint32 // MessagePanel (SendClientMessage) frames sent
	}{
		{"gate off keeps the item", false, 0, 100, 100, false, 0},
		{"gate off, bad coordinate, silent", false, 0, 5000, 100, false, 0},
		{"gate off, autotrade still warns", false, 1, 102, 100, false, 1},
		{"gate on, autotrade warns before the gate", true, 1, 104, 100, false, 1},
		{"gate on drops to the floor", true, 0, 106, 100, true, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runInLoop(t, w, func() {
				d.cfg.DropItem = tc.dropItem
				s.TradeMode = tc.tradeMode
				defer func() { d.cfg.DropItem, s.TradeMode = false, 0 }()
				e.Carry[0] = world.Item{Index: item}
				cnf := w.SentOfType(s, protocol.MsgCNFDropItem)
				panels := w.SentOfType(s, protocol.MsgMessagePanel)

				body := protocol.MsgDropItemBody{SourType: world.ItemPlaceCarry, SourPos: 0, GridX: tc.x, GridY: tc.y}
				d.dropItem(w, s, protocol.Header{Type: protocol.MsgDropItem}, body.Encode())

				onFloor := tc.x < uint16(w.GridDim()) && w.GroundItemAt(int16(tc.x), int16(tc.y)) != nil
				if onFloor != tc.wantFloor {
					t.Errorf("item on the floor = %v, want %v", onFloor, tc.wantFloor)
				}
				if kept := e.Carry[0].Index == item; kept == tc.wantFloor {
					t.Errorf("Carry[0] = %+v, kept = %v, want %v", e.Carry[0], kept, !tc.wantFloor)
				}
				gotCNF := w.SentOfType(s, protocol.MsgCNFDropItem) - cnf
				if wantCNF := map[bool]uint32{true: 1}[tc.wantFloor]; gotCNF != wantCNF {
					t.Errorf("CNFDropItem sent %d times, want %d", gotCNF, wantCNF)
				}
				if got := w.SentOfType(s, protocol.MsgMessagePanel) - panels; got != tc.wantPanels {
					t.Errorf("MessagePanel sent %d times, want %d", got, tc.wantPanels)
				}
			})
		})
	}
}

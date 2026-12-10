package handler

import (
	"encoding/binary"
	"testing"

	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/content"
	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/protocol"
	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/world"
)

// TestAutoTradeOpenRejectsNoTrade: an item whose EF_NOTRADE ability (instance
// effect or ItemList base effect, BASE_GetItemAbility) is non-zero refuses the
// shop with _NN_Cant_MoveItem on a HEADER.ID 0 panel and opens nothing
// (_MSG_SendAutoTrade.cpp:85-89); a plain item still opens.
func TestAutoTradeOpenRejectsNoTrade(t *testing.T) {
	const sellItem = int16(1101)
	noTrade := [3]world.Effect{{Effect: efNoTrade, Value: 1}}
	tests := []struct {
		name     string
		instance [3]world.Effect
		effects  map[int][]content.BaseEffect
		wantOpen bool
	}{
		{name: "instance EF_NOTRADE", instance: noTrade},
		{name: "ItemList EF_NOTRADE", effects: map[int][]content.BaseEffect{int(sellItem): {{Eff: efNoTrade, Val: 1}}}},
		{name: "plain item opens", wantOpen: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			db := autotradeDB(sellItem)
			var cargo world.CargoState
			cargo.Items[0] = world.Item{Index: sellItem, Effects: tt.instance}
			db.accounts["tester"].cargo = cargo
			addr, stop := startServerClockItems(t, db, nil, tt.effects)
			defer stop()
			seller := enterWorldAs(t, addr, "tester")
			defer seller.Close()

			body := protocol.MsgSendAutoTradeBody{Title: "Loja"}
			for i := range body.Slots {
				body.Slots[i].CarryPos = -1
			}
			offer := protocol.WireItem{Index: sellItem}
			for k, ef := range tt.instance {
				offer.Effects[k] = protocol.WireEffect(ef)
			}
			body.Slots[0] = protocol.AutoTradeWireItem{Item: offer, CarryPos: 0, Coin: 1000}
			send(t, seller, protocol.MsgSendAutoTrade, body.Encode())

			if tt.wantOpen {
				list, _ := readUntil(t, seller, protocol.MsgSendAutoTrade)
				if got := int16(binary.LittleEndian.Uint16(list[24:26])); got != sellItem {
					t.Fatalf("own list item = %d, want %d", got, sellItem)
				}
				return
			}
			h, p, ok := readMaybeHeader(t, seller)
			if !ok || h.Type != protocol.MsgMessagePanel || h.ID != 0 || cstr(p) != cantMoveItem {
				t.Fatalf("got %#x id=%d %q ok=%v, want _NN_Cant_MoveItem panel with ID 0", h.Type, h.ID, p, ok)
			}
			if ty, _, ok := readMaybe(t, seller); ok {
				t.Fatalf("extra %#x after the refusal, want none (shop not opened)", ty)
			}
		})
	}
}

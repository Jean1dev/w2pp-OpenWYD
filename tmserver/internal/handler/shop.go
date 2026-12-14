package handler

import (
	"encoding/binary"

	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/protocol"
	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/world"
)

// reqShopList handles _MSG_REQShopList (0x027B): the client clicked a merchant
// NPC. The shop list is the NPC's own Carry[] (SendFunc.cpp:SendShopList).
// _MSG_REQShopList.cpp: Merchant 1 → ShopType 1, Merchant 19 → ShopType 3.
func (d *Dispatcher) reqShopList(w *world.World, s *world.Session, _ protocol.Header, payload []byte) {
	if s.Mode != world.UserPlay || len(payload) < 2 {
		return
	}
	target := int(binary.LittleEndian.Uint16(payload[0:2]))
	npc := w.Entity(target)
	if npc == nil || npc.Mode == world.MobEmpty || npc.Merchant == 0 {
		return // not a merchant
	}
	// Merchant==2 is the cargo guard (Guarda-Carga): it opens the account
	// warehouse, not a buy/sell list. UNVERIFIED: the Merchant==2 tagging of the
	// Release/ NPCs is not yet confirmed by capture.
	if npc.Merchant == 2 {
		d.openCargo(w, s)
		return
	}
	shopType := int32(1)
	if npc.Merchant == 19 {
		shopType = 3
	}
	var list [27]protocol.SelItem
	for i := 0; i < 27; i++ {
		c := npc.Carry[protocol.ShopSlot(i)]
		list[i] = protocol.SelItem{
			Index: uint16(c.Index),
			Eff: [3][2]uint8{
				{c.Effects[0].Effect, c.Effects[0].Value},
				{c.Effects[1].Effect, c.Effects[1].Value},
				{c.Effects[2].Effect, c.Effects[2].Value},
			},
		}
	}
	body := protocol.EncodeShopListBody(shopType, list, 0) // Tax 0 (city-tax table UNVERIFIED)
	w.SendTo(s, protocol.Header{Type: protocol.MsgShopList, ID: protocol.IDScene}, body)
	d.log.Info("shop opened", "conn", s.Conn, "npc", target, "merchant", npc.Merchant)
}

// buy handles _MSG_Buy (0x0379): purchase a shop item from an NPC. Only the
// plain merchant (Merchant 1) in view sells (merchantInView). Price =
// itemPrices[index] (no city tax — village shortcut). The original accepts
// Price==0 (free item) and rejects only negative prices / insufficient gold.
// Debits gold, adds the item to the player's Carry, echoes MSG_Buy (new Coin) +
// MSG_UpdateEtc.
func (d *Dispatcher) buy(w *world.World, s *world.Session, _ protocol.Header, payload []byte) {
	if s.Mode != world.UserPlay || len(payload) < 6 {
		return
	}
	// A purchase with a P2P trade or a personal shop open tears both down and
	// buys nothing (_MSG_Buy.cpp:32-43, RemoveTrade on TradeMode / Trade.OpponentID):
	// gold paid out mid-trade would desync the offer the opponent already saw.
	if s.Trade.Active || s.TradeMode != 0 {
		d.removeTrade(w, s)
		return
	}
	target := int(binary.LittleEndian.Uint16(payload[0:2]))
	npcPos := int(int16(binary.LittleEndian.Uint16(payload[2:4])))
	myPos := int(int16(binary.LittleEndian.Uint16(payload[4:6])))
	npc := w.Entity(target)
	e := w.Entity(s.Conn)
	if npc == nil || e == nil || target < world.MaxUser {
		return
	}
	if npcPos < 0 || npcPos >= world.MaxCarry || !carrySlotAccessible(e, myPos) {
		return
	}
	if !d.merchantInView(w, s, e, npc, onlyMerchantSells) {
		return
	}
	item := npc.Carry[npcPos]
	if item.Index == 0 {
		return // empty shop slot
	}
	// Destination slot occupied: re-sync the client with what is REALLY in that slot,
	// exactly as the original (_MSG_Buy.cpp:158-162). Without this the client keeps a
	// stale "empty" view (e.g. a class/body item it doesn't render in the bag) and
	// retries the same occupied slot forever — every buy silently fails (B11).
	if e.Carry[myPos].Index != 0 {
		d.log.Info("buy resync (dest occupied)", "conn", s.Conn, "npcPos", npcPos, "wantItem", item.Index, "myPos", myPos, "destItem", e.Carry[myPos].Index)
		w.Send(s, protocol.MsgSendItem, protocol.EncodeSendItemBody(protocol.ItemPlaceCarry, myPos, itemToSel(e.Carry[myPos])))
		return
	}
	price, ok := d.itemPrices[int(item.Index)]
	if !ok || price < 0 || price > e.Coin {
		d.log.Info("buy denied", "conn", s.Conn, "item", item.Index, "price", price, "gold", e.Coin)
		// Only the gold check answers (_MSG_Buy.cpp:147-151); a negative price
		// returns in silence there, and a missing price has no legacy path.
		if ok && price >= 0 {
			d.sendClientMessage(w, s, notEnoughMoney)
		}
		return
	}
	e.Coin -= price
	e.Carry[myPos] = item
	d.log.Info("buy ok", "conn", s.Conn, "npcPos", npcPos, "item", item.Index, "myPos", myPos, "price", price, "gold", e.Coin)
	// Reply in the EXACT order of the original (_MSG_Buy.cpp:271-296): the MSG_Buy
	// echo (ID=ESCENE_FIELD, new Coin) first, then SendEtc, and the SendItem LAST —
	// the client commits the bought item to the bag on the SendItem, so it must arrive
	// after the buy/gold acknowledgement or the item appears one purchase behind (B?).
	echo := make([]byte, len(payload))
	copy(echo, payload)
	if len(echo) >= 12 {
		binary.LittleEndian.PutUint32(echo[8:12], uint32(e.Coin)) // Coin @body8
	}
	w.SendTo(s, protocol.Header{Type: protocol.MsgBuy, ID: protocol.IDScene}, echo)
	d.sendEtc(w, s, e)
	w.Send(s, protocol.MsgSendItem, protocol.EncodeSendItemBody(protocol.ItemPlaceCarry, myPos, itemToSel(item)))
}

// merchantInView is the gate _MSG_Buy.cpp:55-64 and _MSG_Sell.cpp:103-112 share:
// only Merchant 1 trades items. Every other NPC with a Merchant tag (the skill
// master 19, quest NPCs 100+) still opens its own window through REQShopList,
// but its Carry is not for sale — buying from the Foema skill master handed out
// the skill as a free item (#391). An NPC out of GetInView range (±VIEWGRIDX)
// closes the shop instead. Reports whether the trade may go on.
func (d *Dispatcher) merchantInView(w *world.World, s *world.Session, e, npc *world.Entity, refusal string) bool {
	if npc.Merchant != 1 {
		d.sendClientMessage(w, s, refusal)
		return false
	}
	if chebyshev(e.X, e.Y, npc.X, npc.Y) > world.NoViewRange {
		w.SendTo(s, protocol.Header{Type: protocol.MsgCloseShop, ID: protocol.IDScene}, nil)
		return false
	}
	return true
}

// itemToSel converts a world inventory item to the wire STRUCT_ITEM form.
func itemToSel(it world.Item) protocol.SelItem {
	return protocol.SelItem{
		Index: uint16(it.Index),
		Eff: [3][2]uint8{
			{it.Effects[0].Effect, it.Effects[0].Value},
			{it.Effects[1].Effect, it.Effects[1].Value},
			{it.Effects[2].Effect, it.Effects[2].Value},
		},
	}
}

// sell handles _MSG_Sell (0x037A): sell an item to an NPC. Only the plain
// merchant in view buys (merchantInView), except for a Huntress with the
// 0x1000 skill, who sells anywhere (_MSG_Sell.cpp:94-95). Sell price =
// Price/4 (→/2 if >10000, →*2/3 if 5000<x<=10000); no city tax. Credits gold,
// clears the slot, echoes MSG_Sell + MSG_UpdateEtc. MyType follows
// GetItemPointer: 0 equip (slots 1..15), 1 carry, 2 cargo (_MSG_Sell.cpp:50-85).
func (d *Dispatcher) sell(w *world.World, s *world.Session, _ protocol.Header, payload []byte) {
	if s.Mode != world.UserPlay || len(payload) < 6 {
		return
	}
	// Selling with a P2P trade open cancels it on both sides and sells nothing
	// (_MSG_Sell.cpp:32-37): the offered item could otherwise be sold for gold
	// and still be handed over by the trade.
	if s.Trade.Active {
		d.removeTrade(w, s)
		return
	}
	target := int(binary.LittleEndian.Uint16(payload[0:2]))
	myType := int(int16(binary.LittleEndian.Uint16(payload[2:4])))
	myPos := int(int16(binary.LittleEndian.Uint16(payload[4:6])))
	// The personal shop sells out of the cargo, so the cargo is off-limits to the
	// NPC while it is open (_MSG_Sell.cpp:39-43).
	if s.TradeMode != 0 && myType == world.ItemPlaceCargo {
		d.sendClientMessage(w, s, cantWhenAutoTrade)
		return
	}
	npc := w.Entity(target)
	e := w.Entity(s.Conn)
	if e == nil {
		return
	}
	switch myType {
	case world.ItemPlaceEquip:
		// Equip[0] is the character's face/body and is never for sale
		// (_MSG_Sell.cpp:76: sMyPos <= 0 is rejected).
		if myPos <= 0 || myPos >= world.MaxEquip {
			return
		}
	case world.ItemPlaceCarry, world.ItemPlaceCargo:
	default:
		return // _MSG_Sell.cpp:62-66: any other MyType is a malformed packet
	}
	item := d.itemSlot(w, s, e, myType, myPos)
	if item == nil {
		return
	}
	if e.Class != 3 || e.LearnedSkill&0x1000 == 0 {
		if npc == nil || target < world.MaxUser || !d.merchantInView(w, s, e, npc, onlyMerchantBuyYours) {
			return
		}
	}
	if item.Index == 0 {
		return
	}
	// Consumables (EF_VOLATILE 1: the potions) are never bought back by an NPC
	// (_MSG_Sell.cpp:134-140). Read from itemVolatiles, not itemAbility: the
	// catalog's BaseEffects only keeps the efName score effects, so EF_VOLATILE
	// never reaches itemEffects and the refusal never fired (issue #542).
	if d.itemVolatiles[int(item.Index)] == 1 {
		d.sendClientMessage(w, s, cantSellPotion)
		return
	}
	price := d.itemPrices[int(item.Index)]
	sp := price / 4
	if sp > 10000 {
		sp /= 2
	} else if sp > 5000 {
		sp = 2 * sp / 3
	}
	e.Coin += sp
	*item = world.Item{}
	d.log.Info("sell ok", "conn", s.Conn, "type", myType, "slot", myPos, "gain", sp, "gold", e.Coin)
	w.SendTo(s, protocol.Header{Type: protocol.MsgSell, ID: protocol.IDScene}, payload)
	// Clear the sold slot on the client (sIndex 0) + refresh gold.
	d.sendSlot(w, s, myType, myPos, world.Item{})
	// Selling worn gear (Equip[1..7]) changes the visible model and the score,
	// so the legacy re-sends the equipment (_MSG_Sell.cpp:81-82,231-232).
	if myType == world.ItemPlaceEquip && myPos < 8 {
		d.refreshEquip(w, s, e)
	}
	d.sendEtc(w, s, e)
}

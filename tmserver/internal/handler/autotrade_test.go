package handler

import (
	"encoding/binary"
	"net"
	"testing"

	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/protocol"
	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/world"
)

// autotradeDB seats a seller (tester, conn 1) and a buyer (tradeb, conn 2) in the
// world with HP>0 (login spawns both in Armia, a village, within view range). The
// seller's account Cargo holds one item to put on sale; the buyer carries gold.
func autotradeDB(sellItem int16) *fakeDB {
	db := newDB()
	db.loads = map[int64]world.CharacterState{
		7:  {Slot: 0, Name: "Seller", HP: 1000, MaxHP: 1000, Coin: 1000},
		11: {Slot: 0, Name: "Buyer", HP: 1000, MaxHP: 1000, Coin: 1_000_000},
	}
	var cargo world.CargoState
	cargo.Items[0] = world.Item{Index: sellItem}
	db.accounts["tester"].cargo = cargo
	return db
}

func autotradeViewDB(sellItem int16) *fakeDB {
	db := newDB()
	db.loads = map[int64]world.CharacterState{
		7:  {Slot: 0, Name: "Seller", X: 2086, Y: 2093, HP: 1000, MaxHP: 1000, Coin: 1000},
		11: {Slot: 0, Name: "Buyer", X: 2086, Y: 2130, HP: 1000, MaxHP: 1000, Coin: 1_000_000},
	}
	var cargo world.CargoState
	cargo.Items[0] = world.Item{Index: sellItem}
	db.accounts["tester"].cargo = cargo
	return db
}

func createMobTradeFields(t *testing.T, payload []byte) (x, y int16, mobID int, title string) {
	t.Helper()
	if len(payload) != 240 {
		t.Fatalf("CreateMobTrade body = %d bytes, want 240", len(payload))
	}
	x = int16(binary.LittleEndian.Uint16(payload[0:2]))
	y = int16(binary.LittleEndian.Uint16(payload[2:4]))
	mobID = int(binary.LittleEndian.Uint16(payload[4:6]))
	title = cstr(payload[216:240])
	return x, y, mobID, title
}

// openShopPayload builds a client MSG_SendAutoTrade selling Cargo[cargoPos] for
// price in shop slot 0.
func openShopPayload(title string, item int16, cargoPos int, price int32) []byte {
	body := protocol.MsgSendAutoTradeBody{Title: title}
	for i := range body.Slots {
		body.Slots[i].CarryPos = -1
	}
	body.Slots[0] = protocol.AutoTradeWireItem{
		Item:     protocol.WireItem{Index: item},
		CarryPos: int8(cargoPos),
		Coin:     price,
	}
	return body.Encode()
}

// reqBuyPayload builds a client MSG_ReqBuy for shop slot pos of seller targetID.
func reqBuyPayload(targetID, pos int, item int16, price, tax int32) []byte {
	body := protocol.MsgReqBuyBody{
		Pos:      int32(pos),
		TargetID: uint16(targetID),
		Price:    price,
		Tax:      tax,
		Item:     protocol.WireItem{Index: item},
	}
	return body.Encode()
}

func TestAutoTradeShopPoseWhenBuyerEntersView(t *testing.T) {
	const sellItem = int16(1030)
	const title = "Loja Longe"
	addr, stop := startServerView(t, autotradeViewDB(sellItem), world.DefaultGridDim)
	defer stop()
	seller := enterWorldAs(t, addr, "tester") // conn 1, inside Armia at (2086,2093)
	defer seller.Close()
	buyer := enterWorldAs(t, addr, "tradeb") // conn 2, outside ViewRange at (2086,2130)
	defer buyer.Close()
	drainRaw(t, seller)
	drainRaw(t, buyer)

	send(t, seller, protocol.MsgSendAutoTrade, openShopPayload(title, sellItem, 0, 1000))
	readUntil(t, seller, protocol.MsgSendAutoTrade)
	if ty, _, ok := readMaybeRaw(t, buyer); ok {
		t.Fatalf("out-of-view buyer got %#x after shop opened, want no shop pose yet", ty)
	}

	actionFrameXY(t, buyer, protocol.MsgAction, serverTime, 2086, 2130, 2086, 2100)
	ty, payload, ok := readMaybeRaw(t, buyer)
	if !ok || ty != protocol.MsgCreateMobTrade {
		t.Fatalf("buyer entering view got %#x ok=%v, want CreateMobTrade", ty, ok)
	}
	if x, y, id, gotTitle := createMobTradeFields(t, payload); id != 1 || x != 2086 || y != 2093 || gotTitle != title {
		t.Fatalf("shop pose = id %d at (%d,%d) title %q, want id 1 at (2086,2093) title %q", id, x, y, gotTitle, title)
	}
	if ty, _, ok = readMaybeRaw(t, buyer); !ok || ty != protocol.MsgPKInfo {
		t.Fatalf("frame after shop pose = %#x ok=%v, want PKInfo", ty, ok)
	}
}

func TestAutoTradeOpenBrowseBuy(t *testing.T) {
	const sellItem = int16(1030)
	const price, tax = int32(200_000), int32(5)
	addr, stop, _ := startServerClock(t, autotradeDB(sellItem))
	defer stop()
	seller := enterWorldAs(t, addr, "tester") // conn 1
	defer seller.Close()
	buyer := enterWorldAs(t, addr, "tradeb") // conn 2
	defer buyer.Close()

	// Seller opens the shop; the server echoes the owner its own list.
	send(t, seller, protocol.MsgSendAutoTrade, openShopPayload("Minha Loja", sellItem, 0, price))
	list, _ := readUntil(t, seller, protocol.MsgSendAutoTrade)
	if got := cstr(list[0:24]); got != "Minha Loja" {
		t.Errorf("own list title = %q, want Minha Loja", got)
	}
	if got := int16(binary.LittleEndian.Uint16(list[24:26])); got != sellItem {
		t.Errorf("own list item = %d, want %d", got, sellItem)
	}

	// Buyer browses the seller's shop (Parm = seller conn 1).
	send(t, buyer, protocol.MsgReqTradeList, protocol.EncodeStandardParm(1))
	blist, _ := readUntil(t, buyer, protocol.MsgSendAutoTrade)
	if got := int16(binary.LittleEndian.Uint16(blist[24:26])); got != sellItem {
		t.Errorf("browsed list item = %d, want %d", got, sellItem)
	}
	if got := int32(binary.LittleEndian.Uint32(blist[132:136])); got != price {
		t.Errorf("browsed list price = %d, want %d", got, price)
	}

	// Buyer buys slot 0.
	send(t, buyer, protocol.MsgReqBuy, reqBuyPayload(1, 0, sellItem, price, tax))

	// Buyer receives the item (MSG_SendItem: invType@0, slot@2, item.Index@4).
	si, _ := readUntil(t, buyer, protocol.MsgSendItem)
	if place := binary.LittleEndian.Uint16(si[0:2]); place != protocol.ItemPlaceCarry {
		t.Errorf("bought item place = %d, want Carry(%d)", place, protocol.ItemPlaceCarry)
	}
	if got := int16(binary.LittleEndian.Uint16(si[4:6])); got != sellItem {
		t.Errorf("bought item index = %d, want %d", got, sellItem)
	}
	// Buyer gold debited (MSG_UpdateEtc Coin @body28).
	etc, _ := readUntil(t, buyer, protocol.MsgUpdateEtc)
	if coin := int32(binary.LittleEndian.Uint32(etc[28:32])); coin != 1_000_000-price {
		t.Errorf("buyer coin = %d, want %d", coin, 1_000_000-price)
	}

	// Seller receives the cleared cargo slot + the tax-adjusted cargo coin. Tax:
	// imposto = (price/100)*tax = 10000; proceeds = 190000.
	scc, _ := readUntil(t, seller, protocol.MsgUpdateCargoCoin)
	if coin := int32(binary.LittleEndian.Uint32(scc[0:4])); coin != price-(price/100)*tax {
		t.Errorf("seller cargo coin = %d, want %d", coin, price-(price/100)*tax)
	}
}

// TestAutoTradeBuyNoDup: once a slot is bought it is cleared, so a second buy of the
// same slot delivers nothing (the loop serializes buys — no item duplication).
func TestAutoTradeBuyNoDup(t *testing.T) {
	const sellItem = int16(1030)
	const price, tax = int32(50_000), int32(5)
	addr, stop, _ := startServerClock(t, autotradeDB(sellItem))
	defer stop()
	seller := enterWorldAs(t, addr, "tester")
	defer seller.Close()
	buyer := enterWorldAs(t, addr, "tradeb")
	defer buyer.Close()

	send(t, seller, protocol.MsgSendAutoTrade, openShopPayload("Loja", sellItem, 0, price))
	readUntil(t, seller, protocol.MsgSendAutoTrade)

	// First buy succeeds → item delivered.
	send(t, buyer, protocol.MsgReqBuy, reqBuyPayload(1, 0, sellItem, price, tax))
	si, _ := readUntil(t, buyer, protocol.MsgSendItem)
	if got := int16(binary.LittleEndian.Uint16(si[4:6])); got != sellItem {
		t.Fatalf("first buy item = %d, want %d", got, sellItem)
	}
	readUntil(t, buyer, protocol.MsgUpdateEtc)
	// The buyer is in the seller's view, so it also gets the ItemSold broadcast from
	// its own purchase — drain it so the assertion below sees a clean socket.
	readUntil(t, buyer, protocol.MsgItemSold)

	// Second buy of the same (now empty) slot delivers nothing.
	send(t, buyer, protocol.MsgReqBuy, reqBuyPayload(1, 0, sellItem, price, tax))
	if ty, _, ok := readMaybe(t, buyer); ok {
		t.Fatalf("second buy produced a %#x frame, want none (slot already sold)", ty)
	}
}

// TestAutoTradeCloseOnQuit: sending _MSG_QuitTrade closes an open shop via
// RemoveTrade — the owner gets a QuitTrade signal and a normal CreateMob re-emit,
// and afterwards a browse of the (now closed) shop returns nothing.
func TestAutoTradeCloseOnQuit(t *testing.T) {
	const sellItem = int16(1030)
	addr, stop, _ := startServerClock(t, autotradeDB(sellItem))
	defer stop()
	seller := enterWorldAs(t, addr, "tester")
	defer seller.Close()
	buyer := enterWorldAs(t, addr, "tradeb")
	defer buyer.Close()

	send(t, seller, protocol.MsgSendAutoTrade, openShopPayload("Loja", sellItem, 0, 1000))
	readUntil(t, seller, protocol.MsgSendAutoTrade)
	// The buyer, in view, received the stall-pose CreateMobTrade on open — drain it so
	// the post-close assertion sees a clean socket.
	readUntil(t, buyer, protocol.MsgCreateMobTrade)

	// Closing (QuitTrade → removeTrade → closeAutoTrade) signals the owner.
	send(t, seller, protocol.MsgQuitTrade, nil)
	readUntil(t, seller, protocol.MsgQuitTrade)

	// The shop is gone: a browse yields nothing.
	send(t, buyer, protocol.MsgReqTradeList, protocol.EncodeStandardParm(1))
	if ty, _, ok := readMaybe(t, buyer); ok {
		t.Fatalf("browse after close produced a %#x frame, want none (shop closed)", ty)
	}
}

// TestAutoTradeOpenRejectsBlacklist: a blacklisted sIndex is refused, so no shop
// opens (the owner gets no list back).
func TestAutoTradeOpenRejectsBlacklist(t *testing.T) {
	const blacklisted = int16(508)
	addr, stop, _ := startServerClock(t, autotradeDB(blacklisted))
	defer stop()
	seller := enterWorldAs(t, addr, "tester")
	defer seller.Close()

	send(t, seller, protocol.MsgSendAutoTrade, openShopPayload("Loja", blacklisted, 0, 1000))
	if ty, _, ok := readMaybe(t, seller); ok {
		t.Fatalf("blacklisted open produced a %#x frame, want none (shop refused)", ty)
	}
}

// readPanel reads frames from c until a MSG_MessagePanel arrives and returns its
// header and text; it fails if none shows up within a short frame budget.
func readPanel(t *testing.T, c net.Conn) (protocol.Header, string) {
	t.Helper()
	for i := 0; i < 16; i++ {
		h, p, ok := readMaybeHeader(t, c)
		if !ok {
			break
		}
		if h.Type == protocol.MsgMessagePanel {
			return h, cstr(p)
		}
	}
	t.Fatal("no MSG_MessagePanel received")
	return protocol.Header{}, ""
}

// TestAutoTradeLegacyTexts (issue #491): every personal-shop refusal, and the
// seller's sale notice, is the legacy SendClientMessage — a MSG_MessagePanel with
// HEADER.ID 0 carrying the Language.txt text — not a MessageBoxOk code.
func TestAutoTradeLegacyTexts(t *testing.T) {
	const sellItem = int16(1030)
	const price, tax = int32(1000), int32(5)

	// Seller (tester, conn 1) and buyer (tradeb, conn 2) stand side by side in
	// Armia unless the case moves the seller.
	shopDB := func(sellerX, sellerY int16) *fakeDB {
		db := newDB()
		db.loads = map[int64]world.CharacterState{
			7:  {Slot: 0, Name: "Seller", X: sellerX, Y: sellerY, HP: 1000, MaxHP: 1000, Coin: 1000},
			11: {Slot: 0, Name: "Buyer", X: 2086, Y: 2095, HP: 1000, MaxHP: 1000, Coin: 1_000_000},
		}
		var cargo world.CargoState
		cargo.Items[0] = world.Item{Index: sellItem}
		db.accounts["tester"].cargo = cargo
		return db
	}
	inArmia := func() *fakeDB { return shopDB(2086, 2093) }
	openShop := func(t *testing.T, seller net.Conn) {
		t.Helper()
		send(t, seller, protocol.MsgSendAutoTrade, openShopPayload("Loja", sellItem, 0, price))
		readUntil(t, seller, protocol.MsgSendAutoTrade)
	}
	buy := func(t *testing.T, buyer net.Conn) {
		t.Helper()
		send(t, buyer, protocol.MsgReqBuy, reqBuyPayload(1, 0, sellItem, price, tax))
	}

	tests := []struct {
		name string
		db   func() *fakeDB
		// act drives the scenario and returns the conn that must get the panel.
		act  func(t *testing.T, seller, buyer net.Conn) net.Conn
		want string
	}{
		{
			name: "open outside a village", // _MSG_SendAutoTrade.cpp:64-69
			db:   func() *fakeDB { return shopDB(2095, 2172) },
			act: func(t *testing.T, seller, _ net.Conn) net.Conn {
				send(t, seller, protocol.MsgSendAutoTrade, openShopPayload("Loja", sellItem, 0, price))
				return seller
			},
			want: onlyVillage,
		},
		{
			name: "open inside the forbidden Armia rectangle", // _MSG_SendAutoTrade.cpp:57-62
			db:   func() *fakeDB { return shopDB(2135, 2148) },
			act: func(t *testing.T, seller, _ net.Conn) net.Conn {
				send(t, seller, protocol.MsgSendAutoTrade, openShopPayload("Loja", sellItem, 0, price))
				return seller
			},
			want: onlyVillage,
		},
		{
			name: "open a second shop", // _MSG_SendAutoTrade.cpp:40-44
			db:   inArmia,
			act: func(t *testing.T, seller, _ net.Conn) net.Conn {
				openShop(t, seller)
				send(t, seller, protocol.MsgSendAutoTrade, openShopPayload("Loja", sellItem, 0, price))
				return seller
			},
			want: cantWhenAutoTrade,
		},
		{
			name: "seller cargo would pass 2G", // _MSG_ReqBuy.cpp:97-103
			db: func() *fakeDB {
				db := inArmia()
				db.accounts["tester"].cargo.Coin = 1_999_999_500
				return db
			},
			act: func(t *testing.T, seller, buyer net.Conn) net.Conn {
				openShop(t, seller)
				buy(t, buyer)
				return buyer
			},
			want: cantGetMoreThan2G,
		},
		{
			name: "buyer inventory full", // _MSG_ReqBuy.cpp:107-119
			db: func() *fakeDB {
				db := inArmia()
				b := db.loads[11]
				for i := 0; i < baseCarrySlots; i++ {
					b.Carry[i] = world.Item{Index: sellItem}
				}
				db.loads[11] = b
				return db
			},
			act: func(t *testing.T, seller, buyer net.Conn) net.Conn {
				openShop(t, seller)
				buy(t, buyer)
				return buyer
			},
			want: noSpaceToTrade,
		},
		{
			name: "buyer short of gold", // _MSG_ReqBuy.cpp:90-94
			db: func() *fakeDB {
				db := inArmia()
				b := db.loads[11]
				b.Coin = price - 1
				db.loads[11] = b
				return db
			},
			act: func(t *testing.T, seller, buyer net.Conn) net.Conn {
				openShop(t, seller)
				buy(t, buyer)
				return buyer
			},
			want: notEnoughMoney,
		},
		{
			name: "drop an item with the shop open", // _MSG_DropItem.cpp:39-43
			db: func() *fakeDB {
				db := inArmia()
				s := db.loads[7]
				s.Carry[0] = world.Item{Index: sellItem}
				db.loads[7] = s
				return db
			},
			act: func(t *testing.T, seller, _ net.Conn) net.Conn {
				openShop(t, seller)
				dropFrame(t, seller, 0, 2086, 2094)
				return seller
			},
			want: cantWhenAutoTrade,
		},
		{
			name: "sell from the cargo with the shop open", // _MSG_Sell.cpp:38-42
			db:   inArmia,
			act: func(t *testing.T, seller, _ net.Conn) net.Conn {
				openShop(t, seller)
				body := make([]byte, 8)
				binary.LittleEndian.PutUint16(body[2:4], world.ItemPlaceCargo)
				send(t, seller, protocol.MsgSell, body)
				return seller
			},
			want: cantWhenAutoTrade,
		},
		{
			name: "seller told the item sold", // _MSG_ReqBuy.cpp:193
			db:   inArmia,
			act: func(t *testing.T, seller, buyer net.Conn) net.Conn {
				openShop(t, seller)
				buy(t, buyer)
				return seller
			},
			want: itemSold,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			addr, stop := startServerView(t, tt.db(), world.DefaultGridDim)
			defer stop()
			seller := enterWorldAs(t, addr, "tester")
			defer seller.Close()
			buyer := enterWorldAs(t, addr, "tradeb")
			defer buyer.Close()
			drainRaw(t, seller)
			drainRaw(t, buyer)

			c := tt.act(t, seller, buyer)
			h, text := readPanel(t, c)
			if h.ID != 0 || text != tt.want {
				t.Fatalf("panel id=%d %q, want id 0 %q", h.ID, text, tt.want)
			}
		})
	}
}

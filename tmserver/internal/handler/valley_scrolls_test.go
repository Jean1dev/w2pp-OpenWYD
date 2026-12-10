package handler

import (
	"fmt"
	"net"
	"testing"

	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/protocol"
	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/world"
)

// TestUseVolatile212Scrolls drives _MSG_UseItem through the EF_VOLATILE 212
// route for the issue #478 scrolls: UI-09/UI-10 (Vale do Deserto/Congelado,
// _MSG_UseItem.cpp:6134-6163) teleport into the 3x3 box with rand()%3 for x
// then y, spend one unit and show the welcome panel; UI-11 and the fame grant
// (:6166-6207) refuse non-leaders without spending and give the leader's guild
// +100 fame.
func TestUseVolatile212Scrolls(t *testing.T) {
	addr, d, w, _ := startKefraServer(t, perzenDB(0))
	c := enterWorld(t, addr)
	defer c.Close()

	tests := []struct {
		name       string
		item       int16
		amount     uint8 // EF_AMOUNT; 0 = a single unit
		guild      uint16
		guildLevel uint8
		fame       int32 // registered fame before use; -1 = guild not registered
		wantBase   [2]int16
		wantMoved  bool
		wantCarry  int16 // index left in Carry[0]
		wantAmount int
		wantFame   int32
		wantPanel  string
	}{
		{name: "UI-09 desert valley", item: itemDesertValleyScroll,
			wantBase: [2]int16{1090, 1766}, wantMoved: true, wantPanel: msgWelcomeDesertValley},
		{name: "UI-10 frozen valley", item: itemFrozenValleyScroll,
			wantBase: [2]int16{3895, 2878}, wantMoved: true, wantPanel: msgWelcomeFrozenValley},
		{name: "valley stack loses one unit", item: itemFrozenValleyScroll, amount: 3,
			wantBase: [2]int16{3895, 2878}, wantMoved: true, wantCarry: itemFrozenValleyScroll, wantAmount: 2,
			wantPanel: msgWelcomeFrozenValley},
		{name: "UI-11 fame without guild is refused", item: itemGuildFameScroll,
			wantCarry: itemGuildFameScroll, wantAmount: 1, wantPanel: msgGuildLeaderOnly},
		{name: "fame as plain member is refused", item: itemGuildFameScroll, guild: 7, guildLevel: 1, fame: 40,
			wantCarry: itemGuildFameScroll, wantAmount: 1, wantFame: 40, wantPanel: msgGuildLeaderOnly},
		{name: "fame as sub-leader is refused", item: itemGuildFameScroll, guild: 7, guildLevel: 8, fame: 40,
			wantCarry: itemGuildFameScroll, wantAmount: 1, wantFame: 40, wantPanel: msgGuildLeaderOnly},
		{name: "leader adds 100 fame", item: itemGuildFameScroll, guild: 7, guildLevel: guildLevelLeader, fame: 40,
			wantFame: 140, wantPanel: fmt.Sprintf(msgGuildFameAdded, 7, 140)},
		{name: "leader of unregistered guild starts at 0", item: itemGuildFameScroll, guild: 9, guildLevel: guildLevelLeader, fame: -1,
			wantFame: 100, wantPanel: fmt.Sprintf(msgGuildFameAdded, 9, 100)},
		{name: "leader fame stack loses one unit", item: itemGuildFameScroll, amount: 2, guild: 7, guildLevel: guildLevelLeader,
			wantCarry: itemGuildFameScroll, wantAmount: 1, wantFame: 100, wantPanel: fmt.Sprintf(msgGuildFameAdded, 7, 100)},
		{name: "fame clamps at the int32 guard", item: itemGuildFameScroll, guild: 7, guildLevel: guildLevelLeader, fame: maxGuildFame - 50,
			wantFame: maxGuildFame, wantPanel: fmt.Sprintf(msgGuildFameAdded, 7, maxGuildFame)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var wantX, wantY int16
			var panels, boxes uint32
			runInLoop(t, w, func() {
				d.itemVolatiles = map[int]int{int(tt.item): 212}
				s, e := w.SessionByName("Hero")
				w.SetEntityPos(s.Conn, 5, 5)
				e.Guild, e.GuildLevel = tt.guild, tt.guildLevel
				if tt.guild != 0 && tt.fame >= 0 {
					w.SetGuildFame(tt.guild, tt.fame)
				}
				e.Carry = [world.MaxCarry]world.Item{}
				e.Carry[0] = world.Item{Index: tt.item}
				if tt.amount != 0 {
					e.Carry[0].Effects[0] = world.Effect{Effect: efAmount, Value: tt.amount}
				}
				// Clone the loop RNG to predict the x-then-y rand()%3 pair.
				peek := *w.Rand()
				wantX = tt.wantBase[0] + int16(peek.Intn(3))
				wantY = tt.wantBase[1] + int16(peek.Intn(3))
				panels = w.SentOfType(s, protocol.MsgMessagePanel)
				boxes = w.SentOfType(s, protocol.MsgMessageBoxOk)

				body := protocol.MsgUseItemBody{SourType: world.ItemPlaceCarry, SourPos: 0}
				d.useItem(w, s, protocol.Header{}, body.Encode())

				if tt.wantMoved {
					if e.X != wantX || e.Y != wantY {
						t.Errorf("pos = (%d,%d), want (%d,%d)", e.X, e.Y, wantX, wantY)
					}
				} else if e.X != 5 || e.Y != 5 {
					t.Errorf("pos = (%d,%d), want unmoved (5,5)", e.X, e.Y)
				}
				if got := e.Carry[0].Index; got != tt.wantCarry {
					t.Errorf("Carry[0] = %d, want %d", got, tt.wantCarry)
				}
				if tt.wantCarry != 0 {
					if got := itemAmount(e.Carry[0]); got != tt.wantAmount {
						t.Errorf("amount = %d, want %d", got, tt.wantAmount)
					}
				}
				if tt.guild != 0 {
					gi, _ := w.GuildInfo(tt.guild)
					if gi.Fame != tt.wantFame {
						t.Errorf("guild fame = %d, want %d", gi.Fame, tt.wantFame)
					}
					w.SetGuildFame(tt.guild, 0)
				}
				if got := w.SentOfType(s, protocol.MsgMessagePanel) - panels; got != 1 {
					t.Errorf("panels sent = %d, want 1", got)
				}
				if got := w.SentOfType(s, protocol.MsgMessageBoxOk) - boxes; got != 0 {
					t.Errorf("MessageBoxOk sent = %d; the legacy answers with a panel, not NoticeCantUseHere", got)
				}
			})
			if got := lastPanel(t, c); got != tt.wantPanel {
				t.Errorf("panel = %q, want %q", got, tt.wantPanel)
			}
		})
	}
}

// lastPanel drains the client and returns the text of the last
// MSG_MessagePanel it received.
func lastPanel(t *testing.T, c net.Conn) string {
	t.Helper()
	var text string
	for {
		ty, payload, ok := readMaybe(t, c)
		if !ok {
			return text
		}
		if ty == protocol.MsgMessagePanel {
			text = cstr(payload)
		}
	}
}

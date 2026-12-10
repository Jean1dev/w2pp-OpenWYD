package handler

import (
	"fmt"
	"net"
	"testing"
	"time"

	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/protocol"
	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/world"
)

// TestKingdomBrokerRouting: o NPC do Reino casa pelo byte 17 = 26 nos dois
// templates do Release, e só neles.
func TestKingdomBrokerRouting(t *testing.T) {
	_, _, w, _ := startKefraServer(t, perzenDB(0))
	for _, tt := range []struct {
		tmpl string
		want bool
	}{{"Kingdom_Broker", true}, {"KingdomBrocker", true}, {"Curandeiro", false}, {"Jeffi", false}} {
		runInLoop(t, w, func() {
			id := w.SpawnMob(npcTemplate(t, tt.tmpl), 20, 20)
			if id < world.MaxUser {
				t.Fatal("spawn failed")
			}
			if got := isKingdomBrokerNPC(w.Entity(id)); got != tt.want {
				t.Errorf("isKingdomBrokerNPC(%s) = %v, want %v", tt.tmpl, got, tt.want)
			}
		})
	}
}

// TestMantleClan fixa a derivação do GetCurrentScore (Basedef.cpp:3211-3247).
func TestMantleClan(t *testing.T) {
	for _, tt := range []struct {
		clan         uint8
		face, mantle int16
		want         uint8
	}{
		{clan: 7, face: 1, mantle: 549, want: 0},  // capa neutra tira do reino
		{clan: 8, face: 31, mantle: 0, want: 0},   // sem capa também
		{clan: 9, face: 11, mantle: 0, want: 0},   // o 9 também é zerado
		{clan: 0, face: 1, mantle: 543, want: 7},  // a capa de reino deriva o Clan
		{clan: 0, face: 1, mantle: 3198, want: 8}, // inclusive as 3197/3198
		{clan: 7, face: 40, mantle: 549, want: 7}, // rosto >= 40 não zera
		{clan: 4, face: 1, mantle: 543, want: 4},  // invocação fica com 4
		{clan: 2, face: 1, mantle: 549, want: 2},
	} {
		if got := mantleClan(tt.clan, tt.face, tt.mantle); got != tt.want {
			t.Errorf("mantleClan(%d, %d, %d) = %d, want %d", tt.clan, tt.face, tt.mantle, got, tt.want)
		}
	}
}

// readKingdomPanels coleta os textos de MessagePanel até a linha silenciar; o
// limite cobre 16 safiras avulsas mais a capa e o SetClan.
func readKingdomPanels(t *testing.T, c net.Conn) []string {
	t.Helper()
	var out []string
	for range 40 {
		ty, p, ok := readMaybe(t, c)
		if !ok {
			break
		}
		if ty == protocol.MsgMessagePanel {
			out = append(out, cstr(p))
		}
	}
	return out
}

type kingdomBrokerCase struct {
	name      string
	now       time.Time
	clan      uint8
	cape      int16
	confirm   int32
	carry     []int16
	wantPanel string
	wantCape  int16
	wantClan  uint8
	wantCarry []int16 // carry depois; nil = igual ao de antes
}

// TestKingdomBroker porta o KINGDOM (_MSG_Quest.cpp:1128-1244, issue #463).
func TestKingdomBroker(t *testing.T) {
	var (
		wednesday = time.Date(2026, 12, 9, 12, 0, 0, 0, time.Local)
		saturday  = time.Date(2026, 12, 12, 12, 0, 0, 0, time.Local)
		sunday    = time.Date(2026, 12, 13, 12, 0, 0, 0, time.Local)
		needText  = fmt.Sprintf(kingdomExitNeedSapphire, 16)
	)
	const s1, s10 = sapphireUnit1, sapphireUnit10
	ones := func(n int) []int16 {
		out := make([]int16, n)
		for i := range out {
			out[i] = s1
		}
		return out
	}

	tests := []kingdomBrokerCase{
		{name: "sábado recusa", now: saturday, clan: 7, cape: 543, confirm: 1, carry: []int16{s10, s10},
			wantPanel: kingdomExitWeekend, wantCape: 543, wantClan: 7},
		{name: "domingo recusa", now: sunday, clan: 8, cape: 544, confirm: 1, carry: []int16{s10, s10},
			wantPanel: kingdomExitWeekend, wantCape: 544, wantClan: 8},
		{name: "sem reino recebe Bless2", now: wednesday, clan: 0, cape: 0, confirm: 1, carry: []int16{s10, s10},
			wantPanel: msgKingBless2, wantCape: 0, wantClan: 0},
		{name: "Clan 7 com capa neutra não é de reino", now: wednesday, clan: 7, cape: 549, confirm: 1, carry: []int16{s10, s10},
			wantPanel: msgKingBless2, wantCape: 549, wantClan: 7},
		{name: "confirm 0 avisa", now: wednesday, clan: 7, cape: 543, confirm: 0, carry: []int16{s10, s10},
			wantPanel: kingdomExitLeaving, wantCape: 543, wantClan: 7},
		{name: "15 safiras não bastam", now: wednesday, clan: 7, cape: 543, confirm: 1, carry: ones(15),
			wantPanel: needText, wantCape: 543, wantClan: 7},
		{name: "16 safiras avulsas", now: wednesday, clan: 7, cape: 543, confirm: 1, carry: append(ones(16), s1),
			wantPanel: msgKingBless1, wantCape: 549, wantClan: 0, wantCarry: append(make([]int16, 16), s1)},
		{name: "697 antes do pacote", now: wednesday, clan: 8, cape: 544, confirm: 1,
			carry:     []int16{s1, s1, s10, s1, s1, s1, s1, s1},
			wantPanel: msgKingBless2, wantCape: 549, wantClan: 0,
			wantCarry: []int16{0, 0, 0, 0, 0, 0, 0, s1}},
		{name: "dois pacotes, o segundo sem troco", now: wednesday, clan: 7, cape: 545, confirm: 1,
			carry:     []int16{s10, s10, s1},
			wantPanel: msgKingBless1, wantCape: 548, wantClan: 0,
			wantCarry: []int16{0, 0, s1}},
		{name: "seis 697 e um pacote", now: wednesday, clan: 7, cape: 3191, confirm: 1,
			carry:     []int16{s1, s1, s1, s1, s1, s1, s10, s10},
			wantPanel: msgKingBless1, wantCape: 3193, wantClan: 0,
			wantCarry: []int16{0, 0, 0, 0, 0, 0, 0, s10}},
	}
	// Cada capa de reino vira a neutra (_MSG_Quest.cpp:1196-1209).
	for _, m := range []struct {
		from, to int16
		clan     uint8
	}{
		{543, 549, 7}, {544, 549, 8}, {545, 548, 7}, {546, 548, 8},
		{3191, 3193, 7}, {3192, 3193, 8}, {3194, 3196, 7}, {3195, 3196, 8},
		{3197, 3199, 7}, {3198, 3199, 8},
	} {
		want := msgKingBless2
		if m.clan == clanHekalotia {
			want = msgKingBless1
		}
		tests = append(tests, kingdomBrokerCase{name: fmt.Sprintf("capa %d", m.from), now: wednesday, clan: m.clan, cape: m.from, confirm: 1,
			carry: []int16{s10, s10}, wantPanel: want, wantCape: m.to, wantClan: 0, wantCarry: []int16{0, 0}})
	}

	addr, d, w, _ := startKefraServer(t, perzenDB(0))
	c := enterWorld(t, addr)
	defer c.Close()
	var npc int
	var realNow func() time.Time
	runInLoop(t, w, func() {
		npc = w.SpawnMob(npcTemplate(t, "Kingdom_Broker"), 6, 6)
		realNow = d.now
	})
	defer runInLoop(t, w, func() { d.now = realNow })

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var setClans uint32
			runInLoop(t, w, func() {
				s, e := w.SessionByName("Hero")
				now := tt.now
				d.now = func() time.Time { return now }
				e.Clan = tt.clan
				e.Equip[0] = world.Item{Index: 1}
				e.Equip[capeEquipSlot] = world.Item{Index: tt.cape}
				e.Carry = [len(e.Carry)]world.Item{}
				for i, idx := range tt.carry {
					e.Carry[i].Index = idx
				}
				setClans = w.SentOfType(s, protocol.MsgSetClan)
				d.quest(w, s, protocol.Header{}, protocol.EncodeStandardParm2(int32(npc), tt.confirm))
			})
			if got := readKingdomPanels(t, c); len(got) != 1 || got[0] != tt.wantPanel {
				t.Errorf("panels = %q, want [%q]", got, tt.wantPanel)
			}
			runInLoop(t, w, func() {
				s, e := w.SessionByName("Hero")
				if e.Equip[capeEquipSlot].Index != tt.wantCape {
					t.Errorf("capa = %d, want %d", e.Equip[capeEquipSlot].Index, tt.wantCape)
				}
				if e.Clan != tt.wantClan {
					t.Errorf("Clan = %d, want %d", e.Clan, tt.wantClan)
				}
				wantCarry := tt.wantCarry
				if wantCarry == nil {
					wantCarry = tt.carry
				}
				for i, idx := range wantCarry {
					if e.Carry[i].Index != idx {
						t.Errorf("Carry[%d] = %d, want %d", i, e.Carry[i].Index, idx)
					}
				}
				wantSetClan := uint32(0)
				if tt.wantCarry != nil {
					wantSetClan = 1
				}
				if got := w.SentOfType(s, protocol.MsgSetClan) - setClans; got != wantSetClan {
					t.Errorf("SetClan = %d, want %d", got, wantSetClan)
				}
			})
		})
	}
}

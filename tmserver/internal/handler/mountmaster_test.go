package handler

import (
	"fmt"
	"testing"

	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/content"
	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/protocol"
	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/rng"
	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/world"
)

// TestMountMasterRouting fixa a rota do issue #457 nos templates reais: só o
// M._de_Montaria tem o byte MOB.Merchant 58.
func TestMountMasterRouting(t *testing.T) {
	_, _, w, _ := startKefraServer(t, perzenDB(0))
	for _, tt := range []struct {
		tmpl string
		want bool
	}{{"M._de_Montaria", true}, {"C._de_Montaria", false}, {"GodGovernment", false}, {"Curandeiro", false}} {
		runInLoop(t, w, func() {
			id := w.SpawnMob(npcTemplate(t, tt.tmpl), 20, 20)
			if id < world.MaxUser {
				t.Fatal("spawn failed")
			}
			if got := isMountMasterNPC(w.Entity(id)); got != tt.want {
				t.Errorf("isMountMasterNPC(%s) = %v, want %v", tt.tmpl, got, tt.want)
			}
		})
	}
}

// TestMountCureNamesMatchItemList confere a tabela de nomes contra o
// g_pItemList (Release/Common/ItemList.csv).
func TestMountCureNamesMatchItemList(t *testing.T) {
	items, err := content.LoadItemList("../../../Release/Common/ItemList.csv")
	if err != nil {
		t.Fatal(err)
	}
	for i, name := range mountCureNames {
		e, ok := items.Get(mountCureFirst + i)
		if !ok || e.Name != name {
			t.Errorf("item %d: name %q, ItemList %q (ok=%v)", mountCureFirst+i, name, e.Name, ok)
		}
	}
	got := fmt.Sprintf(curePrice, mountCureNames[2362-mountCureFirst], 100000)
	if want := "Se deseja curar Lobo, o custo ser\xe1 de 100000 Gold."; got != want {
		t.Errorf("quote = %q, want %q", got, want)
	}
}

// TestCureMountVit cobre o vit - rand()%3 e o corte em vit > 0.
func TestCureMountVit(t *testing.T) {
	for _, tt := range []struct {
		vit, roll, want int
		ok              bool
	}{
		{vit: 10, roll: 0, want: 10, ok: true},
		{vit: 10, roll: 4, want: 9, ok: true},
		{vit: 3, roll: 41, want: 1, ok: true},
		{vit: 2, roll: 2, want: 0, ok: false},
		{vit: 1, roll: 0, want: 1, ok: true},
		{vit: 1, roll: 1, want: 0, ok: false},
		{vit: 0, roll: 0, want: 0, ok: false},
	} {
		got, ok := cureMountVit(tt.vit, tt.roll)
		if got != tt.want || ok != tt.ok {
			t.Errorf("cureMountVit(%d, %d) = %d, %v; want %d, %v", tt.vit, tt.roll, got, ok, tt.want, tt.ok)
		}
	}
}

func testMount(index int16, hp uint16, vit uint8) world.Item {
	it := world.Item{Index: index}
	putShort(&it.Effects[0], hp)
	it.Effects[1] = world.Effect{Effect: 40, Value: vit} // nível 40
	it.Effects[2] = world.Effect{Effect: 0, Value: 7}    // ração 0, abates 7
	return it
}

// TestMountMaster porta o MOUNT_MASTER (_MSG_Quest.cpp:171-236, issue #457)
// com o rand() semeado em 1 (o primeiro rand() é 41, então a cura tira 2 de
// vitalidade). Casos MT-22..MT-25 do roteiro.
func TestMountMaster(t *testing.T) {
	addr, d, w, _ := startKefraServer(t, perzenDB(0))
	c := enterWorld(t, addr)
	defer c.Close()
	const price = 100000
	var npc int
	runInLoop(t, w, func() {
		npc = w.SpawnMob(npcTemplate(t, "M._de_Montaria"), 6, 6)
		d.itemPrices = map[int]int32{2362: price, 2330: 30000}
	})

	cured := testMount(2362, mountCuredHP, 1)
	cured.Effects[2].Effect = mountCuredFeed
	tests := []struct {
		name      string
		mount     world.Item
		coin      int32
		confirm   int32
		wantMount world.Item
		wantCoin  int32
		wantSays  uint32 // falas do NPC (SendSay)
		wantPanel uint32 // SendClientMessage
	}{
		{name: "MT-23 montaria viva", mount: testMount(2362, 30, 5), coin: price, confirm: 1,
			wantMount: testMount(2362, 30, 5), wantCoin: price, wantSays: 1},
		{name: "sem montaria", coin: price, confirm: 1, wantCoin: price, wantSays: 1},
		{name: "montaria temporaria fora da faixa", mount: world.Item{Index: 3980}, coin: price, confirm: 1,
			wantMount: world.Item{Index: 3980}, wantCoin: price, wantSays: 1},
		{name: "MT-22 confirm 0 fala o preco", mount: testMount(2362, 0, 3), coin: price,
			wantMount: testMount(2362, 0, 3), wantCoin: price, wantSays: 1},
		{name: "MT-24 sem gold", mount: testMount(2362, 0, 3), coin: price - 1, confirm: 1,
			wantMount: testMount(2362, 0, 3), wantCoin: price - 1, wantPanel: 1},
		{name: "MT-22 cura", mount: testMount(2362, 0, 3), coin: price + 5, confirm: 1,
			wantMount: cured, wantCoin: 5, wantSays: 1},
		{name: "MT-25 vitalidade 1 apaga o slot e cobra", mount: testMount(2362, 0, 1), coin: price, confirm: 1,
			wantCoin: 0, wantSays: 1},
		{name: "vitalidade 2 chega a 0", mount: testMount(2362, 0, 2), coin: price, confirm: 1,
			wantCoin: 0, wantSays: 1},
		{name: "cria morta usa o preco da cria", mount: testMount(2330, 0, 50), coin: 30000, confirm: 1,
			wantMount: func() world.Item {
				m := testMount(2330, mountCuredHP, 48)
				m.Effects[2].Effect = mountCuredFeed
				return m
			}(), wantSays: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			runInLoop(t, w, func() {
				s, e := w.SessionByName("Hero")
				e.Equip[mountEquipSlot] = tt.mount
				e.Coin = tt.coin
				*w.Rand() = *rng.NewSeeded(1)
				says := w.SentOfType(s, protocol.MsgMessageChat)
				panels := w.SentOfType(s, protocol.MsgMessagePanel)

				d.quest(w, s, protocol.Header{}, protocol.EncodeStandardParm2(int32(npc), tt.confirm))

				if got := e.Equip[mountEquipSlot]; got != tt.wantMount {
					t.Errorf("Equip[14] = %+v, want %+v", got, tt.wantMount)
				}
				if e.Coin != tt.wantCoin {
					t.Errorf("Coin = %d, want %d", e.Coin, tt.wantCoin)
				}
				if got := w.SentOfType(s, protocol.MsgMessageChat) - says; got != tt.wantSays {
					t.Errorf("NPC lines = %d, want %d", got, tt.wantSays)
				}
				if got := w.SentOfType(s, protocol.MsgMessagePanel) - panels; got != tt.wantPanel {
					t.Errorf("panels = %d, want %d", got, tt.wantPanel)
				}
			})
		})
	}
}

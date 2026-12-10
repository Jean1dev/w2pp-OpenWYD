package handler

import (
	"net"
	"testing"

	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/protocol"
	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/rng"
	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/world"
)

// TestArzanDragonRouting: só o Dragao_de_Azran tem o byte MOB.Merchant 62.
func TestArzanDragonRouting(t *testing.T) {
	_, _, w, _ := startKefraServer(t, perzenDB(0))
	for _, tt := range []struct {
		tmpl string
		want bool
	}{{"Dragao_de_Azran", true}, {"GodGovernment", false}, {"M._de_Montaria", false}, {"Ferreiro_Azran", false}} {
		runInLoop(t, w, func() {
			id := w.SpawnMob(npcTemplate(t, tt.tmpl), 20, 20)
			if id < world.MaxUser {
				t.Fatal("spawn failed")
			}
			if got := isArzanDragonNPC(w.Entity(id)); got != tt.want {
				t.Errorf("isArzanDragonNPC(%s) = %v, want %v", tt.tmpl, got, tt.want)
			}
		})
	}
}

// arzanKit monta um inventário com os materiais em slots separados a partir de
// start: n[k] slots do material 1721+k, na ordem 1721..1725.
func arzanKit(start int, n [5]int) map[int]world.Item {
	inv := map[int]world.Item{}
	slot := start
	for k, c := range n {
		for range c {
			inv[slot] = world.Item{Index: int16(arzanFirstMaterial + k)}
			slot++
		}
	}
	return inv
}

// drainTexts lê o que o servidor mandou até o silêncio e devolve as falas de
// NPC (SendSay) e os painéis (SendClientMessage).
func drainTexts(t *testing.T, c net.Conn) (says, panels []string) {
	t.Helper()
	for {
		h, p, ok := readMaybeHeader(t, c)
		if !ok {
			return says, panels
		}
		switch h.Type {
		case protocol.MsgMessageChat:
			says = append(says, cstr(p))
		case protocol.MsgMessagePanel:
			panels = append(panels, cstr(p))
		}
	}
}

// TestArzanDragon porta o ARZAN_DRAGON (_MSG_Quest.cpp:1398-1469, issue #458)
// com o rand() semeado em 1: o primeiro rand() é 41, então a sanc é 41%4 = 1.
// Casos AZ-01..AZ-05 do roteiro mais a falta de cada material.
func TestArzanDragon(t *testing.T) {
	addr, d, w, _ := startKefraServer(t, perzenDB(0))
	c := enterWorld(t, addr)
	defer c.Close()
	var npc int
	runInLoop(t, w, func() { npc = w.SpawnMob(npcTemplate(t, "Dragao_de_Azran"), 6, 6) })
	drainTexts(t, c)

	griupan := world.Item{Index: arzanGriupan}
	griupan.Effects[0] = world.Effect{Effect: efSanc, Value: 1}
	full := [5]int{10, 2, 4, 1, 1}
	const enough = arzanDragonCoin + 5

	type tc struct {
		name      string
		inv       map[int]world.Item
		coin      int32
		want      map[int]world.Item // inventário esperado; nil = igual ao inicial
		wantCoin  int32
		wantSay   string
		wantPanel string
	}
	tests := []tc{
		{name: "AZ-05 sem gold", inv: arzanKit(0, full), coin: arzanDragonCoin - 1,
			wantCoin: arzanDragonCoin - 1, wantSay: snowimpNeed2MGold},
		// O gold é checado antes dos materiais (_MSG_Quest.cpp:1400 vs :1419).
		{name: "sem gold e sem materiais", inv: map[int]world.Item{}, coin: 0, wantSay: snowimpNeed2MGold},
		{name: "AZ-03 bolas de neve empilhadas", coin: enough, wantCoin: enough, wantSay: need5Materials,
			inv: func() map[int]world.Item {
				inv := arzanKit(1, [5]int{0, 2, 4, 1, 1})
				stack := world.Item{Index: arzanFirstMaterial}
				stack.Effects[0] = world.Effect{Effect: 61, Value: 10} // EF_AMOUNT 10: conta 1 slot
				inv[0] = stack
				return inv
			}()},
		{name: "9 bolas de neve", inv: arzanKit(0, [5]int{9, 2, 4, 1, 1}), coin: enough, wantCoin: enough, wantSay: need5Materials},
		{name: "1 galho", inv: arzanKit(0, [5]int{10, 1, 4, 1, 1}), coin: enough, wantCoin: enough, wantSay: need5Materials},
		{name: "3 freixos", inv: arzanKit(0, [5]int{10, 2, 3, 1, 1}), coin: enough, wantCoin: enough, wantSay: need5Materials},
		{name: "AZ-04 sem chapeu", inv: arzanKit(0, [5]int{10, 2, 4, 0, 1}), coin: enough, wantCoin: enough, wantSay: need5Materials},
		{name: "sem cenoura", inv: arzanKit(0, [5]int{10, 2, 4, 1, 0}), coin: enough, wantCoin: enough, wantSay: need5Materials},
		{name: "AZ-01 sucesso", inv: arzanKit(0, full), coin: enough, wantCoin: 5,
			want: map[int]world.Item{0: griupan}, wantPanel: snowimpCreateSuccess},
		// Sobra a 11ª Bola de Neve: o legado apaga só os 10 primeiros slots.
		{name: "AZ-02 onze bolas de neve", inv: arzanKit(0, [5]int{11, 2, 4, 1, 1}), coin: arzanDragonCoin,
			want: map[int]world.Item{0: griupan, 10: {Index: arzanFirstMaterial}}, wantPanel: snowimpCreateSuccess},
		// Materiais espalhados, em ordem trocada e entre outros itens: a
		// contagem por slot aceita, só os slots dos materiais somem e o Griupan
		// vai para o primeiro slot livre (PutItem).
		{name: "materiais espalhados", coin: enough, wantCoin: 5, wantPanel: snowimpCreateSuccess,
			inv: func() map[int]world.Item {
				inv := map[int]world.Item{0: {Index: 1725}, 1: {Index: 412}, 2: {Index: 1724}, 29: {Index: 1722}}
				for i := range 4 {
					inv[3+i] = world.Item{Index: 1723}
				}
				inv[7] = world.Item{Index: 1722}
				for i := range 10 {
					inv[10+2*i] = world.Item{Index: 1721}
				}
				return inv
			}(),
			want: map[int]world.Item{0: griupan, 1: {Index: 412}}},
		// Material que a contagem não vê: além do MaxCarry (sem bolsa do
		// andarilho) o slot fica fora do laço do legado.
		{name: "material fora do MaxCarry", coin: enough, wantCoin: enough, wantSay: need5Materials,
			inv: func() map[int]world.Item {
				inv := arzanKit(0, [5]int{10, 2, 4, 1, 0})
				inv[world.MaxCarry-1] = world.Item{Index: 1725}
				return inv
			}()},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			want := tt.want
			if want == nil {
				want = tt.inv
			}
			runInLoop(t, w, func() {
				s, e := w.SessionByName("Hero")
				e.Carry = [world.MaxCarry]world.Item{}
				for i, it := range tt.inv {
					e.Carry[i] = it
				}
				e.Coin = tt.coin
				*w.Rand() = *rng.NewSeeded(1)

				d.quest(w, s, protocol.Header{}, protocol.EncodeStandardParm2(int32(npc), 1))

				for i, got := range e.Carry {
					if got != want[i] {
						t.Errorf("Carry[%d] = %+v, want %+v", i, got, want[i])
					}
				}
				if e.Coin != tt.wantCoin {
					t.Errorf("Coin = %d, want %d", e.Coin, tt.wantCoin)
				}
			})
			says, panels := drainTexts(t, c)
			wantSays, wantPanels := []string{}, []string{}
			if tt.wantSay != "" {
				wantSays = []string{tt.wantSay}
			}
			if tt.wantPanel != "" {
				wantPanels = []string{tt.wantPanel}
			}
			if len(says) != len(wantSays) || (len(says) == 1 && says[0] != wantSays[0]) {
				t.Errorf("NPC lines = %q, want %q", says, wantSays)
			}
			if len(panels) != len(wantPanels) || (len(panels) == 1 && panels[0] != wantPanels[0]) {
				t.Errorf("panels = %q, want %q", panels, wantPanels)
			}
		})
	}
}

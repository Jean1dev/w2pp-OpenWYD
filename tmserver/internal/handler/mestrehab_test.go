package handler

import (
	"testing"

	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/level"
	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/protocol"
	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/world"
)

func TestMestreHabRouting(t *testing.T) {
	_, _, w, _ := startKefraServer(t, perzenDB(0))
	for _, tt := range []struct {
		tmpl string
		want bool
	}{{"Mestre_Haby", true}, {"Treinador1", false}, {"Uxmal", false}} {
		runInLoop(t, w, func() {
			id := w.SpawnMob(npcTemplate(t, tt.tmpl), 20, 20)
			if id < world.MaxUser {
				t.Fatal("spawn failed")
			}
			if got := isMestreHabNPC(w.Entity(id)); got != tt.want {
				t.Errorf("isMestreHabNPC(%s) = %v, want %v", tt.tmpl, got, tt.want)
			}
		})
	}
}

// TestMestreHab ports MESTREHAB (_MSG_Quest.cpp:1746-1893, issue #433): the
// price quote, the armor and sapphire refusals, both payments (sapphires in
// slot order, or one Retorno da Habilidade instead) and the reset of up to 100
// points per attribute back into ScoreBonus.
func TestMestreHab(t *testing.T) {
	addr, d, w, _ := startKefraServer(t, perzenDB(0))
	c := enterWorld(t, addr)
	defer c.Close()
	var npc int
	runInLoop(t, w, func() { npc = w.SpawnMob(npcTemplate(t, "Mestre_Haby"), 6, 6) })

	sapphires := func(n int) []int16 {
		out := make([]int16, n)
		for i := range out {
			out[i] = itemSapphire
		}
		return out
	}
	tests := []struct {
		name      string
		confirm   int32
		armor     bool
		carry     []int16
		wantReset bool
		wantCarry []int16 // the carry left afterwards, from slot 0
	}{
		{name: "confirm 0 quotes the price", carry: sapphires(30), wantCarry: sapphires(30)},
		{name: "armor refuses", confirm: 1, armor: true, carry: sapphires(30), wantCarry: sapphires(30)},
		{name: "29 sapphires refuse", confirm: 1, carry: sapphires(29), wantCarry: sapphires(29)},
		{name: "20 sapphires and one 4131", confirm: 1, carry: append(sapphires(20), itemSapphire10), wantReset: true},
		// 4131 first: 10 + 25 clamps to 30, so the last 5 sapphires survive.
		{name: "clamps to 30 in slot order", confirm: 1, carry: append([]int16{itemSapphire10}, sapphires(25)...), wantReset: true,
			wantCarry: append(make([]int16, 21), sapphires(5)...)},
		{name: "retorno replaces the sapphires", confirm: 1, carry: append([]int16{itemSapphire, itemSapphire, itemRetornoHab}, sapphires(3)...), wantReset: true,
			wantCarry: append([]int16{itemSapphire, itemSapphire, 0}, sapphires(3)...)},
		{name: "retorno alone", confirm: 1, carry: []int16{itemRetornoHab}, wantReset: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			runInLoop(t, w, func() {
				s, e := w.SessionByName("Hero")
				e.Class, e.ClassMaster, e.Level = 0, classMasterMortal, 50
				// Class 0 base is 8/4/7/6: Str and Con are past the 100 cap, Int is under it.
				e.BaseStr, e.BaseInt, e.BaseDex, e.BaseCon = 158, 50, 7, 106
				e.Carry = [world.MaxCarry]world.Item{}
				for i, idx := range tt.carry {
					e.Carry[i] = world.Item{Index: idx}
				}
				e.Equip[1] = world.Item{}
				if tt.armor {
					e.Equip[1] = world.Item{Index: 1101}
				}
				chats := w.SentOfType(s, protocol.MsgMessageChat)

				d.quest(w, s, protocol.Header{}, protocol.EncodeStandardParm2(int32(npc), tt.confirm))

				wantStats := [4]int16{158, 50, 7, 106}
				if tt.wantReset {
					wantStats = [4]int16{58, 4, 7, 6}
				}
				if got := [4]int16{e.BaseStr, e.BaseInt, e.BaseDex, e.BaseCon}; got != wantStats {
					t.Errorf("base stats = %v, want %v", got, wantStats)
				}
				for i := range 30 {
					var want int16
					if i < len(tt.wantCarry) {
						want = tt.wantCarry[i]
					}
					if e.Carry[i].Index != want {
						t.Errorf("Carry[%d] = %d, want %d", i, e.Carry[i].Index, want)
					}
				}
				if tt.wantReset {
					if want := uint16(level.ScoreBonus(0, 50, 58, 4, 7, 6)); e.ScoreBonus != want {
						t.Errorf("ScoreBonus = %d, want %d", e.ScoreBonus, want)
					}
					if hp, mp := baseHpMp(classMasterMortal, 0, 6, 4, 50); e.BaseMaxHP != hp || e.BaseMaxMP != mp {
						t.Errorf("BaseMaxHP/MP = %d/%d, want %d/%d", e.BaseMaxHP, e.BaseMaxMP, hp, mp)
					}
				} else if got := w.SentOfType(s, protocol.MsgMessageChat) - chats; got != 1 {
					t.Errorf("NPC lines = %d, want 1", got)
				}
			})
		})
	}
}

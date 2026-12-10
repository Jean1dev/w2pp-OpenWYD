package handler

import (
	"testing"

	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/protocol"
	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/rng"
	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/world"
)

// TestGuardaRealRouting fixa a rota do issue #462 nos templates do conteúdo:
// MOB.Merchant 100 + EF_GRADE0 30 são o Guarda_da_Sorte e o Egroj; os outros
// NPCs Merchant 100 de grade próxima não entram.
func TestGuardaRealRouting(t *testing.T) {
	tests := []struct {
		tmpl string
		want bool
	}{
		{"Guarda_da_Sorte", true},
		{"Egroj", true},
		{"Erdna", false},
		{"Otaner", false},
		{"Sobrevivente", false},
		{"Lider_Aprendiz", false},
	}
	_, _, w, _ := startKefraServer(t, perzenDB(0))
	for _, tt := range tests {
		t.Run(tt.tmpl, func(t *testing.T) {
			runInLoop(t, w, func() {
				id := w.SpawnMob(npcTemplate(t, tt.tmpl), 20, 20)
				if id < world.MaxUser {
					t.Fatal("spawn failed")
				}
				if got := isGuardaRealNPC(w.Entity(id)); got != tt.want {
					t.Errorf("isGuardaRealNPC = %v, want %v", got, tt.want)
				}
			})
		})
	}
}

// TestGuardaReal troca a Bolsa da Sorte com rand() semeado. Os seeds dão, no
// LCG do MSVC, o primeiro rand()%100 indicado: 1->41, 90->32, 39->65, 131->66,
// 42->75. O 32 cairia no ramo `_rd < 33` (quantidade 2) se ele fosse alcançável.
func TestGuardaReal(t *testing.T) {
	addr, d, w, _ := startKefraServer(t, perzenDB(0))
	c := enterWorld(t, addr)
	defer c.Close()
	var npc int
	runInLoop(t, w, func() { npc = w.SpawnMob(npcTemplate(t, "Guarda_da_Sorte"), 6, 6) })

	bolsa := world.Item{Index: itemBolsaDaSorte}
	filler := world.Item{Index: 1}
	bau := func(qty uint8) world.Item {
		return world.Item{Index: itemBauDeRunas, Effects: [3]world.Effect{{Effect: efAmount, Value: qty}}}
	}
	tests := []struct {
		name  string
		setup func(e *world.Entity)
		seed  uint32
		want  map[int]world.Item // slots conferidos depois da troca
		rolls int                // rand() consumidos
	}{
		{name: "sem bolsa nada muda", seed: 1,
			setup: func(e *world.Entity) { e.Carry[2] = filler },
			want:  map[int]world.Item{0: {}, 2: filler}},
		{name: "rd 41 da quantidade 1 no primeiro slot livre", seed: 1, rolls: 1,
			setup: func(e *world.Entity) { e.Carry[3] = bolsa },
			want:  map[int]world.Item{0: bau(1), 3: {}}},
		{name: "rd 32 nunca da quantidade 2", seed: 90, rolls: 1,
			setup: func(e *world.Entity) { e.Carry[0] = bolsa },
			want:  map[int]world.Item{0: bau(1)}},
		{name: "rd 65 ainda e quantidade 1", seed: 39, rolls: 1,
			setup: func(e *world.Entity) { e.Carry[0] = bolsa },
			want:  map[int]world.Item{0: bau(1)}},
		{name: "rd 66 da quantidade 3", seed: 131, rolls: 1,
			setup: func(e *world.Entity) { e.Carry[0] = bolsa },
			want:  map[int]world.Item{0: bau(3)}},
		{name: "rd 75 da quantidade 3", seed: 42, rolls: 1,
			setup: func(e *world.Entity) { e.Carry[0] = bolsa },
			want:  map[int]world.Item{0: bau(3)}},
		{name: "so a primeira bolsa e consumida", seed: 1, rolls: 1,
			setup: func(e *world.Entity) { e.Carry[1], e.Carry[4] = bolsa, bolsa },
			want:  map[int]world.Item{0: bau(1), 1: {}, 4: bolsa}},
		{name: "carry cheio recebe o bau no slot da bolsa", seed: 42, rolls: 1,
			setup: func(e *world.Entity) {
				for i := 0; i < activeCarryLimit(e); i++ {
					e.Carry[i] = filler
				}
				e.Carry[5] = bolsa
			},
			want: map[int]world.Item{0: filler, 5: bau(3)}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			runInLoop(t, w, func() {
				s, e := w.SessionByName("Hero")
				e.Carry = [world.MaxCarry]world.Item{}
				tt.setup(e)
				*w.Rand() = *rng.NewSeeded(tt.seed)
				says := w.SentOfType(s, protocol.MsgMessageChat)

				d.quest(w, s, protocol.Header{}, protocol.EncodeStandardParm2(int32(npc), 0))

				for slot, want := range tt.want {
					if e.Carry[slot] != want {
						t.Errorf("Carry[%d] = %+v, want %+v", slot, e.Carry[slot], want)
					}
				}
				ref := rng.NewSeeded(tt.seed)
				for range tt.rolls {
					ref.Rand()
				}
				if got, want := w.Rand().Rand(), ref.Rand(); got != want {
					t.Errorf("rand() consumido diverge: next = %d, want %d (%d calls)", got, want, tt.rolls)
				}
				if tt.rolls == 0 && w.SentOfType(s, protocol.MsgMessageChat)-says == 0 {
					t.Error("o NPC não pediu a Bolsa da Sorte")
				}
			})
		})
	}
}

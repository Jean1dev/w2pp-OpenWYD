package handler

import (
	"testing"

	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/protocol"
	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/world"
)

// TestHealerRouting: o Curandeiro casa pelo byte 17 = 200 e não pelo
// CurrentScore.Merchant 13 que divide com o Shaman.
func TestHealerRouting(t *testing.T) {
	_, _, w, _ := startKefraServer(t, perzenDB(0))
	for _, tt := range []struct {
		tmpl string
		want bool
	}{{"Curandeiro", true}, {"Orc_Curandeiro", false}, {"Shaman", false}, {"Jeffi", false}} {
		runInLoop(t, w, func() {
			id := w.SpawnMob(npcTemplate(t, tt.tmpl), 20, 20)
			if id < world.MaxUser {
				t.Fatal("spawn failed")
			}
			if got := isHealerNPC(w.Entity(id)); got != tt.want {
				t.Errorf("isHealerNPC(%s) = %v, want %v", tt.tmpl, got, tt.want)
			}
		})
	}
}

// TestHealerOutOfReach fixa a checagem bugada do legado: só X < 2116 recusa.
func TestHealerOutOfReach(t *testing.T) {
	for _, tt := range []struct {
		x, y int16
		want bool
	}{
		{2120, 2125, false},
		{2116, 2060, false}, // Y baixo não recusa
		{2170, 2160, false},
		{2115, 2125, true},
		{2099, 2060, true},
		{2060, 2160, true},
	} {
		if got := healerOutOfReach(tt.x, tt.y); got != tt.want {
			t.Errorf("healerOutOfReach(%d, %d) = %v, want %v", tt.x, tt.y, got, tt.want)
		}
	}
}

// TestHealer porta o CURANDEIRO (_MSG_Quest.cpp:2717-2748, issue #461): casos
// CU-01..CU-03 do roteiro, pelo template real (a rota vem antes do Shaman).
func TestHealer(t *testing.T) {
	addr, d, w, _ := startKefraServer(t, perzenDB(0))
	c := enterWorld(t, addr)
	defer c.Close()
	var npc int
	runInLoop(t, w, func() { npc = w.SpawnMob(npcTemplate(t, "Curandeiro"), 6, 6) })

	tests := []struct {
		name     string
		x, y     int16
		wantHeal bool
	}{
		{name: "CU-01 Armia", x: 2120, y: 2125, wantHeal: true},
		{name: "Armia com Y baixo", x: 2116, y: 2060, wantHeal: true},
		{name: "CU-02 fora de Armia", x: 5, y: 5},
		{name: "fora de Armia em Erion", x: 2456, y: 2010},
		{name: "CU-03 X 2115", x: 2115, y: 2125},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			runInLoop(t, w, func() {
				s, e := w.SessionByName("Hero")
				oldX, oldY := e.X, e.Y
				defer func() { e.X, e.Y = oldX, oldY }()
				e.X, e.Y = tt.x, tt.y
				e.Coin = 1234
				e.HP, e.MP = 1, 0
				panels := w.SentOfType(s, protocol.MsgMessagePanel)
				scores := w.SentOfType(s, protocol.MsgUpdateScore)

				d.quest(w, s, protocol.Header{}, protocol.EncodeStandardParm2(int32(npc), 0))

				wantHP, wantMP, wantScores := int32(1), int32(0), uint32(0)
				if tt.wantHeal {
					wantHP, wantMP, wantScores = effectiveMaxHP(e), effectiveMaxMP(e), 2
				}
				if e.HP != wantHP || e.MP != wantMP {
					t.Errorf("HP/MP = %d/%d, want %d/%d", e.HP, e.MP, wantHP, wantMP)
				}
				if tt.wantHeal && (wantHP <= 1 || s.ReqHp < e.HP || s.ReqMp < e.MP) {
					t.Errorf("max HP %d, ReqHp/ReqMp %d/%d", wantHP, s.ReqHp, s.ReqMp)
				}
				if e.Coin != 1234 {
					t.Errorf("Coin = %d, want 1234", e.Coin)
				}
				if got := w.SentOfType(s, protocol.MsgMessagePanel) - panels; got != 1 {
					t.Errorf("panels = %d, want 1", got)
				}
				if got := w.SentOfType(s, protocol.MsgUpdateScore) - scores; got != wantScores {
					t.Errorf("UpdateScore = %d, want %d", got, wantScores)
				}
			})
		})
	}
}

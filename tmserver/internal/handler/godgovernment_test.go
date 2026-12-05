package handler

import (
	"testing"

	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/protocol"
	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/world"
)

// TestGodGovernmentRouting: só o GodGovernment tem o byte MOB.Merchant 68; o
// God_Government e o Deus_Governante (99) não são este NPC.
func TestGodGovernmentRouting(t *testing.T) {
	_, _, w, _ := startKefraServer(t, perzenDB(0))
	for _, tt := range []struct {
		tmpl string
		want bool
	}{{"GodGovernment", true}, {"God_Government", false}, {"Deus_Governante", false}, {"M._de_Montaria", false}} {
		runInLoop(t, w, func() {
			id := w.SpawnMob(npcTemplate(t, tt.tmpl), 20, 20)
			if id < world.MaxUser {
				t.Fatal("spawn failed")
			}
			if got := isGodGovernmentNPC(w.Entity(id)); got != tt.want {
				t.Errorf("isGodGovernmentNPC(%s) = %v, want %v", tt.tmpl, got, tt.want)
			}
		})
	}
}

// TestGodGovernment porta o GODGOVERNMENT (_MSG_Quest.cpp:2566-2597, issue
// #460): casos GV-01..GV-03 do roteiro.
func TestGodGovernment(t *testing.T) {
	addr, d, w, _ := startKefraServer(t, perzenDB(0))
	c := enterWorld(t, addr)
	defer c.Close()
	var npc int
	runInLoop(t, w, func() { npc = w.SpawnMob(npcTemplate(t, "GodGovernment"), 6, 6) })

	tests := []struct {
		name             string
		kill, pk         uint8
		wantKill, wantPK uint8
		ok               bool
	}{
		{name: "GV-01 teto 150", kill: 100, pk: 140, wantKill: 0, wantPK: 150, ok: true},
		{name: "GV-02 99 abates", kill: 99, pk: 75, wantKill: 99, wantPK: 75},
		{name: "GV-03 uma troca por clique", kill: 250, pk: 75, wantKill: 150, wantPK: 95, ok: true},
		{name: "teto do CurKill", kill: 200, pk: 10, wantKill: 100, wantPK: 30, ok: true},
		{name: "ja no teto", kill: 100, pk: 150, wantKill: 0, wantPK: 150, ok: true},
		{name: "sem abates", kill: 0, pk: 0, wantKill: 0, wantPK: 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			kill, pk, ok := godGovernmentExchange(tt.kill, tt.pk)
			if kill != tt.wantKill || pk != tt.wantPK || ok != tt.ok {
				t.Errorf("godGovernmentExchange(%d, %d) = %d, %d, %v; want %d, %d, %v",
					tt.kill, tt.pk, kill, pk, ok, tt.wantKill, tt.wantPK, tt.ok)
			}
			runInLoop(t, w, func() {
				s, e := w.SessionByName("Hero")
				e.CurKill, e.PKPoint, e.Guilty = tt.kill, tt.pk, 0
				says := w.SentOfType(s, protocol.MsgMessageChat)
				mobs := w.SentOfType(s, protocol.MsgCreateMob)
				motions := w.SentOfType(s, protocol.MsgMotion)

				d.quest(w, s, protocol.Header{}, protocol.EncodeStandardParm2(int32(npc), 0))

				if e.CurKill != tt.wantKill || e.PKPoint != tt.wantPK {
					t.Errorf("CurKill/PKPoint = %d/%d, want %d/%d", e.CurKill, e.PKPoint, tt.wantKill, tt.wantPK)
				}
				wantSays, wantFx := uint32(1), uint32(0)
				if tt.ok {
					wantSays, wantFx = 0, 1
				}
				if got := w.SentOfType(s, protocol.MsgMessageChat) - says; got != wantSays {
					t.Errorf("NPC lines = %d, want %d", got, wantSays)
				}
				if got := w.SentOfType(s, protocol.MsgCreateMob) - mobs; got != wantFx {
					t.Errorf("CreateMob = %d, want %d", got, wantFx)
				}
				if got := w.SentOfType(s, protocol.MsgMotion) - motions; got != wantFx {
					t.Errorf("Motion = %d, want %d", got, wantFx)
				}
			})
		})
	}
}

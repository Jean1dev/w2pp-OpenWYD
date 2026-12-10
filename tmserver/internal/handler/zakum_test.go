package handler

import (
	"testing"

	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/protocol"
	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/world"
)

// TestZakumRouting: o Leaky_Zakum carrega o byte MOB.Merchant 30 (ZAKUM,
// _MSG_Quest.cpp:139-140); os outros NPCs de quest não.
func TestZakumRouting(t *testing.T) {
	_, _, w, _ := startKefraServer(t, perzenDB(0))
	for _, tt := range []struct {
		tmpl string
		want bool
	}{{"Leaky_Zakum", true}, {"LeakyZakum", true}, {"GodGovernment", false}, {"M._de_Montaria", false}} {
		runInLoop(t, w, func() {
			id := w.SpawnMob(npcTemplate(t, tt.tmpl), 20, 20)
			if id < world.MaxUser {
				t.Fatal("spawn failed")
			}
			if got := isZakumNPC(w.Entity(id)); got != tt.want {
				t.Errorf("isZakumNPC(%s) = %v, want %v", tt.tmpl, got, tt.want)
			}
		})
	}
}

// TestZakumQuestText fixa as duas falas do Language.txt (222/223) e o count-1
// do _MSG_Quest.cpp:248.
func TestZakumQuestText(t *testing.T) {
	tests := []struct {
		name  string
		count int
		who   string
		want  string
	}{
		{"vazia", 0, "", "N\xe3o h\xe1 ningu\xe9m atacando o Castelo Zakum."},
		{"um jogador", 1, "Hero", "Agora Hero e 0 est\xe3o progredindo na quest."},
		{"tres jogadores", 3, "HeroB", "Agora HeroB e 2 est\xe3o progredindo na quest."},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := zakumQuestText(tt.count, tt.who); got != tt.want {
				t.Errorf("zakumQuestText(%d, %q) = %q, want %q", tt.count, tt.who, got, tt.want)
			}
		})
	}
}

// TestZakum porta o case ZAKUM (_MSG_Quest.cpp:239-250, issue #464) com dois
// jogadores: GetUserInArea conta quem está no retângulo (bordas inclusivas) e
// nomeia o último por ordem de conn.
func TestZakum(t *testing.T) {
	db := newDB()
	db.loads = map[int64]world.CharacterState{
		7:  {Slot: 0, Name: "Hero", X: 5, Y: 5, HP: 1000, MaxHP: 1000},
		11: {Slot: 0, Name: "HeroB", X: 5, Y: 5, HP: 1000, MaxHP: 1000},
	}
	addr, d, w, _ := startKefraServer(t, db)
	c1 := enterWorldAs(t, addr, "tester")
	defer c1.Close()
	c2 := enterWorldAs(t, addr, "tradeb")
	defer c2.Close()
	var npc int
	runInLoop(t, w, func() { npc = w.SpawnMob(npcTemplate(t, "Leaky_Zakum"), 6, 6) })

	type pos struct{ x, y int16 }
	out := pos{5, 5}
	tests := []struct {
		name      string
		hero, b   pos
		wantCount int
		wantLast  string // "" = vazia
	}{
		{name: "area vazia", hero: out, b: out},
		{name: "um jogador", hero: pos{2200, 1200}, b: out, wantCount: 1, wantLast: "Hero"},
		{name: "dois jogadores nomeia o ultimo conn", hero: pos{2180, 1160}, b: pos{2296, 1270}, wantCount: 2, wantLast: "HeroB"},
		{name: "fora por um tile", hero: pos{2179, 1200}, b: pos{2200, 1271}},
		{name: "so o segundo", hero: pos{2297, 1200}, b: pos{2250, 1250}, wantCount: 1, wantLast: "HeroB"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			runInLoop(t, w, func() {
				s1, e1 := w.SessionByName("Hero")
				s2, e2 := w.SessionByName("HeroB")
				if s1 == nil || s2 == nil {
					t.Fatal("players not in world")
				}
				if s1.Conn > s2.Conn {
					t.Fatalf("conn order Hero=%d HeroB=%d, want Hero first", s1.Conn, s2.Conn)
				}
				e1.X, e1.Y = tt.hero.x, tt.hero.y
				e2.X, e2.Y = tt.b.x, tt.b.y

				count, last := usersInArea(w, zakumQuestBox)
				if count != tt.wantCount || last != tt.wantLast {
					t.Errorf("usersInArea = %d, %q; want %d, %q", count, last, tt.wantCount, tt.wantLast)
				}

				says := w.SentOfType(s1, protocol.MsgMessageChat)
				d.quest(w, s1, protocol.Header{}, protocol.EncodeStandardParm2(int32(npc), 0))
				if got := w.SentOfType(s1, protocol.MsgMessageChat) - says; got != 1 {
					t.Errorf("NPC lines = %d, want 1", got)
				}
				e1.X, e1.Y, e2.X, e2.Y = 5, 5, 5, 5
			})
		})
	}
}

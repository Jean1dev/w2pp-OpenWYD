package handler

import (
	"net"
	"strings"
	"testing"

	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/protocol"
	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/world"
)

// liveMount monta uma montaria viva no formato do STRUCT_ITEM: HP (sValue) no
// stEffect[0], ração no stEffect[2].cEffect.
func liveMount(index int16, hp uint16, feed uint8) world.Item {
	it := world.Item{Index: index}
	putShort(&it.Effects[0], hp)
	it.Effects[1] = world.Effect{Effect: 10}
	it.Effects[2] = world.Effect{Effect: feed, Value: 3}
	return it
}

// TestTickMountHunger cobre a fome do passo horário (Server.cpp:4896-4922):
// toda montaria perde 4 de ração (a precedência do `- 2330 % 30` do legado faz
// o ramo de -2 nunca acontecer) e morre — HP e ração a 0 — quando a ração
// descontada não passa de 1.
func TestTickMountHunger(t *testing.T) {
	cases := []struct {
		name     string
		mount    world.Item
		wantFeed uint8
		wantHP   int16
		wantMsg  bool
	}{
		{"filhote alimentado", liveMount(2330, 500, 40), 36, 500, false},
		{"adulta alimentada", liveMount(2370, 20000, 40), 36, 20000, false},
		{"ultima hora com racao", liveMount(2340, 500, 6), 2, 500, false},
		{"filhote morre de fome", liveMount(2340, 500, 5), 0, 0, true},
		{"adulta morre de fome", liveMount(2389, 20000, 3), 0, 0, true},
		{"racao zerada", liveMount(2360, 100, 0), 0, 0, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newRefineFixture(t, alwaysRate(0), nil)
			f.e.Equip[mountEquipSlot] = tc.mount
			f.d.tickMountHunger(f.w, f.s, f.e)
			m := f.e.Equip[mountEquipSlot]
			if m.Effects[2].Effect != tc.wantFeed || mountHP(m) != tc.wantHP {
				t.Fatalf("racao %d hp %d, quer racao %d hp %d", m.Effects[2].Effect, mountHP(m), tc.wantFeed, tc.wantHP)
			}
			if m.Index != tc.mount.Index || m.Effects[1] != tc.mount.Effects[1] || m.Effects[2].Value != tc.mount.Effects[2].Value {
				t.Fatalf("a fome mexeu em outro campo: %+v -> %+v", tc.mount, m)
			}
			if got := f.w.SentOfType(f.s, protocol.MsgMessagePanel) > 0; got != tc.wantMsg {
				t.Fatalf("_NN_Mount_died enviado = %v, quer %v", got, tc.wantMsg)
			}
			if f.w.SentOfType(f.s, protocol.MsgSendItem) == 0 {
				t.Fatal("o slot da montaria não foi reenviado")
			}
		})
	}
}

// TestTickMountHungerIgnores: montaria morta, ovo, item fora da faixa e slot
// vazio não são tocados nem reenviados.
func TestTickMountHungerIgnores(t *testing.T) {
	for _, it := range []world.Item{
		liveMount(2350, 0, 40),   // já morta
		{Index: 2304},            // ovo
		liveMount(2390, 500, 40), // fora da faixa 2330-2389
		{},
	} {
		f := newRefineFixture(t, alwaysRate(0), nil)
		f.e.Equip[mountEquipSlot] = it
		f.d.tickMountHunger(f.w, f.s, f.e)
		if f.e.Equip[mountEquipSlot] != it || f.w.SentOfType(f.s, protocol.MsgSendItem) != 0 {
			t.Fatalf("%+v mudou para %+v", it, f.e.Equip[mountEquipSlot])
		}
	}
}

// TestTickIncubationHourly: o ovo equipado perde 1 de EF_INCUDELAY por passo,
// avisa com _NN_Incu_Proceed e para no 0.
func TestTickIncubationHourly(t *testing.T) {
	f := newRefineFixture(t, alwaysRate(0), nil)
	f.e.Equip[mountEquipSlot] = world.Item{Index: 2304, Effects: [3]world.Effect{2: {Effect: efIncuDelay, Value: 2}}}
	for _, want := range []int{1, 0, 0} {
		f.d.tickIncubation(f.w, f.s, f.e)
		if got := itemInstanceAbility(f.e.Equip[mountEquipSlot], efIncuDelay); got != want {
			t.Fatalf("incubacao %d, quer %d", got, want)
		}
	}
	if got := f.w.SentOfType(f.s, protocol.MsgMessagePanel); got != 2 {
		t.Fatalf("%d avisos de incubacao, quer 2", got)
	}
}

// TestRegenMobPlayer cobre o corpo extraído do sweepGuilty: o Guilty só
// decai na fase dele, o passo horário só roda no portão horário e nunca para
// personagem morto (o legado não chama RegenMob com HP 0).
func TestRegenMobPlayer(t *testing.T) {
	f := newRefineFixture(t, alwaysRate(0), nil)
	f.e.PKPoint, f.e.Guilty = 70, 2
	f.e.Equip[mountEquipSlot] = liveMount(2330, 500, 40)

	f.d.regenMobPlayer(f.w, f.s, f.e, false, false)
	if f.e.PKPoint != 70 || f.e.Guilty != 2 || f.e.Equip[mountEquipSlot].Effects[2].Effect != 40 {
		t.Fatalf("passo vazio mudou estado: pk %d guilty %d", f.e.PKPoint, f.e.Guilty)
	}

	f.d.regenMobPlayer(f.w, f.s, f.e, true, false)
	if f.e.Guilty != 1 || f.e.PKPoint != 70 {
		t.Fatalf("fase do Guilty: guilty %d pk %d", f.e.Guilty, f.e.PKPoint)
	}

	f.d.regenMobPlayer(f.w, f.s, f.e, false, true)
	if f.e.Guilty != 1 || f.e.PKPoint != 71 || f.e.Equip[mountEquipSlot].Effects[2].Effect != 36 {
		t.Fatalf("passo horario: guilty %d pk %d racao %d", f.e.Guilty, f.e.PKPoint, f.e.Equip[mountEquipSlot].Effects[2].Effect)
	}

	f.e.PKPoint = pkPointNeutral
	f.d.regenMobPlayer(f.w, f.s, f.e, false, true)
	if f.e.PKPoint != pkPointNeutral {
		t.Fatalf("PK passou do neutro: %d", f.e.PKPoint)
	}

	f.e.HP, f.e.PKPoint = 0, 70
	f.d.regenMobPlayer(f.w, f.s, f.e, false, true)
	if f.e.PKPoint != 70 || f.e.Equip[mountEquipSlot].Effects[2].Effect != 32 {
		t.Fatalf("morto avancou: pk %d racao %d", f.e.PKPoint, f.e.Equip[mountEquipSlot].Effects[2].Effect)
	}
}

func TestParseTickRegenArgs(t *testing.T) {
	cases := []struct {
		in   string
		n    int
		okay bool
	}{
		{"regen 3", 3, true},
		{"REGEN 1", 1, true},
		{"regen", 1, true},
		{"regen 200", 200, true},
		{"  regen   12 ", 12, true},
		{"regen 0", 0, false},
		{"regen -1", 0, false},
		{"regen 201", 0, false},
		{"regen x", 0, false},
		{"regen 3 4", 0, false},
		{"", 0, false},
		{"affect 3", 0, false},
	}
	for _, c := range cases {
		n, ok := parseTickRegenArgs(c.in)
		if n != c.n || ok != c.okay {
			t.Errorf("parseTickRegenArgs(%q) = %d,%v quer %d,%v", c.in, n, ok, c.n, c.okay)
		}
	}
}

func TestFormatTickRegenReply(t *testing.T) {
	mount := regenSnapshot{pkPoint: 70, feed: 40, mountHP: 500, incu: -1}
	got := formatTickRegenReply(3, mount, regenSnapshot{pkPoint: 73, feed: 28, mountHP: 500, incu: -1})
	if want := "tick regen 3: pk 70->73 racao 40->28 hpmontaria 500->500 incubacao -"; got != want {
		t.Fatalf("%q, quer %q", got, want)
	}
	egg := regenSnapshot{pkPoint: 75, feed: -1, mountHP: -1, incu: 5}
	got = formatTickRegenReply(2, egg, regenSnapshot{pkPoint: 75, feed: -1, mountHP: -1, incu: 3})
	if want := "tick regen 2: pk 75->75 racao - hpmontaria - incubacao 5->3"; got != want {
		t.Fatalf("%q, quer %q", got, want)
	}
}

// readChatWithPrefix lê quadros até o MessageChat que começa com prefix.
func readChatWithPrefix(t *testing.T, c net.Conn, prefix string) (string, bool) {
	t.Helper()
	for {
		ty, payload, ok := readMaybe(t, c)
		if !ok {
			return "", false
		}
		if ty != protocol.MsgMessageChat {
			continue
		}
		if text := cstr(payload); strings.HasPrefix(text, prefix) {
			return text, true
		}
	}
}

// TestGMTickRegen roda "/gm tick regen" de ponta a ponta (issue #466): o
// moderador avança n horas no próprio personagem e recebe o antes/depois;
// um jogador comum é recusado em silêncio e argumento inválido só devolve o uso.
func TestGMTickRegen(t *testing.T) {
	db := gmDB()
	mod := db.loads[20]
	mod.PKPoint = 70
	mod.Equip[mountEquipSlot] = liveMount(2330, 500, 40)
	db.loads[20] = mod
	pl := db.loads[22]
	pl.PKPoint = 70
	db.loads[22] = pl
	addr, stop, _ := startServerClock(t, db)
	defer stop()

	p := enterWorldAs(t, addr, "player")
	defer p.Close()
	gmFrame(t, p, "tick regen 3")
	whisperFrame(t, p, "cp", "")
	if text, ok := readChatWithPrefix(t, p, "Pontos Caos"); !ok || !strings.HasPrefix(text, "Pontos Caos atual: -5") {
		t.Fatalf("jogador comum avancou o PK: %q", text)
	}

	c := enterWorldAs(t, addr, "mod")
	defer c.Close()
	gmFrame(t, c, "tick regen 3")
	text, ok := readChatWithPrefix(t, c, "tick regen")
	if want := "tick regen 3: pk 70->73 racao 40->28 hpmontaria 500->500 incubacao -"; !ok || text != want {
		t.Fatalf("resposta %q, quer %q", text, want)
	}

	gmFrame(t, c, "tick regen 0")
	if text, ok := readChatWithPrefix(t, c, "uso:"); !ok || text != gmTickRegenUsage {
		t.Fatalf("n fora do limite: %q", text)
	}
	gmFrame(t, c, "tick regen 7")
	text, _ = readChatWithPrefix(t, c, "tick regen")
	if want := "tick regen 7: pk 73->75 racao 28->0 hpmontaria 500->0 incubacao -"; text != want {
		t.Fatalf("resposta %q, quer %q", text, want)
	}
}

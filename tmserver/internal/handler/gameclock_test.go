package handler

import (
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/content"
	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/protocol"
	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/world"
	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/worldevents"
)

// clockWorld monta um despachante com hora real controlada por *now e um mundo
// sem rede, para exercitar os comandos de relógio/eventos (issue #465).
func clockWorld(t *testing.T, now *time.Time) (*Dispatcher, *world.World, *world.Session, *world.Session) {
	t.Helper()
	log := slog.New(slog.DiscardHandler)
	d := New(Config{Log: log, Now: func() time.Time { return *now }})
	w := world.New(world.Config{GridDim: 4096}, log, nil, d.Handle)
	gm := &world.Session{Mode: world.UserPlay, AccessLevel: world.AccessModerator, AccountName: "mod"}
	player := &world.Session{Mode: world.UserPlay, AccessLevel: world.AccessPlayer, AccountName: "player"}
	return d, w, gm, player
}

func at(h, m, s int) time.Time { return time.Date(2026, 9, 24, h, m, s, 0, time.Local) }

func TestGMHourSetOffsetReset(t *testing.T) {
	now := at(12, 0, 0)
	d, w, gm, player := clockWorld(t, &now)

	d.runGMCommand(w, player, []byte("hour 10:00"))
	if d.clockOffset != 0 || w.SentOfType(player, protocol.MsgMessageChat) != 0 {
		t.Fatal("player moved the clock or got a reply")
	}

	for _, tc := range []struct {
		arg  string
		want time.Time
	}{
		{"10:02", at(10, 2, 0)},
		{"+30m", at(10, 32, 0)},
		{"-1h2m", at(9, 30, 0)},
		{"23:59:30", at(23, 59, 30)},
		{"7", at(7, 0, 0)},
		{"reset", at(12, 0, 0)},
		{"hora", at(12, 0, 0)}, // inválido: nada muda
		{"10:5", at(12, 0, 0)},
		{"24", at(12, 0, 0)},
		{"+abc", at(12, 0, 0)},
		{"+9000h", at(12, 0, 0)}, // além do limite de 366 dias
		{"status", at(12, 0, 0)},
	} {
		before := w.SentOfType(gm, protocol.MsgMessageChat)
		d.runGMCommand(w, gm, []byte("hour "+tc.arg))
		if got := d.gameNow(); !got.Equal(tc.want) {
			t.Fatalf("hour %s: game time %v, want %v", tc.arg, got, tc.want)
		}
		if w.SentOfType(gm, protocol.MsgMessageChat) != before+1 {
			t.Fatalf("hour %s: expected exactly one reply", tc.arg)
		}
	}

	// O ajuste acompanha a hora real: o relógio de jogo continua andando.
	d.runGMCommand(w, gm, []byte("hora 10:00"))
	now = now.Add(90 * time.Second)
	if got := d.gameNow(); !got.Equal(at(10, 1, 30)) {
		t.Fatalf("game clock did not advance: %v", got)
	}
	if got := d.clockStatus(); !strings.HasPrefix(got, "relogio: qui 24/09/2026 10:01:30 (ajuste -2h0m0s)") {
		t.Fatalf("status %q", got)
	}
	d.runGMCommand(w, gm, []byte("hour reset"))
	if d.clockOffset != 0 || !strings.HasSuffix(d.clockStatus(), "(hora real)") {
		t.Fatalf("reset left offset %v (%q)", d.clockOffset, d.clockStatus())
	}
}

func TestGMDay(t *testing.T) {
	now := at(15, 4, 5) // quinta-feira
	d, w, gm, _ := clockWorld(t, &now)
	for _, tc := range []struct {
		arg  string
		want time.Weekday
	}{
		{"ter", time.Tuesday},
		{"sab", time.Saturday},
		{"0", time.Sunday},
		{"sexta", time.Friday},
		{"8", time.Friday},   // inválido
		{"xyz", time.Friday}, // inválido
	} {
		d.runGMCommand(w, gm, []byte("day "+tc.arg))
		g := d.gameNow()
		if g.Weekday() != tc.want || g.Hour() != 15 || g.Minute() != 4 {
			t.Fatalf("day %s: %v", tc.arg, g)
		}
		if g.Sub(now) > 6*24*time.Hour || now.Sub(g) > 6*24*time.Hour {
			t.Fatalf("day %s left the current week: %v", tc.arg, g)
		}
	}
	d.runGMCommand(w, gm, []byte("hour reset"))
	if !d.gameNow().Equal(now) {
		t.Fatal("reset did not restore real time")
	}
}

// TestGMHourResyncsNightmare: um salto (inclusive para trás) abre a rodada da
// nova hora em vez de ficar preso pela proteção contra correção de relógio.
func TestGMHourResyncsNightmare(t *testing.T) {
	now := at(12, 30, 0)
	d, w, gm, _ := clockWorld(t, &now)
	d.tickNightmare(w)

	d.runGMCommand(w, gm, []byte("hour 10:02"))
	c := w.NightmareState().Cycles[0]
	if c.OpeningUnix != at(10, 0, 0).Unix() || !c.Available || c.Started {
		t.Fatalf("backward jump did not open the 10:00 round: %+v", c)
	}
	if got := nightmareStatusLine(d.gameNow(), 0, c); got != "pesadelo Normal: aberto, entrada ate 10:04:00, mobs 10:04:00, fim 10:19:00" {
		t.Fatalf("status %q", got)
	}
	now = now.Add(2 * time.Minute) // 10:04 de jogo: mobs
	d.tickNightmare(w)
	if c := w.NightmareState().Cycles[0]; !c.Started || c.Finished {
		t.Fatalf("round did not start at minute 4: %+v", c)
	}
	now = now.Add(15 * time.Minute) // 10:19: fim
	d.tickNightmare(w)
	if c := w.NightmareState().Cycles[0]; !c.Finished || c.Available {
		t.Fatalf("round did not end at minute 19: %+v", c)
	}

	d.runGMCommand(w, gm, []byte("hour reset"))
	if c := w.NightmareState().Cycles[0]; c.OpeningUnix != at(12, 40, 0).Unix() {
		t.Fatalf("reset did not realign to real time: %+v", c)
	}
}

func TestGMNightmareOpenClose(t *testing.T) {
	now := at(12, 7, 0) // entrada da rodada Normal de 12:00 já fechada
	d, w, gm, player := clockWorld(t, &now)
	d.tickNightmare(w)

	d.runGMCommand(w, player, []byte("nightmare abrir n"))
	if w.NightmareState().Cycles[0].Forced {
		t.Fatal("player opened a nightmare")
	}
	before := w.NightmareState()
	for _, bad := range []string{"nightmare abrir", "nightmare abrir x", "nightmare foo", "nightmare fechar"} {
		d.runGMCommand(w, gm, []byte(bad))
	}
	if w.NightmareState() != before {
		t.Fatal("invalid command changed state")
	}

	d.runGMCommand(w, gm, []byte("pesadelo abrir n"))
	c := w.NightmareState().Cycles[0]
	if !c.Forced || !c.Available || c.OpeningUnix != now.Unix() || d.clockOffset != 0 {
		t.Fatalf("forced open: %+v offset %v", c, d.clockOffset)
	}
	if got := nightmareStatusLine(now, 0, c); got != "pesadelo Normal: aberto, entrada ate 12:11:00, mobs 12:11:00, fim 12:26:00" {
		t.Fatalf("status %q", got)
	}
	now = at(12, 11, 0)
	d.tickNightmare(w)
	if c := w.NightmareState().Cycles[0]; !c.Started {
		t.Fatalf("forced round did not start 4 min later: %+v", c)
	}
	now = at(12, 21, 0) // a grade abriu 12:20, mas a rodada forçada segue
	d.tickNightmare(w)
	if c := w.NightmareState().Cycles[0]; c.OpeningUnix != at(12, 7, 0).Unix() || c.Finished {
		t.Fatalf("schedule replaced the forced round: %+v", c)
	}
	now = at(12, 26, 0)
	d.tickNightmare(w)
	if c := w.NightmareState().Cycles[0]; !c.Finished || c.Available {
		t.Fatalf("forced round did not end 19 min later: %+v", c)
	}
	now = at(12, 40, 0)
	d.tickNightmare(w)
	if c := w.NightmareState().Cycles[0]; c.Forced || c.OpeningUnix != at(12, 40, 0).Unix() || !c.Available {
		t.Fatalf("schedule did not resume: %+v", c)
	}

	// fechar encerra a rodada da grade e só a próxima abertura reabre.
	d.runGMCommand(w, gm, []byte("nightmare fechar n"))
	if c := w.NightmareState().Cycles[0]; c.Available || !c.Finished {
		t.Fatalf("close: %+v", c)
	}
	d.tickNightmare(w)
	if c := w.NightmareState().Cycles[0]; c.Available {
		t.Fatal("closed round reopened on the same opening")
	}
	if got := nightmareStatusLine(now, 0, w.NightmareState().Cycles[0]); got != "pesadelo Normal: fechado, proxima abertura 13:00:00" {
		t.Fatalf("status %q", got)
	}
	d.runGMCommand(w, gm, []byte("nightmare abrir a"))
	d.runGMCommand(w, gm, []byte("nightmare fechar todos"))
	for kind, c := range w.NightmareState().Cycles {
		if c.Available || c.Forced {
			t.Fatalf("kind %d still open: %+v", kind, c)
		}
	}
}

func TestGMPista(t *testing.T) {
	now := at(12, 5, 0)
	d, w, gm, _ := clockWorld(t, &now)
	d.tickRuneQuest(w)

	d.runGMCommand(w, gm, []byte("pista inscricao"))
	if !d.gameNow().Equal(at(12, 16, 0)) {
		t.Fatalf("inscricao: %v", d.gameNow())
	}
	if got := d.runeQuestStatus(w); got != "pista: rodada 12:00:00 min 16, inscricao aberta, entrada 12:20:00, 0 grupos" {
		t.Fatalf("status %q", got)
	}
	d.runGMCommand(w, gm, []byte("pista inscricao")) // já aberta: não mexe
	if !d.gameNow().Equal(at(12, 16, 0)) {
		t.Fatalf("second inscricao moved the clock: %v", d.gameNow())
	}

	d.runGMCommand(w, gm, []byte("pista abrir"))
	st := w.RuneQuestState()
	if !d.gameNow().Equal(at(12, 20, 0)) || st.PeriodUnix != at(12, 20, 0).Unix() || !st.Entered || st.Exited {
		t.Fatalf("abrir: game %v state %+v", d.gameNow(), st)
	}
	if got := d.runeQuestStatus(w); got != "pista: rodada 12:20:00 min 0, salas em andamento ate 12:35:00, 0 grupos" {
		t.Fatalf("status %q", got)
	}
	d.runGMCommand(w, gm, []byte("pista fechar"))
	if st := w.RuneQuestState(); !st.Exited {
		t.Fatalf("fechar: %+v", st)
	}
	d.runGMCommand(w, gm, []byte("pista xyz"))
	d.runGMCommand(w, gm, []byte("hour reset"))
	if st := w.RuneQuestState(); st.PeriodUnix != at(12, 0, 0).Unix() {
		t.Fatalf("reset did not realign the track: %+v", st)
	}
}

func TestGMTorre(t *testing.T) {
	now := at(12, 0, 0)
	d, w, gm, player := clockWorld(t, &now)
	d.runGMCommand(w, player, []byte("torre abrir"))
	if d.events.tower.Phase() != worldevents.TowerIdle {
		t.Fatal("player opened the tower")
	}
	d.runGMCommand(w, gm, []byte("torre abrir"))
	if d.events.tower.Phase() != worldevents.TowerOpen {
		t.Fatal("abrir")
	}
	if got := d.towerStatus(); got != "torre: aberta, hora 20h (seg-sex), agenda inativa (evento de novatos desligado)" {
		t.Fatalf("status %q", got)
	}
	d.runGMCommand(w, gm, []byte("tower fechar"))
	if d.events.tower.Phase() != worldevents.TowerIdle {
		t.Fatal("fechar")
	}
	for _, tc := range []struct {
		arg  string
		hour int
	}{{"hora 21", 21}, {"hora 24", 21}, {"hora", 21}, {"hora x", 21}, {"hora reset", towerDefaultHour}} {
		d.runGMCommand(w, gm, []byte("torre "+tc.arg))
		if d.events.tower.Hour != tc.hour {
			t.Fatalf("%s: hour %d", tc.arg, d.events.tower.Hour)
		}
	}
}

func TestGMCastle(t *testing.T) {
	now := at(12, 0, 0)
	d, w, gm, _ := clockWorld(t, &now)
	d.runGMCommand(w, gm, []byte("castle abrir 0"))
	if lvl, _, _ := d.events.castle.State(); lvl >= 0 {
		t.Fatal("opened without CastleQuest.txt")
	}
	d.castleQuests = []content.CastleQuest{{MobInitial: 1, MobEnd: 0, QuestTime: 100}}
	// O mundo de teste não tem jogadores; qualquer entidade serve de líder.
	gm.Conn = w.SpawnMob(kefraBossMob(0), 10, 10)
	d.runGMCommand(w, gm, []byte("castelo abrir 0"))
	if lvl, _, _ := d.events.castle.State(); lvl != 0 {
		t.Fatalf("abrir: level %d", lvl)
	}
	if got := d.castleStatus(); got != "castelo: nivel 0 em andamento, 198s restantes" {
		t.Fatalf("status %q", got)
	}
	d.runGMCommand(w, gm, []byte("castle fechar"))
	if lvl, _, _ := d.events.castle.State(); lvl >= 0 || d.castleState.Level != -1 {
		t.Fatalf("fechar: level %d persisted %+v", lvl, d.castleState)
	}
}

func TestGMNotPortedReplies(t *testing.T) {
	now := at(12, 0, 0)
	d, w, gm, _ := clockWorld(t, &now)
	for _, cmd := range []string{"rvr 1", "weekmode 2", "guildday 3"} {
		before := w.SentOfType(gm, protocol.MsgMessageChat)
		d.runGMCommand(w, gm, []byte(cmd))
		if w.SentOfType(gm, protocol.MsgMessageChat) != before+1 {
			t.Fatalf("%s: no reply", cmd)
		}
	}
	if d.clockOffset != 0 {
		t.Fatal("not-ported command moved the clock")
	}
}

// TestGMHourKefraReversible: avançar o relógio além do renascimento e voltar à
// hora real não adia o próximo Kefra em mais de uma semana.
func TestGMHourKefraReversible(t *testing.T) {
	now := time.Date(2026, 9, 21, 12, 0, 0, 0, time.Local) // segunda
	d, w := kefraEventWorld(t, &now)
	gm := &world.Session{Mode: world.UserPlay, AccessLevel: world.AccessModerator, AccountName: "mod"}
	d.tickKefra(w)
	d.runGMCommand(w, gm, []byte("hour +48h")) // quarta: passou da terça 12:00
	d.tickKefra(w)
	if st, _ := w.KefraState(); st.NextSpawnUnix != time.Date(2026, 9, 29, 12, 0, 0, 0, time.Local).Unix() {
		t.Fatalf("forward jump did not cross the spawn: %+v", st)
	}
	d.runGMCommand(w, gm, []byte("hour reset"))
	if st, _ := w.KefraState(); st.NextSpawnUnix != time.Date(2026, 9, 22, 12, 0, 0, 0, time.Local).Unix() {
		t.Fatalf("reset kept the postponed spawn: %+v", st)
	}
}

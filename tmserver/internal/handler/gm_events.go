package handler

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/world"
	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/worldevents"
)

// Comandos de GM para os eventos agendados (issue #465), no molde do
// "/gm kefra" (#451): só moderator/admin (o portão fica em runGMCommand), toda
// ação é reversível e toda resposta traz o estado atual.

// towerDefaultHour é a hora da guerra da torre (GTorreHour, Server.cpp).
const towerDefaultHour = 20

var nightmareNames = [3]string{"Normal", "Mistico", "Arcano"}

// Janelas de uma rodada de Pesadelo, contadas da abertura (tickNightmare).
const (
	nightmareEntryWindow = 4 * 60  // entrada aceita nos 4 primeiros minutos
	nightmareEndAfter    = 19 * 60 // mapa limpo e jogadores devolvidos aos 19
)

// parseNightmareKind aceita n/m/a, normal/mistico/arcano ou 0/1/2.
func parseNightmareKind(arg string) (int, bool) {
	switch arg {
	case "n", "normal", "0":
		return 0, true
	case "m", "mistico", "1":
		return 1, true
	case "a", "arcano", "2":
		return 2, true
	}
	return 0, false
}

// gmNightmare é "/gm nightmare" (ou "/gm pesadelo"):
//
//	/gm nightmare [status]                 estado das três rodadas
//	/gm nightmare abrir <n|m|a>            abre uma rodada agora: entrada por 4 min, mobs aos 4, fim aos 19
//	/gm nightmare fechar <n|m|a|todos>     encerra a rodada (limpa o mapa e devolve os jogadores)
//
// A rodada forçada não mexe no relógio; ao terminar, a grade normal (:00/:05/:10
// de cada 20 minutos) volta a valer.
func (d *Dispatcher) gmNightmare(w *world.World, s *world.Session, rest string) {
	fields := strings.Fields(strings.ToLower(rest))
	action := "status"
	if len(fields) > 0 {
		action = fields[0]
	}
	d.tickNightmare(w) // alinha a rodada corrente antes de ler ou mudar
	switch action {
	case "status":
		d.sendNightmareStatus(w, s, 0, 1, 2)
	case "abrir", "open":
		kind, ok := -1, false
		if len(fields) > 1 {
			kind, ok = parseNightmareKind(fields[1])
		}
		if !ok {
			d.sendChatText(w, s, "uso: /gm nightmare abrir <n|m|a>")
			return
		}
		d.clearNightmare(w, kind)
		st := w.NightmareState()
		st.Initialized = true
		st.Cycles[kind] = world.NightmareCycle{OpeningUnix: d.gameNow().Unix(), Available: true, Forced: true}
		w.SetNightmareState(st)
		d.log.Info("gm nightmare open", "account", s.AccountName, "kind", kind)
		d.sendNightmareStatus(w, s, kind)
	case "fechar", "close":
		var kinds []int
		if len(fields) > 1 && (fields[1] == "todos" || fields[1] == "all") {
			kinds = []int{0, 1, 2}
		} else if len(fields) > 1 {
			if kind, ok := parseNightmareKind(fields[1]); ok {
				kinds = []int{kind}
			}
		}
		if len(kinds) == 0 {
			d.sendChatText(w, s, "uso: /gm nightmare fechar <n|m|a|todos>")
			return
		}
		st := w.NightmareState()
		for _, kind := range kinds {
			d.clearNightmare(w, kind)
			c := &st.Cycles[kind]
			c.Available, c.Finished, c.Forced, c.Admissions = false, true, false, 0
		}
		w.SetNightmareState(st)
		d.log.Info("gm nightmare close", "account", s.AccountName, "kinds", kinds)
		d.sendNightmareStatus(w, s, kinds...)
	default:
		d.sendChatText(w, s, "uso: /gm nightmare <status|abrir|fechar> [n|m|a|todos]")
	}
}

func (d *Dispatcher) sendNightmareStatus(w *world.World, s *world.Session, kinds ...int) {
	st := w.NightmareState()
	now := d.gameNow()
	for _, kind := range kinds {
		d.sendChatText(w, s, nightmareStatusLine(now, kind, st.Cycles[kind]))
	}
}

// nightmareStatusLine descreve uma rodada, ex.:
// "pesadelo Normal: aberto, entrada ate 12:04:00, mobs 12:04:00, fim 12:19:00".
func nightmareStatusLine(now time.Time, kind int, c world.NightmareCycle) string {
	name := "pesadelo " + nightmareNames[kind] + ": "
	open, t := c.OpeningUnix, now.Unix()
	switch {
	case c.Available && !c.Started && !c.Finished && t >= open && t < open+nightmareEntryWindow:
		return name + fmt.Sprintf("aberto, entrada ate %s, mobs %s, fim %s",
			fmtClock(open+nightmareEntryWindow), fmtClock(open+nightmareEntryWindow), fmtClock(open+nightmareEndAfter))
	case c.Started && !c.Finished && t < open+nightmareEndAfter:
		return name + "em andamento, fim " + fmtClock(open+nightmareEndAfter)
	}
	next := nightmareOpening(now, kind).Add(20 * time.Minute)
	return name + "fechado, proxima abertura " + fmtClock(next.Unix())
}

// gmPista é "/gm pista":
//
//	/gm pista [status]   rodada, minuto, inscrição e grupos inscritos
//	/gm pista inscricao  leva o relógio ao minuto 16 da rodada (abre o Uxmal)
//	/gm pista abrir      leva o relógio ao início da próxima rodada (entrada nas salas)
//	/gm pista fechar     encerra agora a rodada com salas ocupadas (saída com prêmios)
//
// "inscricao" e "abrir" movem o relógio de jogo (desfaz com /gm hour reset).
func (d *Dispatcher) gmPista(w *world.World, s *world.Session, rest string) {
	d.tickRuneQuest(w)
	now := d.gameNow()
	period := runeQuestPeriod(now)
	switch strings.ToLower(firstToken(rest)) {
	case "", "status":
	case "inscricao", "registro":
		if now.Sub(period) < runeQuestOpenFrom*time.Minute {
			target := period.Add(runeQuestOpenFrom * time.Minute)
			if !d.applyClockOffset(w, s, d.clockOffset+target.Sub(now)) {
				return
			}
		}
	case "abrir", "open":
		target := period.Add(runeQuestRound)
		if !d.applyClockOffset(w, s, d.clockOffset+target.Sub(now)) {
			return
		}
	case "fechar", "close":
		st := w.RuneQuestState()
		if st.Initialized && st.Entered && !st.Exited {
			st.Exited = true
			d.runeQuestExit(w, &st)
			w.SetRuneQuestState(st)
		}
	default:
		d.sendChatText(w, s, "uso: /gm pista <status|inscricao|abrir|fechar>")
		return
	}
	d.tickRuneQuest(w) // aplica a entrada/saída que o novo horário já cruzou
	d.log.Info("gm pista", "account", s.AccountName, "args", rest, "offset", d.clockOffset)
	d.sendChatText(w, s, d.runeQuestStatus(w))
}

// runeQuestStatus descreve a Pista, ex.:
// "pista: rodada 12:00:00 min 17, inscricao aberta, 2 grupos inscritos".
func (d *Dispatcher) runeQuestStatus(w *world.World) string {
	now := d.gameNow()
	period := runeQuestPeriod(now)
	st := w.RuneQuestState()
	minute := int(now.Sub(period) / time.Minute)
	var phase string
	switch {
	case st.Entered && !st.Exited && st.PeriodUnix == period.Unix():
		phase = "salas em andamento ate " + fmtClock(period.Add(runeQuestExitAfter).Unix())
	case minute >= runeQuestOpenFrom:
		phase = "inscricao aberta, entrada " + fmtClock(period.Add(runeQuestRound).Unix())
	default:
		phase = "inscricao as " + fmtClock(period.Add(runeQuestOpenFrom*time.Minute).Unix())
	}
	groups := 0
	for _, room := range st.Rooms {
		for _, p := range room.Party {
			if p.LeaderID != 0 {
				groups++
			}
		}
	}
	return fmt.Sprintf("pista: rodada %s min %d, %s, %d grupos", fmtClock(period.Unix()), minute, phase, groups)
}

// gmTorre é "/gm torre" (ou "/gm tower"):
//
//	/gm torre [status]          fase, hora e agenda
//	/gm torre abrir             abre a guerra agora (limpa a área e cria a torre)
//	/gm torre fechar            encerra (premia a guilda dona, como às :30)
//	/gm torre hora <0..23|reset> muda a hora da guerra (gtorrehour do legado; reset = 20)
//
// Aberta fora da agenda, a guerra segue até "/gm torre fechar" ou o próximo
// :30 da hora da torre num dia útil.
func (d *Dispatcher) gmTorre(w *world.World, s *world.Session, rest string) {
	fields := strings.Fields(strings.ToLower(rest))
	action := "status"
	if len(fields) > 0 {
		action = fields[0]
	}
	t := &d.events.tower
	switch action {
	case "status":
	case "abrir", "open":
		if t.Phase() != worldevents.TowerOpen {
			d.startTowerWar(w)
			t.Force(worldevents.TowerOpen)
		}
	case "fechar", "close":
		if t.Phase() == worldevents.TowerOpen {
			d.endTowerWar(w)
		}
		t.Force(worldevents.TowerIdle)
	case "hora", "hour":
		h := towerDefaultHour
		if len(fields) < 2 {
			d.sendChatText(w, s, "uso: /gm torre hora <0..23|reset>")
			return
		}
		if fields[1] != "reset" {
			n, err := strconv.Atoi(fields[1])
			if err != nil || n < 0 || n > 23 {
				d.sendChatText(w, s, "uso: /gm torre hora <0..23|reset>")
				return
			}
			h = n
		}
		t.Hour = h
	default:
		d.sendChatText(w, s, "uso: /gm torre <status|abrir|fechar|hora>")
		return
	}
	d.log.Info("gm torre", "account", s.AccountName, "args", rest, "phase", t.Phase(), "hour", t.Hour)
	d.sendChatText(w, s, d.towerStatus())
}

// towerStatus descreve a Torre, ex.: "torre: aberta, hora 20h (seg-sex), agenda ativa".
func (d *Dispatcher) towerStatus() string {
	phase := [...]string{worldevents.TowerIdle: "fechada", worldevents.TowerAnnounced: "anunciada", worldevents.TowerOpen: "aberta"}[d.events.tower.Phase()]
	agenda := "ativa"
	if !d.expEvents.NewbieEvent {
		agenda = "inativa (evento de novatos desligado)"
	}
	return fmt.Sprintf("torre: %s, hora %dh (seg-sex), agenda %s", phase, d.events.tower.Hour, agenda)
}

// gmCastle é "/gm castle" (ou "/gm castelo"), sobre a quest Castelo/Zakum — o
// único sistema de castelo portado; o cerco das 21h ainda não existe no tmserver.
//
//	/gm castle [status]      nível em andamento e tempo restante
//	/gm castle abrir <nivel> abre a quest para o seu grupo (como a entrada do NPC)
//	/gm castle fechar        encerra e limpa a área (como o fim do tempo)
func (d *Dispatcher) gmCastle(w *world.World, s *world.Session, rest string) {
	fields := strings.Fields(strings.ToLower(rest))
	action := "status"
	if len(fields) > 0 {
		action = fields[0]
	}
	switch action {
	case "status":
	case "abrir", "open":
		if len(d.castleQuests) == 0 {
			d.sendChatText(w, s, "castelo: CastleQuest.txt nao carregado")
			return
		}
		lvl, err := -1, error(nil)
		if len(fields) > 1 {
			lvl, err = strconv.Atoi(fields[1])
		}
		if err != nil || lvl < 0 || lvl >= len(d.castleQuests) {
			d.sendChatText(w, s, fmt.Sprintf("uso: /gm castle abrir <0..%d>", len(d.castleQuests)-1))
			return
		}
		if active, _, _ := d.events.castle.State(); active < 0 {
			if e := w.Entity(s.Conn); e != nil {
				d.openCastleQuest(w, s, e, lvl)
			}
		}
	case "fechar", "close":
		if active, _, _ := d.events.castle.State(); active >= 0 {
			d.events.castle = worldevents.Castle{}
			d.cleanupCastle(w)
			d.persistCastle(w, -1, -1, false, "")
		}
	default:
		d.sendChatText(w, s, "uso: /gm castle <status|abrir|fechar>")
		return
	}
	d.log.Info("gm castle", "account", s.AccountName, "args", rest)
	d.sendChatText(w, s, d.castleStatus())
}

func (d *Dispatcher) castleStatus() string {
	lvl, left, _ := d.events.castle.State()
	if lvl < 0 {
		return fmt.Sprintf("castelo: livre (%d niveis carregados)", len(d.castleQuests))
	}
	return fmt.Sprintf("castelo: nivel %d em andamento, %ds restantes", lvl, left*2)
}

// gmNotPorted responde aos comandos do legado cujo sistema ainda não existe no
// tmserver (RvR, guerra de cidades/weekmode), para o GM não achar que valeu.
func (d *Dispatcher) gmNotPorted(w *world.World, s *world.Session, what string) {
	d.sendChatText(w, s, what+": sistema ainda nao portado no tmserver; use /gm hour e /gm day")
}

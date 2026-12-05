package handler

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/world"
)

// Relógio de jogo (issue #465). Todo agendador por horário — Pesadelos, Pista de
// Runas, Torre, Kefra, os dias de guilda e o "!!hhmmss" do /hora — lê
// d.gameNow(), nunca time.Now direto: a hora real (Config.Now) mais um ajuste
// que só um GM muda. É o equivalente moderno dos overrides do legado
// (guildday/guildhour/weekmode/gtorrehour, imple.cpp:800-840,1745-1765): em vez
// de um global por sistema, um único relógio deslocável e sempre reversível
// com "/gm hour reset".

// maxClockOffset limita o ajuste a um ano para cada lado: basta para alcançar
// qualquer dia/hora da semana e evita datas absurdas gravadas pelo Kefra.
const maxClockOffset = 366 * 24 * time.Hour

// gameNow é a hora que os agendadores enxergam: a hora real mais o ajuste do GM.
func (d *Dispatcher) gameNow() time.Time {
	return d.now().Add(d.clockOffset)
}

// setClockOffset troca o ajuste e ressincroniza os agendadores que guardam a
// rodada corrente, para que um salto (inclusive para trás) não deixe nenhum
// deles preso na rodada antiga.
func (d *Dispatcher) setClockOffset(w *world.World, off time.Duration) {
	if off == d.clockOffset {
		return
	}
	d.clockOffset = off
	d.resyncSchedules(w)
}

// resyncSchedules realinha os agendadores à nova hora de jogo:
//   - Pesadelos: as rodadas em memória são descartadas (o próximo tick limpa os
//     mapas e abre a rodada da nova hora, já disponível para entrada);
//   - Pista de Runas: uma rodada com salas ocupadas é encerrada (saída normal,
//     com prêmios) e a próxima segue a grade da nova hora; as inscrições do
//     intervalo :16–:19 são mantidas;
//   - Kefra: o próximo renascimento fica no máximo a uma semana da nova hora,
//     para que voltar à hora real não adie o boss.
//
// A Torre não guarda rodada: a fase segue no próximo Step ou com /gm torre.
func (d *Dispatcher) resyncSchedules(w *world.World) {
	now := d.gameNow()

	if st := w.NightmareState(); st.Initialized {
		st.Cycles = [len(st.Cycles)]world.NightmareCycle{}
		w.SetNightmareState(st)
		d.tickNightmare(w)
	}

	if rq := w.RuneQuestState(); rq.Initialized && runeQuestPeriod(now).Unix() != rq.PeriodUnix {
		if rq.Entered && !rq.Exited {
			d.runeQuestExit(w, &rq)
		}
		rq.PeriodUnix, rq.Entered, rq.Exited = 0, false, false
		w.SetRuneQuestState(rq)
		d.tickRuneQuest(w)
	}

	if ks, loaded := w.KefraState(); loaded {
		if next := nextKefraSpawn(now).Unix(); ks.NextSpawnUnix > next {
			ks.NextSpawnUnix = next
			ks.Revision++
			w.SetKefraState(ks)
			d.saveKefra(w, now)
		}
	}
}

// gmHour é "/gm hour" (ou "/gm hora"):
//
//	/gm hour [status]       mostra a hora de jogo e o ajuste
//	/gm hour <h[:mm[:ss]]>  põe a hora de jogo nesse horário do dia de jogo atual
//	/gm hour <+dur|-dur>    soma/subtrai do ajuste (Go duration: +30m, -2h, +1h15m)
//	/gm hour reset          volta para a hora real
//
// Toda resposta termina com o estado atual do relógio.
func (d *Dispatcher) gmHour(w *world.World, s *world.Session, rest string) {
	arg := strings.ToLower(firstToken(rest))
	switch arg {
	case "", "status":
		d.sendChatText(w, s, d.clockStatus())
		return
	case "reset", "real":
		d.setClockOffset(w, 0)
		d.log.Info("gm hour reset", "account", s.AccountName)
		d.sendChatText(w, s, d.clockStatus())
		return
	}
	var off time.Duration
	if arg[0] == '+' || arg[0] == '-' {
		delta, err := time.ParseDuration(arg[1:])
		if err != nil {
			d.sendChatText(w, s, gmHourUsage)
			return
		}
		if arg[0] == '-' {
			delta = -delta
		}
		off = d.clockOffset + delta
	} else {
		h, m, sec, ok := parseClock(arg)
		if !ok {
			d.sendChatText(w, s, gmHourUsage)
			return
		}
		g := d.gameNow().In(time.Local)
		target := time.Date(g.Year(), g.Month(), g.Day(), h, m, sec, 0, time.Local)
		off = target.Sub(d.now())
	}
	if !d.applyClockOffset(w, s, off) {
		return
	}
	d.log.Info("gm hour", "account", s.AccountName, "arg", arg, "offset", d.clockOffset)
	d.sendChatText(w, s, d.clockStatus())
}

const gmHourUsage = "uso: /gm hour <h[:mm[:ss]]|+30m|-2h|reset|status>"

// applyClockOffset aplica um ajuste dentro do limite, avisando o GM se não.
func (d *Dispatcher) applyClockOffset(w *world.World, s *world.Session, off time.Duration) bool {
	if off > maxClockOffset || off < -maxClockOffset {
		d.sendChatText(w, s, "relogio: ajuste maximo de 366 dias")
		return false
	}
	d.setClockOffset(w, off)
	return true
}

// gmDay é "/gm day <dom|seg|ter|qua|qui|sex|sab|0..6>" (ou "/gm dia"): leva a
// hora de jogo para esse dia da semana corrente (domingo a sábado), mantendo a
// hora do dia. Substitui o "guildday" do legado para os sistemas que olham o
// dia da semana (Kefra às terças, Torre só em dias úteis, guildas no domingo).
func (d *Dispatcher) gmDay(w *world.World, s *world.Session, rest string) {
	arg := strings.ToLower(firstToken(rest))
	if arg == "" || arg == "status" {
		d.sendChatText(w, s, d.clockStatus())
		return
	}
	wd, ok := parseWeekday(arg)
	if !ok {
		d.sendChatText(w, s, "uso: /gm day <dom|seg|ter|qua|qui|sex|sab|0..6>")
		return
	}
	g := d.gameNow().In(time.Local)
	target := g.AddDate(0, 0, int(wd)-int(g.Weekday()))
	if !d.applyClockOffset(w, s, d.clockOffset+target.Sub(g)) {
		return
	}
	d.log.Info("gm day", "account", s.AccountName, "weekday", wd, "offset", d.clockOffset)
	d.sendChatText(w, s, d.clockStatus())
}

var weekdayNames = [7]string{"dom", "seg", "ter", "qua", "qui", "sex", "sab"}

func parseWeekday(arg string) (time.Weekday, bool) {
	if n, err := strconv.Atoi(arg); err == nil {
		if n < 0 || n > 6 {
			return 0, false
		}
		return time.Weekday(n), true
	}
	if len(arg) >= 3 {
		for i, name := range weekdayNames {
			if arg[:3] == name {
				return time.Weekday(i), true
			}
		}
	}
	return 0, false
}

// parseClock lê "h", "h:mm" ou "h:mm:ss" (24h).
func parseClock(arg string) (h, m, s int, ok bool) {
	parts := strings.Split(arg, ":")
	if len(parts) > 3 {
		return 0, 0, 0, false
	}
	var v [3]int
	limits := [3]int{23, 59, 59}
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 || n > limits[i] || (i > 0 && len(p) != 2) {
			return 0, 0, 0, false
		}
		v[i] = n
	}
	return v[0], v[1], v[2], true
}

// clockStatus descreve a hora de jogo, ex.: "relogio: ter 22/09/2026 12:00:05 (ajuste +1h30m0s)".
func (d *Dispatcher) clockStatus() string {
	g := d.gameNow().In(time.Local)
	adj := "hora real"
	if d.clockOffset != 0 {
		sign := "+"
		if d.clockOffset < 0 {
			sign = ""
		}
		adj = "ajuste " + sign + d.clockOffset.Round(time.Second).String()
	}
	return fmt.Sprintf("relogio: %s %s (%s)", weekdayNames[g.Weekday()], g.Format("02/01/2006 15:04:05"), adj)
}

// fmtClock formata um instante Unix na hora local, para as respostas dos eventos.
func fmtClock(unix int64) string {
	return time.Unix(unix, 0).In(time.Local).Format("15:04:05")
}

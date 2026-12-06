package handler

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/world"
)

// O passo horário do RegenMob (Server.cpp:4870-4922): o contador por usuário
// Unk_2736 sobe a cada chamada (~8 s) e, a cada 450 chamadas (~1 h), o servidor
// devolve 1 ponto de PK, reduz o tempo de incubação do ovo equipado e cobra a
// ração da montaria equipada. Aqui o portão é global (pkPointRecoverPeriod) e o
// corpo é regenMobHourly, que o "/gm tick regen" (issue #466) também chama.

// Faixas do Equip[14] que o passo horário olha (Server.cpp:4884 e :4896): ovo
// 2300-2329 (eggLo/eggHi, refine.go) e montaria viva 2330-2389 (filhote
// 2330-2359, adulta 2360-2389).
const (
	mountFeedLo = babyMountLo // 2330
	mountFeedHi = 2390
	// adultMountLo (2360) vem de mount_items.go.
)

// mountFeedPerHour é a ração que a montaria perde por hora. O legado tenta
// cobrar 2 das crias pequenas e 4 das maiores com
//
//	int MountDiv = Mount->sIndex - 2330 % 30;   // Server.cpp:4899
//	if (MountDiv > 15) Feed -= 4; else Feed -= 2;
//
// mas, pela precedência do C, isso é sIndex - (2330 % 30) = sIndex - 20, que é
// sempre > 15 nessa faixa: o servidor original cobra 4 de TODA montaria. Fica o
// comportamento real (paridade), não a intenção.
const mountFeedPerHour = 4

// mountStarveFeed: a montaria morre quando a ração, já descontada, não passa
// de 1 (Server.cpp:4906, `if (Feed > 1) ... else`).
const mountStarveFeed = 1

// Textos do legado (Release/TMsrv/run/Language.txt), em Windows-1252, enviados
// por SendClientMessage (sendClientMessage).
const (
	incuProceed = "Per\xedodo de incuba\xe7\xe3o foi reduzido." // _NN_Incu_Proceed (262)
	mountDied   = "Sua montaria morreu de fome."                // _NN_Mount_died (264)
)

// regenMobHourly é o corpo do `if (!(Unk_2736 % 450))` do RegenMob, na ordem do
// legado: PK, incubação, fome da montaria.
func (d *Dispatcher) regenMobHourly(w *world.World, s *world.Session, e *world.Entity) {
	d.recoverPKPoint(w, s, e)
	d.tickIncubation(w, s, e)
	d.tickMountHunger(w, s, e)
}

// tickIncubation conta para baixo o tempo de incubação (EF_INCUDELAY) do ovo
// EQUIPADO (Server.cpp:4883-4894). É a mecânica: um refino falho grava o tempo
// e o jogador precisa usar o ovo e esperar antes de tentar de novo; sem isso o
// portão _NN_Incu_Wait_More do refino travaria o ovo para sempre. Roda no passo
// horário, como no legado (antes rodava a cada segundo em regenPlayers).
func (d *Dispatcher) tickIncubation(w *world.World, s *world.Session, e *world.Entity) {
	egg := &e.Equip[mountEquipSlot]
	if !isEgg(*egg) {
		return
	}
	delay := itemInstanceAbility(*egg, efIncuDelay)
	if delay <= 0 {
		return
	}
	// Mount->stEffect[2].cValue = Incubacao: o refino sempre grava o
	// EF_INCUDELAY no terceiro efeito (refine.go).
	egg.Effects[2].Value = uint8(delay - 1)
	d.sendSlot(w, s, world.ItemPlaceEquip, mountEquipSlot, *egg)
	d.sendClientMessage(w, s, incuProceed)
}

// tickMountHunger cobra a ração (stEffect[2].cEffect) da montaria viva equipada
// (Server.cpp:4896-4922). Com a ração acima de 1 ela só diminui; senão a
// montaria morre de fome: HP (stEffect[0].sValue) e ração vão a 0, sai o
// _NN_Mount_died e o legado recalcula o score (adulta, GetCurrentScore) ou
// refaz o filhote invocado (MountProcess, que com HP 0 só o remove).
//
// No legado o `stEffect[2].cEffect = 4` da morte é apagado logo depois: Mount
// aponta para o próprio Equip[14], o memcpy é dele para ele mesmo e a linha
// seguinte zera a ração. O ProcessAdultMount(conn, 0) também não muda nada com
// o HP já em 0. Por isso só HP = 0 e ração = 0.
func (d *Dispatcher) tickMountHunger(w *world.World, s *world.Session, e *world.Entity) {
	m := &e.Equip[mountEquipSlot]
	if m.Index < mountFeedLo || m.Index >= mountFeedHi || mountHP(*m) <= 0 {
		return
	}
	if feed := int(m.Effects[2].Effect) - mountFeedPerHour; feed > mountStarveFeed {
		m.Effects[2].Effect = uint8(feed)
		d.sendSlot(w, s, world.ItemPlaceEquip, mountEquipSlot, *m)
		return
	}
	putShort(&m.Effects[0], 0)
	m.Effects[2].Effect = 0
	d.sendClientMessage(w, s, mountDied)
	if m.Index >= adultMountLo {
		// O bônus da adulta exige HP > 0 (mountBonusFor).
		d.refreshScore(e)
		d.sendScore(w, s, e)
	} else {
		d.refreshBabyMountSummon(w, s, e)
	}
	d.sendSlot(w, s, world.ItemPlaceEquip, mountEquipSlot, *m)
}

// gmTickRegenMax limita o n do "/gm tick regen": 200 h cobrem o PK inteiro
// (0 → 75), qualquer ração (255 / 4) e qualquer incubação (uint8) com folga.
const gmTickRegenMax = 200

const gmTickRegenUsage = "uso: /gm tick regen <1-200>"

// parseTickRegenArgs lê o resto de "/gm tick ..." (sem o "tick"). Só existe o
// alvo "regen"; o n é opcional (padrão 1) e precisa ficar em 1..gmTickRegenMax.
func parseTickRegenArgs(rest string) (int, bool) {
	f := strings.Fields(rest)
	if len(f) == 0 || len(f) > 2 || strings.ToLower(f[0]) != "regen" {
		return 0, false
	}
	if len(f) == 1 {
		return 1, true
	}
	n, err := strconv.Atoi(f[1])
	if err != nil || n < 1 || n > gmTickRegenMax {
		return 0, false
	}
	return n, true
}

// regenSnapshot é o que o passo horário altera, para a resposta ao GM.
type regenSnapshot struct {
	pkPoint uint8
	item    int16 // Equip[14].Index
	feed    int   // -1 sem montaria viva
	mountHP int   // -1 sem montaria viva
	incu    int   // -1 sem ovo equipado
}

func takeRegenSnapshot(e *world.Entity) regenSnapshot {
	m := e.Equip[mountEquipSlot]
	snap := regenSnapshot{pkPoint: e.PKPoint, item: m.Index, feed: -1, mountHP: -1, incu: -1}
	switch {
	case isEgg(m):
		snap.incu = itemInstanceAbility(m, efIncuDelay)
	case m.Index >= mountFeedLo && m.Index < mountFeedHi:
		snap.feed = int(m.Effects[2].Effect)
		snap.mountHP = int(mountHP(m))
	}
	return snap
}

// formatTickRegenReply é a linha devolvida ao GM, feita para os testes lerem:
//
//	tick regen 3: pk 70->73 racao 40->28 hpmontaria 20000->20000 incubacao -
//
// pk é o PKPoint cru (75 = neutro, o /cp mostra PKPoint-75); "-" marca um campo
// sem item (sem montaria viva ou sem ovo no Equip[14]).
func formatTickRegenReply(n int, before, after regenSnapshot) string {
	pair := func(a, b int) string {
		if a < 0 && b < 0 {
			return "-"
		}
		return strconv.Itoa(a) + "->" + strconv.Itoa(b)
	}
	return fmt.Sprintf("tick regen %d: pk %d->%d racao %s hpmontaria %s incubacao %s",
		n, before.pkPoint, after.pkPoint,
		pair(before.feed, after.feed), pair(before.mountHP, after.mountHP), pair(before.incu, after.incu))
}

// gmTickRegen é "/gm tick regen [n]" (issue #466): roda n vezes o passo horário
// do RegenMob (regenMobPlayer com hourly) no próprio personagem do GM, para
// testar a fome e a incubação da montaria e a volta do PK sem esperar n horas
// online. O decaimento do Guilty (~8 s) não entra: ele não é o passo horário.
// O legado não tem nada parecido.
func (d *Dispatcher) gmTickRegen(w *world.World, s *world.Session, rest string) {
	n, ok := parseTickRegenArgs(rest)
	if !ok {
		d.sendChatText(w, s, gmTickRegenUsage)
		return
	}
	e := w.Entity(s.Conn)
	if e == nil {
		return
	}
	if e.HP <= 0 {
		// RegenMob não roda para personagem morto (ProcessSecMinTimer.cpp).
		d.sendChatText(w, s, "tick regen: personagem morto, nada avancou")
		return
	}
	before := takeRegenSnapshot(e)
	for range n {
		d.regenMobPlayer(w, s, e, false, true)
	}
	after := takeRegenSnapshot(e)
	d.log.Info("gm tick regen", "account", s.AccountName, "n", n,
		"pk", e.PKPoint, "item", after.item, "feed", after.feed, "incu", after.incu)
	d.sendChatText(w, s, formatTickRegenReply(n, before, after))
}

package handler

import (
	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/combat"
	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/protocol"
	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/refine"
	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/world"
)

// Consumíveis de montaria do _MSG_UseItem: ração (Vol 15, issue #453), Âmago
// (Vol 16, issue #454), Restaurador (Vol 93) e Catalisador (Vol 94). Todos só
// valem com alvo Equip[14] (DestType 0, DestPos 14); toda recusa devolve o item
// ao slot de origem (SendItem do SourPos), já que o cliente o tira da bolsa ao
// arrastar.
const (
	volMountFeed     = 15 // Ração (_MSG_UseItem.cpp:1477-1561)
	volMountCore     = 16 // Âmago (_MSG_UseItem.cpp:1563-1685)
	volMountRestorer = 93 // Restaurador de montaria (_MSG_UseItem.cpp:5101-5180)
	volMountCatalyst = 94 // Catalisador de montaria (_MSG_UseItem.cpp:5014-5098)
)

// Faixas de sIndex das montarias com estado (STRUCT_ITEM: stEffect[0].sValue =
// HP, stEffect[1].cEffect = nível, stEffect[1].cValue = vitalidade,
// stEffect[2].cEffect = ração, stEffect[2].cValue = crescimento).
const (
	mountItemLo  = 2330 // primeira cria
	adultMountLo = 2360 // primeira adulta (cria + 30)
	mountItemHi  = 2390 // fim (exclusivo) das adultas
	mountGrowAdd = 30   // cria → adulta (sIndex += 30)

	mountRationIndexLo = 2420 // ração (racid = sIndex-2420)
	mountRationIndexHi = 3367 // a partir daqui, racid = sIndex-3367
	mountCoreIndexLo   = 2390 // Âmago (amgIndex = sIndex-2390)
	mountCatalystLo    = 3344 // Catalisador (cat = sIndex-3344)
	mountRestorerLo    = 3351 // Restaurador (cat = sIndex-3351)

	mountRationHP     = 5000  // +HP por ração
	mountRationHPCap  = 30000 // teto absoluto antes do ProcessAdultMount
	mountRationFeed   = 2     // +ração
	mountFeedMax      = 100   // teto da ração (EF_MOUNTFEED)
	mountCoreHP       = 20000 // o Âmago cura sempre para 20000
	mountLevelMax     = 120   // teto de nível da adulta
	mountSoundRation  = 270   // _MSG_SoundEffect da ração
	mountCoreFailRoll = 5     // nas falhas, rand()%5 == 0 perde 1 nível
)

// Textos do Language.txt (Windows-1252), enviados por SendClientMessage.
const (
	mountNotMatch       = "N\xe3o corresponde \xe0 montaria."       // _NN_Mount_Not_Match (256)
	mountCantUpgradeMax = "N\xe3o \xe9 mais poss\xedvel aprimorar." // _NN_Cant_Upgrade_More (254)
	mountGrowthDone     = "Crescimento da montaria foi finalizado." // _NN_Mount_Growth (255)
)

func isMountItem(it world.Item) bool { return it.Index >= mountItemLo && it.Index < mountItemHi }

func isAdultMount(it world.Item) bool { return it.Index >= adultMountLo && it.Index < mountItemHi }

// mountSpecies é a espécie da montaria, (sIndex-2330)%30: cria e adulta da mesma
// espécie dão o mesmo valor. ok é falso fora de 2330..2389.
func mountSpecies(it world.Item) (int, bool) {
	if !isMountItem(it) {
		return 0, false
	}
	return int(it.Index-mountItemLo) % 30, true
}

// rationSpeciesKey remapeia a espécie para a linha de ração que ela aceita
// (_MSG_UseItem.cpp:1494-1516). Quirk herdado: Svadilfari (27) cai em 6 e
// Sleipnir (28) em 9, então só a ração de Andaluz/Unicórnio as alimenta e a
// ração da própria espécie é recusada.
func rationSpeciesKey(species int) int {
	switch {
	case species >= 6 && species <= 15, species == 27:
		return 6
	case species == 19:
		return 7
	case species == 20:
		return 8
	case species >= 21 && species <= 23, species == 28:
		return 9
	case species >= 24 && species <= 26:
		return 10
	case species == 29:
		return 19
	}
	return species
}

// rationItemKey é o racid%30 da ração (_MSG_UseItem.cpp:1518-1520).
func rationItemKey(index int16) int {
	racid := int(index) - mountRationIndexLo
	if index >= mountRationIndexHi {
		racid = int(index) - mountRationIndexHi
	}
	return racid % 30
}

// coreSpeciesKey é o remapeamento do Âmago (_MSG_UseItem.cpp:1582-1586):
// Sleipnir (28) usa o Âmago de Unicórnio (21) e Svadilfari (27) o de Andaluz N
// (10); o Âmago da própria espécie é recusado.
func coreSpeciesKey(species int) int {
	switch species {
	case 28:
		return 21
	case 27:
		return 10
	}
	return species
}

// mountGroupKey é o agrupamento de Catalisador/Restaurador (_MSG_UseItem.cpp:
// 5033-5052 e 5120-5139): n é sIndex-2333 (cria) ou sIndex-2363 (adulta), e o
// item vale para o grupo sIndex-3344 / sIndex-3351.
func mountGroupKey(n int) int {
	switch {
	case n >= 0 && n <= 2:
		return 0
	case n >= 3 && n <= 6, n >= 8 && n <= 11:
		return 1
	case n == 7, n == 12, n == 24:
		return 2
	case n >= 13 && n <= 15:
		return 3
	case n >= 18 && n <= 20, n == 25:
		return 4
	case n >= 21 && n <= 23:
		return 5
	case n >= 16 && n <= 17:
		return 6
	}
	return n
}

func setMountHP(it *world.Item, hp int) { putShort(&it.Effects[0], uint16(int16(hp))) }

// mountUseOutcome é o resultado de um consumível de montaria.
type mountUseOutcome int

const (
	mountUseRefused  mountUseOutcome = iota // devolvido sem mensagem
	mountUseNotMatch                        // _NN_Mount_Not_Match, devolvido
	mountUseCapped                          // Âmago no nível 120: curou, mas devolvido
	mountUseFailed                          // Âmago: falha da taxa, consumido
	mountUseApplied                         // efeito aplicado, consumido
	mountUseGrown                           // a cria virou adulta, consumido
)

// applyMountRation é o corpo do Vol 15 sobre Equip[14]: espécie errada recusa
// com mensagem, HP 0 recusa calado; senão +5000 HP (teto 30000; o teto do MaxHp
// da adulta vem depois, no processAdultMount) e +2 de ração (teto 100).
func applyMountRation(m *world.Item, ration int16) mountUseOutcome {
	species, ok := mountSpecies(*m)
	if !ok {
		return mountUseRefused
	}
	if rationSpeciesKey(species) != rationItemKey(ration) {
		return mountUseNotMatch
	}
	hp := int(mountHP(*m))
	if hp <= 0 {
		return mountUseRefused
	}
	hp += mountRationHP
	if hp > mountRationHPCap {
		hp = mountRationHPCap
	}
	setMountHP(m, hp)
	feed := int(m.Effects[2].Effect) + mountRationFeed
	if feed > mountFeedMax {
		feed = mountFeedMax
	}
	m.Effects[2].Effect = uint8(feed)
	return mountUseApplied
}

// applyMountCore é o corpo do Vol 16 sobre Equip[14] (_MSG_UseItem.cpp:1573-1677).
// A cura (HP 20000, ração 100) acontece antes do teto do nível 120, então o
// Âmago devolvido nesse caso ainda cura (exploit herdado). A adulta rola
// rand()%101 contra a linha Âmago da SancRate (nível/10); na falha, rand()%5 == 0
// tira 1 nível. A cria que chega a 25 (Porco), 50 (Javali) ou 100 (demais)
// vira adulta.
func applyMountCore(m *world.Item, core int16, rates refine.RateTable, r combat.Rand) mountUseOutcome {
	species, ok := mountSpecies(*m)
	if !ok || mountHP(*m) <= 0 {
		return mountUseRefused
	}
	if coreSpeciesKey(species) != int(core-mountCoreIndexLo)%30 {
		return mountUseNotMatch
	}
	setMountHP(m, mountCoreHP)
	m.Effects[2].Effect = mountFeedMax
	level := int(m.Effects[1].Effect)
	adult := isAdultMount(*m)
	if adult && level >= mountLevelMax {
		return mountUseCapped
	}
	if adult {
		rate := 0
		if rates != nil {
			rate = rates.Rate(refine.Amago, level/10) // BASE_GetGrowthRate
		}
		if r.Intn(101) > rate {
			if r.Intn(mountCoreFailRoll) == 0 && m.Effects[1].Effect > 0 {
				m.Effects[1].Effect--
			}
			return mountUseFailed
		}
	}
	level++
	m.Effects[1].Effect = uint8(level)
	m.Effects[2].Value = 1
	if !adult && level >= babyMountEvolveLevel(m.Index) {
		growMount(m, r)
		return mountUseGrown
	}
	return mountUseApplied
}

// babyMountEvolveLevel é o nível em que a cria vira adulta pelo Âmago
// (_MSG_UseItem.cpp:1652-1654).
func babyMountEvolveLevel(index int16) int {
	switch index {
	case 2330:
		return 25
	case 2331:
		return 50
	}
	return 100
}

// growMount transforma a cria na adulta (sIndex+30): vitalidade rand()%20 + o
// nível atingido, nível e crescimento zerados (_MSG_UseItem.cpp:1656-1660 e
// :5067-5071).
func growMount(m *world.Item, r combat.Rand) {
	m.Index += mountGrowAdd
	m.Effects[1].Value = uint8(r.Intn(20) + int(m.Effects[1].Effect))
	m.Effects[1].Effect = 0
	m.Effects[2].Value = 0
}

// applyMountCatalyst é o Vol 94: a cria do grupo certo vira adulta na hora.
func applyMountCatalyst(m *world.Item, catalyst int16, r combat.Rand) mountUseOutcome {
	if mountGroupKey(int(m.Index)-2333) != int(catalyst-mountCatalystLo) {
		return mountUseNotMatch
	}
	growMount(m, r)
	return mountUseGrown
}

// applyMountRestorer é o Vol 93: +1..2 de vitalidade na adulta do grupo certo,
// só com vitalidade entre 6 e 49 e HP > 0.
func applyMountRestorer(m *world.Item, restorer int16, r combat.Rand) mountUseOutcome {
	if mountGroupKey(int(m.Index)-2363) != int(restorer-mountRestorerLo) {
		return mountUseNotMatch
	}
	if vit := m.Effects[1].Value; vit >= 50 || vit <= 5 || mountHP(*m) <= 0 {
		return mountUseRefused
	}
	m.Effects[1].Value += uint8(r.Intn(2) + 1)
	return mountUseApplied
}

// mountTargetOK confere o alvo Equip[14] exigido por todos os consumíveis de
// montaria (m->DestType || m->DestPos != 14).
func mountTargetOK(body protocol.MsgUseItemBody) bool {
	return int(body.DestType) == world.ItemPlaceEquip && int(body.DestPos) == mountEquipSlot
}

// refuseMountItem devolve o consumível ao slot de origem, com a mensagem de
// espécie errada quando for o caso.
func (d *Dispatcher) refuseMountItem(w *world.World, s *world.Session, e *world.Entity, src int, notMatch bool) {
	if notMatch {
		d.sendClientMessage(w, s, mountNotMatch)
	}
	d.sendSlot(w, s, world.ItemPlaceCarry, src, e.Carry[src])
}

// useMountRation é o Vol 15 (issue #453).
func (d *Dispatcher) useMountRation(w *world.World, s *world.Session, e *world.Entity, body protocol.MsgUseItemBody, src int) {
	if !mountTargetOK(body) {
		d.refuseMountItem(w, s, e, src, false)
		return
	}
	m := &e.Equip[mountEquipSlot]
	switch applyMountRation(m, e.Carry[src].Index) {
	case mountUseNotMatch:
		d.refuseMountItem(w, s, e, src, true)
		return
	case mountUseRefused:
		d.refuseMountItem(w, s, e, src, false)
		return
	}
	// Na cria, MountProcess(conn, 0) é no-op (Mount NULL); na adulta o
	// ProcessAdultMount aplica o teto do MaxHp do molde da espécie.
	d.processAdultMount(w, s, e, 0)
	consumeOneItem(&e.Carry[src])
	w.SendTo(s, protocol.Header{Type: protocol.MsgSoundEffect, ID: protocol.IDScene}, protocol.EncodeStandardParm(mountSoundRation))
	d.sendSlot(w, s, world.ItemPlaceEquip, mountEquipSlot, *m)
}

// useMountCore é o Vol 16 (issue #454).
func (d *Dispatcher) useMountCore(w *world.World, s *world.Session, e *world.Entity, body protocol.MsgUseItemBody, src int) {
	if !mountTargetOK(body) {
		d.refuseMountItem(w, s, e, src, false)
		return
	}
	m := &e.Equip[mountEquipSlot]
	before := *m
	outcome := applyMountCore(m, e.Carry[src].Index, d.sancRate, w.Rand())
	switch outcome {
	case mountUseNotMatch:
		d.refuseMountItem(w, s, e, src, true)
		return
	case mountUseRefused:
		d.refuseMountItem(w, s, e, src, false)
		return
	case mountUseCapped:
		// O Âmago volta para a bolsa, mas a cura já foi aplicada.
		d.sendClientMessage(w, s, mountCantUpgradeMax)
		d.refuseMountItem(w, s, e, src, false)
		d.processAdultMount(w, s, e, 0)
		d.sendSlot(w, s, world.ItemPlaceEquip, mountEquipSlot, *m)
		return
	case mountUseFailed:
		d.sendRefineFailureMotion(w, s, e)
		d.sendClientMessage(w, s, refineMessageFailure) // _NN_Fail_To_Refine
		consumeOneItem(&e.Carry[src])
		d.processAdultMount(w, s, e, 0)
		d.sendSlot(w, s, world.ItemPlaceEquip, mountEquipSlot, *m)
		d.refreshMountScore(w, s, e, before)
		return
	case mountUseGrown:
		d.sendClientMessage(w, s, mountGrowthDone)
		d.mountGrown(w, s, e)
	}
	d.sendRefineMotion(w, s, e.ID, refineMotionSuccess, refineMotionSuccessParm)
	d.processAdultMount(w, s, e, 0)
	d.sendSlot(w, s, world.ItemPlaceEquip, mountEquipSlot, *m)
	consumeOneItem(&e.Carry[src])
	d.refreshMountScore(w, s, e, before)
}

// useMountCatalyst é o Vol 94: alvo fora do Equip[14] ou grupo errado
// respondem _NN_Mount_Not_Match e devolvem o item (_MSG_UseItem.cpp:5024-5065).
func (d *Dispatcher) useMountCatalyst(w *world.World, s *world.Session, e *world.Entity, body protocol.MsgUseItemBody, src int) {
	if !mountTargetOK(body) {
		d.refuseMountItem(w, s, e, src, true)
		return
	}
	m := &e.Equip[mountEquipSlot]
	if applyMountCatalyst(m, e.Carry[src].Index, w.Rand()) != mountUseGrown {
		d.refuseMountItem(w, s, e, src, true)
		return
	}
	d.sendClientMessage(w, s, mountGrowthDone)
	d.mountGrown(w, s, e)
	// O legado toca a emoção de falha aqui também (:5076-5081).
	d.sendRefineFailureMotion(w, s, e)
	d.sendSlot(w, s, world.ItemPlaceEquip, mountEquipSlot, *m)
	consumeOneItem(&e.Carry[src])
}

// useMountRestorer é o Vol 93 (_MSG_UseItem.cpp:5101-5180).
func (d *Dispatcher) useMountRestorer(w *world.World, s *world.Session, e *world.Entity, body protocol.MsgUseItemBody, src int) {
	if !mountTargetOK(body) {
		d.refuseMountItem(w, s, e, src, true)
		return
	}
	m := &e.Equip[mountEquipSlot]
	switch applyMountRestorer(m, e.Carry[src].Index, w.Rand()) {
	case mountUseNotMatch:
		d.refuseMountItem(w, s, e, src, true)
		return
	case mountUseRefused:
		d.refuseMountItem(w, s, e, src, false)
		return
	}
	d.sendRefineFailureMotion(w, s, e)
	d.sendSlot(w, s, world.ItemPlaceEquip, mountEquipSlot, *m)
	consumeOneItem(&e.Carry[src])
}

// mountGrown trata a cria que virou adulta: o pet da cria some (o legado chama
// MountProcess(conn, 0), que é no-op e deixava o pet órfão) e o personagem passa
// a montar a adulta, então visual e score são refeitos.
func (d *Dispatcher) mountGrown(w *world.World, s *world.Session, e *world.Entity) {
	d.refreshBabyMountSummon(w, s, e)
	d.refreshEquip(w, s, e)
}

// refreshMountScore republica o score quando o nível da adulta mudou, porque o
// bônus de dano/magia da montaria escala com ele (mountBonusFor).
func (d *Dispatcher) refreshMountScore(w *world.World, s *world.Session, e *world.Entity, before world.Item) {
	m := e.Equip[mountEquipSlot]
	if !isAdultMount(m) || before.Index != m.Index || before.Effects[1].Effect == m.Effects[1].Effect {
		return
	}
	d.refreshScore(e)
	d.sendScore(w, s, e)
}

// adultMountMaxHP é o MaxHp do molde de invocação da espécie
// (mSummon.Mob[sIndex-2360+10].CurrentScore.MaxHp, Server.cpp:4724). Zero quando
// o molde não está carregado: aí não há teto além do da ração.
func (d *Dispatcher) adultMountMaxHP(m world.Item) int {
	id := int(m.Index) - adultMountLo + 10
	if id < 0 || id >= len(d.summonMobs) || len(d.summonMobs[id]) == 0 {
		return 0
	}
	return int(protocol.ParseMobBasics(d.summonMobs[id]).MaxHp)
}

// adultMountTakeHP é o núcleo do ProcessAdultMount (Server.cpp:4718-4750): sem
// ração a montaria viva morre; depois perde hpLost (com teto no maxHP, quando
// conhecido) e, se zerou, a ração vai a 0. Devolve o HP antes e depois. O
// legado deixa sValue negativo; aqui o HP para em 0, o que não muda nenhuma
// checagem (todas usam <= 0) e evita estouro do int16.
func adultMountTakeHP(m *world.Item, hpLost, maxHP int) (before, after int) {
	hp := int(mountHP(*m))
	if m.Effects[2].Effect == 0 && hp > 0 {
		hp = 0
		setMountHP(m, 0)
	}
	after = hp - hpLost
	if maxHP > 0 && after >= maxHP {
		after = maxHP
	}
	if after < 0 {
		after = 0
	}
	setMountHP(m, after)
	if after <= 0 {
		m.Effects[2].Effect = 0
	}
	return hp, after
}

// processAdultMount porta o ProcessAdultMount: aplica adultMountTakeHP na adulta
// do Equip[14]; ao cruzar o zero (morreu ou reviveu) o bônus e a velocidade da
// montaria mudam, então visual e score são refeitos (SendEquip); se o HP mudou,
// o slot vai ao dono. s pode ser nil (alvo sem sessão).
func (d *Dispatcher) processAdultMount(w *world.World, s *world.Session, e *world.Entity, hpLost int) {
	m := &e.Equip[mountEquipSlot]
	if !isAdultMount(*m) {
		return
	}
	before, after := adultMountTakeHP(m, hpLost, d.adultMountMaxHP(*m))
	if s == nil {
		return
	}
	if (before <= 0) != (after <= 0) {
		d.refreshEquip(w, s, e)
	}
	if before != after {
		d.sendSlot(w, s, world.ItemPlaceEquip, mountEquipSlot, *m)
	}
}

// mountAbsorbDamage é a absorção da montaria adulta viva (_MSG_Attack.cpp:
// 1522-1533, Server.cpp MobAttack e ProcessSecMinTimer.cpp): o jogador alvo
// recebe dmg*3/4 (mínimo 1) e o resto (dmg - dmg*3/4) é devolvido para o
// chamador debitar da montaria. Montaria com HP 0, cria ou alvo que não é
// jogador não absorvem nada.
func mountAbsorbDamage(target *world.Entity, dmg int) (taken, absorbed int) {
	if dmg <= 0 || target == nil || !world.IsPlayer(target.ID) {
		return dmg, 0
	}
	m := target.Equip[mountEquipSlot]
	if !isAdultMount(m) || mountHP(m) <= 0 {
		return dmg, 0
	}
	taken = dmg * 3 / 4
	absorbed = dmg - taken
	if taken <= 0 {
		taken = 1
	}
	return taken, absorbed
}

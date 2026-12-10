package handler

import (
	"context"
	"fmt"
	"time"

	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/protocol"
	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/world"
)

// mountExpiryDays is the lifetime granted to a Perzen reward mount ("X(30dias)",
// BASE_SetItemDate(30)).
const mountExpiryDays = 30

// applyBonus handles _MSG_ApplyBonus (0x0277): spend a free point
// (protocol-spec.md §3.5, _MSG_ApplyBonus.cpp). BonusType routes: 0 = attribute
// point (Str/Int/Dex/Con), 1 = mastery point (Special tree), 2 = learn a skill
// from a class master.
func (d *Dispatcher) applyBonus(w *world.World, s *world.Session, _ protocol.Header, payload []byte) {
	e := w.Entity(s.Conn)
	if e == nil || e.HP <= 0 || s.Mode != world.UserPlay {
		return
	}
	var body protocol.MsgApplyBonusBody
	if err := body.Decode(payload); err != nil {
		return
	}
	switch body.BonusType {
	case protocol.BonusScore:
		d.applyScoreBonus(w, s, e, int(body.Detail))
	case protocol.BonusSpecial:
		d.applySpecialBonus(w, s, e, int(body.Detail))
	case protocol.BonusSkill:
		d.learnSkill(w, s, e, int(body.Detail), int(body.TargetID))
	}
}

// applyScoreBonus is ApplyBonus BonusType==0 (_MSG_ApplyBonus.cpp:32-84):
// allocate attribute points into the BaseScore; refreshScore folds them into
// the live CurrentScore (= base + equipment) and sendScore shows it. Parity
// quirks: a ScoreBonus stockpile ≥300 spends 100 points per click, and Int/Con
// also add 2×points to MaxMP/MaxHP directly.
func (d *Dispatcher) applyScoreBonus(w *world.World, s *world.Session, e *world.Entity, detail int) {
	if e.ScoreBonus == 0 {
		d.sendScore(w, s, e)
		return
	}
	points := int16(1)
	if e.ScoreBonus >= 300 {
		points = 100
	}
	switch detail {
	case protocol.DetailStr:
		e.BaseStr += points
	case protocol.DetailInt:
		e.BaseInt += points
		e.BaseMaxMP += 2 * int32(points)
	case protocol.DetailDex:
		e.BaseDex += points
	case protocol.DetailCon:
		e.BaseCon += points
		e.BaseMaxHP += 2 * int32(points)
	default:
		return
	}
	e.ScoreBonus -= uint16(points)
	d.refreshScore(e)
	d.sendEtc(w, s, e) // remaining points live in UpdateEtc (B10)
	d.sendScore(w, s, e)
}

// accountSecure handles _MSG_AccountSecure (0x0FDE): the numeric PIN
// (lote2-sessao-conta.md). ChangeNumeric selects verify (0) vs set/change (1). The
// PIN is validated against an argon2id hash on the dbServer (issue #120) — never
// plaintext, never logged. On success the client gets a header-only _MSG_AccountSecure
// (ID=ESCENE_FIELD) so it advances past the secure-password screen; on a bad PIN it
// gets _MSG_AccountSecureFail and stays put.
//
// First-time set: a verify against an account with no PIN yet takes the supplied
// token as the new PIN (legacy NumericToken[0]==-1 behavior). Without a dbServer the
// step is acknowledged so bring-up still works (allow-all, like billing).
func (d *Dispatcher) accountSecure(w *world.World, s *world.Session, _ protocol.Header, payload []byte) {
	var body protocol.MsgAccountSecureBody
	if err := body.Decode(payload); err != nil {
		return
	}
	if s.AccountID == 0 {
		return // no account bound yet — ignore
	}
	pin := body.PIN()
	change := body.ChangeNumeric == 1
	accountID := s.AccountID
	p := w.Persistence()

	w.Go(s, func() func(*world.World, *world.Session) {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()

		var ok bool
		var err error
		switch {
		case change:
			ok, err = p.SetPin(ctx, accountID, pin)
		default:
			var res world.PinResult
			res, err = p.VerifyPin(ctx, accountID, pin)
			if res == world.PinNotSet && err == nil {
				ok, err = p.SetPin(ctx, accountID, pin) // first-time set: the typed PIN becomes the PIN
			} else {
				ok = res == world.PinOK
			}
		}
		return func(w *world.World, s *world.Session) { d.completeAccountSecure(w, s, ok, err) }
	})
}

// completeAccountSecure runs back in the loop with the PIN result. A missing
// backend (errNoPersistence) degrades to allow-all so early bring-up isn't blocked
// on the secure-password screen.
func (d *Dispatcher) completeAccountSecure(w *world.World, s *world.Session, ok bool, err error) {
	if err != nil {
		d.log.Warn("account secure check failed", "conn", s.Conn, "err", err)
		ok = true // degrade to allow (no dbServer, or transient error) — never leak the PIN
	}
	if ok {
		w.SendTo(s, protocol.Header{Type: protocol.MsgAccountSecure, ID: protocol.IDScene}, nil)
		return
	}
	w.SendTo(s, protocol.Header{Type: protocol.MsgAccountSecureFail, ID: protocol.IDScene}, nil)
}

// quest handles _MSG_Quest (0x028B): NPC quest interaction. Body is
// MSG_STANDARDPARM2 (Parm1 = npcIndex, Parm2 = confirm). The NPC sub-type comes
// from MOB.Merchant (+ EF_GRADE0 for Merchant==100), see _MSG_Quest-npcs.md.
//
// Routed so far: the whole Quest 256 chain (grade 0-4), the PERZEN item-exchange
// NPCs (grade 7/8/9), Mestre Grifo (Merchant 23) — a server-content shortcut into
// the Quest 256 arenas — and the King Arch creation path, plus the standalone
// service NPCs below. The remaining quest NPC types (tutorials, teleports) are
// not routed yet.
func (d *Dispatcher) quest(w *world.World, s *world.Session, _ protocol.Header, payload []byte) {
	e := w.Entity(s.Conn)
	if e == nil || e.HP <= 0 || s.Mode != world.UserPlay {
		return
	}
	if s.Trade.Active {
		d.removeTrade(w, s) // interacting with a quest NPC cancels a trade
	}
	npcIndex, confirm, ok := protocol.StandardParm2(payload)
	if !ok || npcIndex < world.MaxUser || int(npcIndex) >= world.MaxMob {
		return
	}
	npc := w.Entity(int(npcIndex))
	if npc == nil || npc.Mode == world.MobEmpty {
		return
	}
	if isSurvivorNPC(npc) {
		d.survivorExchange(w, s, e)
		return
	}

	if isMestreHabNPC(npc) {
		d.mestreHab(w, s, e, npc, confirm)
		return
	}

	// CARBUNCLE_WIND (_MSG_Quest.cpp:110): the Ajudante* are Merchant 120.
	if isCarbuncleNPC(npc) {
		d.carbuncleWind(w, s, e, npc)
		return
	}

	// TREINADORNEWBIE1..4 (_MSG_Quest.cpp:82-101): routed by the template's
	// MOB.Merchant before the Coveiro, whose CurrentScore.Merchant 100 /
	// EF_GRADE0 0 Treinador1 also has (issue #395).
	if step, ok := newbieTrainerStep(npc); ok {
		d.newbieQuest(w, s, e, npc, step)
		return
	}
	// QUEST_COVEIRO (Merchant 100, EF_GRADE0 0): step 1 of the Quest 256 chain.
	// Grade is also 0 for Merchant-100 templates without EF_GRADE0; routing those
	// here matches BASE_GetItemAbilityNosanc in the legacy server.
	if npc.Merchant == 100 && npc.Grade == 0 {
		d.quest256NPC(w, s, e, quest256Steps[0], itemVelaDoCoveiro)
		return
	}
	// QUEST_JARDINEIRO (Merchant 100, EF_GRADE0 1): second Quest 256 arena.
	if npc.Merchant == 100 && npc.Grade == 1 {
		d.quest256NPC(w, s, e, quest256Steps[1], itemColheitaDoJardineiro)
		return
	}
	// QUEST_KAIZEN (Merchant 100, EF_GRADE0 2): third Quest 256 arena, the
	// "Ressureicao do Cavaleiro Negro" quest (_MSG_Quest.cpp:382). The Patrulha of
	// the Dungeon Negro asks for the Cura do Batedor.
	if npc.Merchant == 100 && npc.Grade == 2 {
		d.quest256NPC(w, s, e, quest256Steps[2], itemCuraDoBatedor)
		return
	}
	// QUEST_HIDRA (Merchant 100, EF_GRADE0 3): fourth Quest 256 arena, the
	// "Hidra Imortal" quest (_MSG_Quest.cpp:426). Same Patrulha NPC name as the
	// Kaizen step, one tier up: it asks for the Mana do Batedor.
	if npc.Merchant == 100 && npc.Grade == 3 {
		d.quest256NPC(w, s, e, quest256Steps[3], itemManaDoBatedor)
		return
	}
	// QUEST_ELFOS (Merchant 100, EF_GRADE0 4): fifth and last Quest 256 arena, the
	// "Inicio da Infelicidade" quest (_MSG_Quest.cpp:470). The Guarda of the
	// Submundo asks for the Emblema do Guarda.
	if npc.Merchant == 100 && npc.Grade == 4 {
		d.quest256NPC(w, s, e, quest256Steps[4], itemEmblemaDoGuarda)
		return
	}
	// LIDER_APRENDIZ (Merchant 100, EF_GRADE0 5): the Arch's green cape
	// (issue #397, _MSG_Quest.cpp:2625).
	if isLiderAprendizNPC(npc) {
		d.liderAprendiz(w, s, e, npc)
		return
	}
	// QUEST_CAPAREAL (Merchant 100, EF_GRADE0 13): Royal Cape quest entry.
	if npc.Merchant == 100 && npc.Grade == 13 {
		d.royalCapeQuest(w, s, e)
		return
	}
	// PERZEN (Merchant 100, EF_GRADE0 ∈ {7,8,9}): the item exchange.
	if npc.Merchant == 100 && npc.Grade >= 7 && npc.Grade <= 9 {
		d.perzenExchange(w, s, npc)
		return
	}
	// GUARDA_REAL_EVT1 (MOB.Merchant 100, EF_GRADE0 30): Bolsa da Sorte -> Baú
	// de Runas (issue #462, _MSG_Quest.cpp:2665).
	if isGuardaRealNPC(npc) {
		d.guardaReal(w, s, e, npc)
		return
	}
	if npc.Merchant == 23 {
		d.mestreGrifo(w, s, e, npc)
		return
	}
	// CAPAVERDE_TELEPORT (Merchant 100, EF_GRADE0 14): apprentice-arena teleport
	// (issue #139, _MSG_Quest.cpp:2168).
	if npc.Merchant == 100 && npc.Grade == 14 {
		d.capaverdeTeleport(w, s, e)
		return
	}
	// MOLARGARGULA (Merchant 100, EF_GRADE0 15): _MSG_Quest.cpp:2236.
	if npc.Merchant == 100 && npc.Grade == 15 {
		d.molarGargula(w, s, e)
		return
	}
	// CAPAVERDE_TRADE (Merchant 8, "Chefe_Treina."): green-cape hand-in
	// (issue #139, _MSG_Quest.cpp:2189).
	if npc.Merchant == 8 {
		d.capaverdeTrade(w, s, e)
		return
	}
	// AMU_MISTICO (Merchant 10, "Cap.Mercenario"): Terra Mistica party quest
	// (_MSG_Quest.cpp:254).
	if npc.Merchant == 10 {
		d.amuMistico(w, s, e, int(confirm))
		return
	}
	// EXPLOIT_LEADER (MOB.Merchant 11, "Cap.Explor."): Terra Mistica step 3
	// (issue #403, _MSG_Quest.cpp:1626).
	if isExploitLeaderNPC(npc) {
		d.exploitLeader(w, s, e, npc)
		return
	}
	// CURANDEIRO (MOB.Merchant 200, _MSG_Quest.cpp:2717, issue #461): tem
	// CurrentScore.Merchant 13, então vem antes de qualquer rota do Merchant 13.
	if isHealerNPC(npc) {
		d.healer(w, s, e)
		return
	}
	// JEFFI / SHAMA (MOB.Merchant 12 / 13): the Círculo Divino (issue #405,
	// _MSG_Quest.cpp:514-691).
	if isJeffiNPC(npc) {
		d.jeffi(w, s, e, npc)
		return
	}
	if isShamaNPC(npc) {
		d.shama(w, s, e, npc)
		return
	}
	// BLACKORACLE (Merchant 78): merges the two soul items into the Pedra da Imortalidade
	// (1742, _MSG_Quest.cpp:2257-2332).
	if npc.Merchant == 78 {
		d.blackOracle(w, s, e)
		return
	}
	// COMP_SEPHI (Merchant 19): crafts the class Sephirot from 8 Pedras + coin
	// (_MSG_Quest.cpp:2103).
	if npc.Merchant == 19 {
		d.compSephi(w, s, e, npc, int(confirm))
		return
	}
	// KIBITA (Merchant 74): permanently unlocks Mortal Soul with the
	// class-specific Secreta stone (_MSG_Quest.cpp:2518-2558).
	if npc.Merchant == 74 {
		d.kibitaSoul(w, s, e)
		return
	}
	if isKingQuestNPC(npc) {
		d.kingQuest(w, s, e, npc, int(confirm))
		return
	}
	// URNAMMU (MOB.Merchant 76): Sub-Celestial class change (issue #410,
	// _MSG_Quest.cpp:1248).
	if isUrnammuNPC(npc) {
		d.urnammu(w, s, e)
		return
	}
	// UXMAL (MOB.Merchant 72): Pista de Runas registration (_MSG_Quest.cpp:1313).
	if isUxmalNPC(npc) {
		d.uxmal(w, s, e)
		return
	}
	// MOUNT_MASTER (MOB.Merchant 58): cura a montaria morta (issue #457,
	// _MSG_Quest.cpp:171).
	if isMountMasterNPC(npc) {
		d.mountMaster(w, s, e, npc, confirm)
		return
	}
	// GODGOVERNMENT (MOB.Merchant 68): abates viram pontos de PK (issue #460,
	// _MSG_Quest.cpp:2566).
	if isGodGovernmentNPC(npc) {
		d.godGovernment(w, s, e, npc)
		return
	}
	// ARZAN_DRAGON (MOB.Merchant 62): Griupan por gold e materiais (issue #458,
	// _MSG_Quest.cpp:1398).
	if isArzanDragonNPC(npc) {
		d.arzanDragon(w, s, e, npc)
		return
	}
	// KINGDOM (MOB.Merchant 26): sair do reino (issue #463, _MSG_Quest.cpp:1128).
	if isKingdomBrokerNPC(npc) {
		d.kingdomBroker(w, s, e, int(confirm))
		return
	}
	// ZAKUM (MOB.Merchant 30): quem está na quest do Castelo Zakum (issue
	// #464, _MSG_Quest.cpp:239).
	if isZakumNPC(npc) {
		d.zakum(w, s, npc)
		return
	}
	// GOLD_DRAGON (MOB.Merchant 4): Dragão Dourado (issue #459,
	// _MSG_Quest.cpp:1471). Por último: o byte 4 também está em NPCs que as
	// rotas acima já atendem pelo CurrentScore.Merchant.
	if isGoldDragonNPC(npc) {
		d.goldDragon(w, s, e, npc)
		return
	}
	d.log.Debug("quest NPC not implemented", "conn", s.Conn, "npc", npcIndex, "merchant", npc.Merchant, "grade", npc.Grade)
}

// kingQuest ports the KING case (_MSG_Quest.cpp:694-1124) in the legacy order:
// the Clan gate (:740-741), the price quote on confirm 0 (:762-767), then, with
// Equip[10]=1742 and a Sephirot in Equip[11] (:769), the Pedra Ideal craft
// (:771-840) ahead of the Mortal's Arch creation (:842-866), and finally the
// cape service (:869-1124). The quote is a global in the legacy; the Go fetches
// it asynchronously only for the legs that use it (confirm 0 and the cape),
// which changes nothing observable for the stone and Arch legs.
func (d *Dispatcher) kingQuest(w *world.World, s *world.Session, e, npc *world.Entity, confirm int) {
	if clan := kingClanFromCape(e.Clan, e.Equip[capeEquipSlot].Index); clan != 0 && clan != npc.Clan {
		return
	}
	if confirm != 0 && e.Equip[immortalityStoneEquipSlot].Index == immortalityStoneItem &&
		e.Equip[sephirotEquipSlot].Index >= archSephirotMin && e.Equip[sephirotEquipSlot].Index <= archSephirotMax {
		if d.kingPedraIdeal(w, s, e, npc) {
			return
		}
		if e.ClassMaster == classMasterMortal && e.Level >= 299 {
			d.kingArch(w, s, e, npc, confirm)
			return
		}
	}
	d.kingCapeService(w, s, e, npc, confirm)
}

// Pedra_Ideal (5338, EF_VOLATILE 211) and the four Pedras Secretas the King
// fuses into it (_MSG_Quest.cpp:771-840). The 1742 behind immortalityStoneItem
// is the Pedra_da_Imortalidade, the King's Equip[10] gear, not this stone;
// right-clicking the 5338 is what turns an Arch into a Celestial (useIdealStone).
const pedraIdealItem = 5338

var pedraSecretaItems = [...]int16{5334, 5335, 5336, 5337}

// kingPedraIdeal ports the Pedra Ideal craft (_MSG_Quest.cpp:771-840), open to
// every ClassMaster: with the four Pedras Secretas in the inventory, the first
// 5334 becomes a fresh 5338 in place, the first 5335/5336/5337 are erased and
// the King's gear (Equip[10]/[11]) is consumed. It reports whether it ran, so
// the caller falls through to the Arch creation otherwise, as the legacy does.
func (d *Dispatcher) kingPedraIdeal(w *world.World, s *world.Session, e, npc *world.Entity) bool {
	slots, ok := pedraSecretaSlots(e)
	if !ok {
		return false
	}
	// The legacy walks the inventory once and sends each slot as it rewrites
	// it, so the refreshes go out in slot order.
	for i := 0; i < activeCarryLimit(e); i++ {
		for k, slot := range slots {
			if slot != i {
				continue
			}
			e.Carry[i] = world.Item{}
			if k == 0 {
				e.Carry[i].Index = pedraIdealItem
			}
			d.sendSlot(w, s, world.ItemPlaceCarry, i, e.Carry[i])
		}
	}
	e.Equip[immortalityStoneEquipSlot] = world.Item{}
	d.sendSlot(w, s, world.ItemPlaceEquip, immortalityStoneEquipSlot, e.Equip[immortalityStoneEquipSlot])
	e.Equip[sephirotEquipSlot] = world.Item{}
	d.sendSlot(w, s, world.ItemPlaceEquip, sephirotEquipSlot, e.Equip[sephirotEquipSlot])
	// SendSay(_NN_My_King_Bless1) regardless of the King's kingdom (:832).
	d.sendNPCChatText(w, s, npc.ID, msgKingBless1)
	w.SaveCharacterThen(s, func(*world.World, *world.Session) {})
	d.log.Info("king make ideal_stone", "conn", s.Conn, "name", e.Name, "level", e.Level)
	return true
}

// pedraSecretaSlots finds the first accessible carry slot holding each of the
// four Pedras Secretas, in pedraSecretaItems order. ok is false when any one is
// missing. Both the King (_MSG_Quest.cpp:776-800) and the Pedra da Furia
// (_MSG_UseItem.cpp:3480-3536) erase the first one of each.
func pedraSecretaSlots(e *world.Entity) (slots [len(pedraSecretaItems)]int, ok bool) {
	for k := range slots {
		slots[k] = -1
	}
	limit := activeCarryLimit(e)
	for i := 0; i < limit; i++ {
		for k, stone := range pedraSecretaItems {
			if slots[k] < 0 && e.Carry[i].Index == stone {
				slots[k] = i
			}
		}
	}
	for _, slot := range slots {
		if slot < 0 {
			return slots, false
		}
	}
	return slots, true
}

// kingCapeService ports the cape half of the KING case (_MSG_Quest.cpp:694-1124)
// in the legacy order: kingdom gate, price quote (confirm 0), finished cape
// blessing, Celestial/Mortal requirements, sapphire count (or the equipped
// Emblema_do_Reino), payment, the new cape and the King's blessing.
func (d *Dispatcher) kingCapeService(w *world.World, s *world.Session, e, npc *world.Entity, confirm int) {
	npcID, kingdom := npc.ID, npc.Clan
	if capeClan, _ := capeKingdomMode(e.Equip[capeEquipSlot].Index); capeClan != 0 && capeClan != kingdom {
		d.notify(w, s, NoticeReqNotMet)
		return
	}
	if kingdom != clanHekalotia && kingdom != clanAkelonia {
		d.notify(w, s, NoticeReqNotMet)
		return
	}
	p := w.Persistence()
	w.Go(s, func() func(*world.World, *world.Session) {
		quote, err := p.QuoteKingdomCape(context.Background())
		return func(w *world.World, s *world.Session) {
			if err != nil {
				d.notify(w, s, NoticeReqNotMet)
				return
			}
			cost := quote.HekalotiaCost
			if kingdom == clanAkelonia {
				cost = quote.AkeloniaCost
			}
			if confirm == 0 {
				d.sendNPCChatText(w, s, npcID, fmt.Sprintf(msgNeedSapphire, cost))
				return
			}
			d.kingCapePurchase(w, s, e, npcID, kingdom, cost, quote.Revision)
		}
	})
}

// kingCapePurchase is the confirmed leg of the cape service
// (_MSG_Quest.cpp:869-1118).
func (d *Dispatcher) kingCapePurchase(w *world.World, s *world.Session, e *world.Entity, npcID int, kingdom uint8, cost int, revision int64) {
	current := e.Equip[capeEquipSlot]
	if _, mode := capeKingdomMode(current.Index); mode >= 2 {
		d.sendNPCChatText(w, s, npcID, kingBlessing(kingdom))
		return
	}
	target, refusal := kingdomCapeTarget(e.ClassMaster, e.Level, current, kingdom)
	switch refusal {
	case capeRefusedSilently:
		return
	case capeRefusedLevel:
		d.sendNPCChatText(w, s, npcID, msgNeedLevel)
		return
	}
	// An equipped Emblema_do_Reino replaces the sapphires: the legacy skips
	// both the sapphire check and the consume loop while Equip[13] is 4081,
	// then erases it (_MSG_Quest.cpp:997,1016,1038-1042). The Celestial
	// branch has no such exemption (_MSG_Quest.cpp:893).
	emblem := !isCelestialMaster(e.ClassMaster) && e.Equip[kingdomEmblemEquipSlot].Index == kingdomEmblemItem
	if !emblem && sapphireValue(e) < cost {
		d.sendNPCChatText(w, s, npcID, fmt.Sprintf(msgNeedSapphire, cost))
		return
	}
	staged := *e
	var changed []int
	if emblem {
		staged.Equip[kingdomEmblemEquipSlot] = world.Item{}
	} else {
		changed = paySapphires(&staged, cost)
	}
	staged.Equip[capeEquipSlot] = target
	// The legacy never writes MOB.Clan here; GetCurrentScore derives it from
	// the new mantle on the next score pass (Basedef.cpp:3222-3247), which the
	// Go score refresh does not model, so it is applied with the purchase.
	staged.Clan = kingClanFromCape(staged.Clan, target.Index)
	guild := kingCapeGuild(e)
	save := w.CharacterSaveFor(s, &staged)
	p := w.Persistence()
	w.Go(s, func() func(*world.World, *world.Session) {
		_, committed, purchaseErr := p.PurchaseKingdomCape(context.Background(), revision, kingdom, guild, save)
		return func(w *world.World, s *world.Session) {
			if purchaseErr != nil || !committed {
				d.notify(w, s, NoticeReqNotMet)
				return
			}
			*e = staged
			for _, slot := range changed {
				d.sendSlot(w, s, world.ItemPlaceCarry, slot, e.Carry[slot])
			}
			if emblem {
				d.sendSlot(w, s, world.ItemPlaceEquip, kingdomEmblemEquipSlot, e.Equip[kingdomEmblemEquipSlot])
			}
			d.sendSlot(w, s, world.ItemPlaceEquip, capeEquipSlot, e.Equip[capeEquipSlot])
			d.sendNPCChatText(w, s, npcID, kingBlessing(kingdom))
			applyKingCapeGuild(w, guild, kingdom)
			d.refreshScore(e)
			d.sendScore(w, s, e)
		}
	})
}

// kingCapeGuild picks the guild the purchase rewrites: only a guild leader's
// (Guild != 0 && GuildLevel == 9), and only the Celestial branch also zeroes
// its Fame (_MSG_Quest.cpp:954-971); the Mortal/Arch branch, sapphires or
// Emblema_do_Reino alike, writes the Clan alone (_MSG_Quest.cpp:1098-1114).
func kingCapeGuild(e *world.Entity) world.KingdomCapeGuild {
	if e.Guild == 0 || e.GuildLevel != guildLeaderLevel {
		return world.KingdomCapeGuild{}
	}
	return world.KingdomCapeGuild{ID: e.Guild, ResetFame: isCelestialMaster(e.ClassMaster)}
}

// applyKingCapeGuild mirrors the committed guild row into the world's guild
// cache, the Go stand-in for the GuildInfo[Guild] write the legacy relays to
// the DBServer with MSG_GuildInfo (_MSG_Quest.cpp:956-970). The client gets no
// packet for it in the legacy either. Loop-only.
func applyKingCapeGuild(w *world.World, guild world.KingdomCapeGuild, kingdom uint8) {
	if guild.ID == 0 {
		return
	}
	w.SetGuildClan(guild.ID, kingdom)
	if guild.ResetFame {
		w.SetGuildFame(guild.ID, 0)
	}
}

// Legacy texts (Language.txt, Windows-1252); the quote keeps the Go wording.
const (
	msgNeedSapphire = "Sao necessarias %d safiras."                            // _DN_Need_D_Sapphire (177)
	msgKingBless1   = "Que a luz de Sephira o ilumine."                        // _NN_My_King_Bless1 (178)
	msgKingBless2   = "Que a for\xe7a divina o aben\xe7oe."                    // _NN_My_King_Bless2 (179)
	msgNeedLevel    = "N\xe3o possui n\xedvel suficiente, retorne mais tarde." // _NN_Need_Level (180)
)

// kingBlessing is the line the King says after a sale or to a finished cape:
// Bless1 for ReiClan 7, Bless2 otherwise (_MSG_Quest.cpp:870-874,1086-1089).
func kingBlessing(kingdom uint8) string {
	if kingdom == clanHekalotia {
		return msgKingBless1
	}
	return msgKingBless2
}

func isCelestialMaster(classMaster uint8) bool {
	return classMaster == classMasterCelestial || classMaster == classMasterCelestialCS || classMaster == classMasterSCelestial
}

// capeKingdomMode returns the kingdom a cape pins its wearer to and the legacy
// CapeMode: 2 = finished kingdom cape, 1 = upgradable, 0 = none
// (_MSG_Quest.cpp:700-738). 734-737 set the Clan but keep CapeMode 0.
func capeKingdomMode(index int16) (uint8, int) {
	switch index {
	case 543, 3191, 3194, 3197:
		return clanHekalotia, 2
	case 544, 3192, 3195, 3198:
		return clanAkelonia, 2
	case 545:
		return clanHekalotia, 1
	case 546:
		return clanAkelonia, 1
	case 734, 736:
		return clanHekalotia, 0
	case 735, 737:
		return clanAkelonia, 0
	case 549, 3193, 3196:
		return 0, 1
	default:
		return 0, 0
	}
}

type capeRefusal int

const (
	capeGranted         capeRefusal = iota
	capeRefusedSilently             // Celestial without the 3199 (_MSG_Quest.cpp:879)
	capeRefusedLevel                // _NN_Need_Level (_MSG_Quest.cpp:977,1118)
)

// kingdomCapeTarget computes the cape the King hands over, keeping the old
// item's effects where the legacy only rewrites sIndex (548/549/3193/3196 and
// the Celestial 3199) and clearing it elsewhere (_MSG_Quest.cpp:933-940,1044-1080).
func kingdomCapeTarget(classMaster uint8, level int32, current world.Item, kingdom uint8) (world.Item, capeRefusal) {
	pick := func(hekalotia, akelonia int16) int16 {
		if kingdom == clanHekalotia {
			return hekalotia
		}
		return akelonia
	}
	if isCelestialMaster(classMaster) {
		if current.Index != 3199 {
			return world.Item{}, capeRefusedSilently
		}
		current.Index = pick(3197, 3198)
		return current, capeGranted
	}
	if level < 219 {
		return world.Item{}, capeRefusedLevel
	}
	_, mode := capeKingdomMode(current.Index)
	if mode == 1 && level < 255 {
		return world.Item{}, capeRefusedLevel
	}
	if mode == 0 {
		if current.Index != 548 {
			current = world.Item{}
		}
		current.Index = pick(545, 546)
		return current, capeGranted
	}
	switch current.Index {
	case 3193:
		current.Index = pick(3191, 3192)
	case 3196:
		current.Index = pick(3194, 3195)
	default:
		if current.Index != 549 {
			current = world.Item{}
		}
		current.Index = pick(543, 544)
	}
	return current, capeGranted
}

// sapphireValue counts the bag's sapphires: 697 is worth 1, 4131 is worth 10
// (_MSG_Quest.cpp:986-995).
func sapphireValue(e *world.Entity) int {
	total := 0
	for i := 0; i < activeCarryLimit(e); i++ {
		switch e.Carry[i].Index {
		case sapphireUnit1:
			total++
		case sapphireUnit10:
			total += 10
		}
	}
	return total
}

// paySapphires consumes sapphires in bag order until the price is covered,
// returning the cleared slots. A 4131 is erased whole even when less than 10
// was still due; there is no change (_MSG_Quest.cpp:1016-1035).
func paySapphires(e *world.Entity, cost int) []int {
	var changed []int
	for i := 0; i < activeCarryLimit(e) && cost > 0; i++ {
		switch e.Carry[i].Index {
		case sapphireUnit1:
			cost--
		case sapphireUnit10:
			cost = max(cost-10, 0)
		default:
			continue
		}
		e.Carry[i] = world.Item{}
		changed = append(changed, i)
	}
	return changed
}

const (
	kingQuestMerchant = 111

	immortalityStoneItem      = 1742 // Pedra_da_Imortalidade (no EF_VOLATILE)
	immortalityStoneEquipSlot = 10
	sephirotEquipSlot         = 11
	archSephirotMin           = 1760
	archSephirotMax           = 1763
	capeEquipSlot             = 15
	pedraIdealsCraftCoin      = 30_000_000
)

// Emblema_do_Reino, dropped by the Cav._Mortal of the "Cavaleiro do Reino"
// quest; equipped, it pays for the kingdom cape (_MSG_Quest.cpp:997).
const (
	kingdomEmblemItem      = 4081
	kingdomEmblemEquipSlot = 13
)

const (
	kibitaSoulMinLevel  = 369
	kibitaSoulSkillBit  = int32(1 << 30)
	kibitaCapeHekalotia = int16(3194)
	kibitaCapeAkelonia  = int16(3195)
	kibitaCapeNeutral   = int16(3196)
)

var kibitaSoulStones = [...]int16{5334, 5336, 5335, 5337}

// kibitaSoul ports the permanent Soul branch of KIBITA. The citizenship branch
// and the compile-time KIBITA_SOUL event buff are separate legacy services and
// intentionally remain disabled until their own state and scheduling are ported.
func (d *Dispatcher) kibitaSoul(w *world.World, s *world.Session, e *world.Entity) {
	if e.ClassMaster != classMasterMortal || e.Level < kibitaSoulMinLevel || e.LearnedSkill&kibitaSoulSkillBit != 0 {
		d.notify(w, s, NoticeReqNotMet)
		return
	}
	if int(e.Class) >= len(kibitaSoulStones) {
		d.notify(w, s, NoticeReqNotMet)
		return
	}

	stone := kibitaSoulStones[e.Class]
	slot := -1
	for i := 0; i < activeCarryLimit(e); i++ {
		if e.Carry[i].Index == stone {
			slot = i
			break
		}
	}
	if slot < 0 {
		d.notify(w, s, NoticeReqNotMet)
		return
	}

	e.Carry[slot] = world.Item{}
	e.LearnedSkill |= kibitaSoulSkillBit
	cape := kibitaCapeNeutral
	switch e.Clan {
	case clanHekalotia:
		cape = kibitaCapeHekalotia
	case clanAkelonia:
		cape = kibitaCapeAkelonia
	}
	e.Equip[capeEquipSlot] = world.Item{Index: cape}
	d.sendSlot(w, s, world.ItemPlaceCarry, slot, e.Carry[slot])
	d.sendSlot(w, s, world.ItemPlaceEquip, capeEquipSlot, e.Equip[capeEquipSlot])
	d.refreshScore(e)
	d.sendScore(w, s, e)
	d.sendEtc(w, s, e)

	d.log.Info("mortal soul learned", "conn", s.Conn, "name", e.Name, "class", e.Class, "stone", stone, "cape", cape)
	d.returnToCharacterSelection(w, s, func(w *world.World, s *world.Session) {
		w.SendTo(s, protocol.Header{Type: protocol.MsgSendArchEffect, ID: protocol.IDScene},
			protocol.EncodeStandardParm(int32(s.Slot)))
	})
}

func isKingQuestNPC(npc *world.Entity) bool {
	if npc == nil {
		return false
	}
	// The Go loader stores real King templates by CurrentScore.Merchant (111),
	// while the legacy switch routes KING from top-level MOB.Merchant 14/15.
	// Accept both shapes so content and future loaders can use either source.
	return npc.Merchant == kingQuestMerchant || npc.Merchant == 14 || npc.Merchant == 15
}

// The two kingdom Clan values (REINO_BLUE / REINO_RED, Source/Code/Basedef.h:235-236).
const (
	clanHekalotia = 7 // REINO_BLUE
	clanAkelonia  = 8 // REINO_RED
)

// kingClanFromCape derives the player's effective Clan from their cape: certain
// capes override the wearer's guild Clan to 7 or 8 regardless of their actual
// clan (_MSG_Quest.cpp:704-726, Basedef.cpp:3212-3247). CapeMode (the cape-reward
// branches further down the legacy case) is out of scope here — only the Clan
// override matters, for the King's Arch gate and the /reino routing.
func kingClanFromCape(clan uint8, capeIndex int16) uint8 {
	switch capeIndex {
	case 543, 545, 734, 736, 3191, 3194, 3197:
		return clanHekalotia
	case 544, 546, 735, 737, 3192, 3195, 3198:
		return clanAkelonia
	default:
		return clan
	}
}

// kingArch handles the KING npcMode's Arch-creation path (_MSG_Quest.cpp:694-867).
// Ported: the Clan/cape faction gate (:696-741), the confirm==0 ask leg
// (:762-767, without the Sapphire-price text — UNVERIFIED wire format), and the
// Equip[10]==1742 (Pedra da Imortalidade) + Equip[11]∈[1760,1763] (Sephirot) + Mortal/level
// gate (:769, :842-866). kingQuest runs the Pedra Ideal craft (:771-840,
// kingPedraIdeal) first, so a Mortal carrying the four Pedras Secretas gets the
// 5338 instead of the Arch, and sends the cape branches (:869-1124) to
// kingCapeService.
func (d *Dispatcher) kingArch(w *world.World, s *world.Session, e, npc *world.Entity, confirm int) {
	clan := kingClanFromCape(e.Clan, e.Equip[capeEquipSlot].Index)
	if clan != 0 && clan != npc.Clan {
		return
	}
	if confirm == 0 {
		return
	}
	if e.ClassMaster != classMasterMortal || e.Level < 299 {
		return
	}
	if e.Equip[immortalityStoneEquipSlot].Index != immortalityStoneItem {
		return
	}
	sephirot := int(e.Equip[sephirotEquipSlot].Index)
	if sephirot < archSephirotMin || sephirot > archSephirotMax {
		return
	}
	class := sephirot - archSephirotMin
	mortalFace := int(e.Equip[0].Index)
	if mortalFace <= 0 {
		if body := d.classBody(int(e.Class)); !body.Empty() {
			mortalFace = int(body.Index)
		}
	}
	if mortalFace <= 0 {
		d.log.Warn("king arch: missing mortal face", "conn", s.Conn, "name", e.Name, "class", e.Class)
		return
	}

	accID := s.AccountID
	name := e.Name
	mortalSlot := s.Slot
	s.Mode = world.UserWaitDB
	p := w.Persistence()
	w.Go(s, func() func(*world.World, *world.Session) {
		slot, ok, err := p.CreateArchCharacter(context.Background(), accID, name, class, mortalFace, mortalSlot, int(e.Level))
		var chars []world.CharSummary
		var listErr error
		if err == nil && ok {
			chars, listErr = p.ListCharacters(context.Background(), accID)
		}
		return func(w *world.World, s *world.Session) {
			d.completeKingArch(w, s, slot, ok, err, chars, listErr)
		}
	})
}

func (d *Dispatcher) completeKingArch(w *world.World, s *world.Session, archSlot int, ok bool, err error, chars []world.CharSummary, listErr error) {
	if err != nil {
		s.Mode = world.UserPlay
		d.log.Warn("king arch: db create failed", "conn", s.Conn, "account", s.AccountID, "err", err)
		d.notify(w, s, NoticeDBError)
		return
	}
	if !ok {
		s.Mode = world.UserPlay
		d.notify(w, s, NoticeNoEmptySlot)
		return
	}
	if listErr != nil {
		d.log.Warn("king arch: list after create failed", "conn", s.Conn, "account", s.AccountID, "err", listErr)
	}

	s.Mode = world.UserPlay
	e := w.Entity(s.Conn)
	if e == nil {
		return
	}
	e.Equip[immortalityStoneEquipSlot] = world.Item{}
	e.Equip[sephirotEquipSlot] = world.Item{}
	w.Send(s, protocol.MsgSendItem, protocol.EncodeSendItemBody(protocol.ItemPlaceEquip, immortalityStoneEquipSlot, itemToSel(e.Equip[immortalityStoneEquipSlot])))
	w.Send(s, protocol.MsgSendItem, protocol.EncodeSendItemBody(protocol.ItemPlaceEquip, sephirotEquipSlot, itemToSel(e.Equip[sephirotEquipSlot])))

	body := protocol.EncodeRemoveMobBody(2)
	w.ForEachInView(s.Conn, func(vs *world.Session, _ *world.Entity) {
		w.SendTo(vs, protocol.Header{Type: protocol.MsgRemoveMob, ID: uint16(s.Conn)}, body)
	})

	w.SaveCharacterThen(s, func(w *world.World, s *world.Session) {
		w.SaveCargoThen(s, func(w *world.World, s *world.Session) {
			if e := w.Entity(s.Conn); e != nil {
				e.Mode = world.MobUserDock
				e.ResetAffects()
			}
			s.Mode = world.UserSelChar
			w.Send(s, protocol.MsgCNFCharacterLogout, nil)
			if listErr == nil {
				w.SendTo(s, protocol.Header{Type: protocol.MsgCNFNewCharacter, ID: protocol.IDNewCharacter},
					protocol.EncodeCNFNewCharacterBody(d.selCharsFrom(chars)))
			}
			w.SendTo(s, protocol.Header{Type: protocol.MsgSendArchEffect, ID: protocol.IDScene},
				protocol.EncodeStandardParm(int32(archSlot)))
		})
	})
}

const (
	capaverdeMinLevel = 99
	capaverdeMaxLevel = 150

	capaverdeTicketEquipSlot = 13
	capaverdeTicketItem      = 4080
	greenCapeItem            = 4006
)

// capaverdeTeleport handles CAPAVERDE_TELEPORT (Merchant 100, EF_GRADE0 14):
// the apprentice-arena teleport step of the green-cape chain
// (_MSG_Quest.cpp:2168-2186). No item is consumed and the legacy case never
// checks confirm.
func (d *Dispatcher) capaverdeTeleport(w *world.World, s *world.Session, e *world.Entity) {
	if e.ClassMaster != classMasterMortal || e.Level < capaverdeMinLevel || e.Level >= capaverdeMaxLevel {
		d.notify(w, s, NoticeReqNotMet)
		return
	}
	d.doTeleport(w, s, 2245+int16(w.Rand().Intn(5)-3), 1576+int16(w.Rand().Intn(5)-3))
}

const (
	royalCapeMinLevel = 199
	royalCapeMaxLevel = 254
)

// royalCapeQuest handles the Royal Guard entry gate from _MSG_Quest.cpp.
func (d *Dispatcher) royalCapeQuest(w *world.World, s *world.Session, e *world.Entity) {
	if e.ClassMaster != classMasterMortal || e.Level < royalCapeMinLevel || e.Level >= royalCapeMaxLevel {
		d.notify(w, s, NoticeReqNotMet)
		return
	}
	d.doTeleport(w, s, 1740+int16(w.Rand().Intn(5)-3), 1725+int16(w.Rand().Intn(5)-3))
}

// capaverdeTrade handles CAPAVERDE_TRADE (Merchant 8, "Chefe_Treina."): the
// green-cape hand-in (_MSG_Quest.cpp:2189-2234). Requires item 4080 equipped
// in slot 13 (the apprentice graduation token) and no cape already equipped;
// consumes the token and grants the green cape (item 4006) into the cape
// slot. The legacy case never checks confirm.
func (d *Dispatcher) capaverdeTrade(w *world.World, s *world.Session, e *world.Entity) {
	if e.ClassMaster != classMasterMortal || e.Level < capaverdeMinLevel || e.Level >= capaverdeMaxLevel {
		d.notify(w, s, NoticeReqNotMet)
		return
	}
	if e.Equip[capaverdeTicketEquipSlot].Index != capaverdeTicketItem {
		d.notify(w, s, NoticeReqNotMet)
		return
	}
	if e.Equip[capeEquipSlot].Index != 0 {
		d.notify(w, s, NoticeAlreadyDone)
		return
	}
	e.Equip[capaverdeTicketEquipSlot] = world.Item{}
	e.Equip[capeEquipSlot] = world.Item{Index: greenCapeItem}
	w.Send(s, protocol.MsgSendItem, protocol.EncodeSendItemBody(protocol.ItemPlaceEquip, capaverdeTicketEquipSlot, itemToSel(e.Equip[capaverdeTicketEquipSlot])))
	w.Send(s, protocol.MsgSendItem, protocol.EncodeSendItemBody(protocol.ItemPlaceEquip, capeEquipSlot, itemToSel(e.Equip[capeEquipSlot])))
	d.refreshScore(e)
	d.sendScore(w, s, e)
	d.log.Info("capaverde trade complete", "conn", s.Conn, "name", e.Name)
}

const (
	molarGargulaMinLevel = 199
	molarGargulaMaxLevel = 254
)

// molarGargula handles MOLARGARGULA (Merchant 100, EF_GRADE0 15):
// _MSG_Quest.cpp:2236-2255. No item, no persisted flag, no confirm gate — a
// pure level/class-gated teleport.
func (d *Dispatcher) molarGargula(w *world.World, s *world.Session, e *world.Entity) {
	if e.ClassMaster != classMasterMortal || e.Level < molarGargulaMinLevel || e.Level >= molarGargulaMaxLevel {
		d.notify(w, s, NoticeReqNotMet)
		return
	}
	d.doTeleport(w, s, 817+int16(w.Rand().Intn(5)-3), 4062+int16(w.Rand().Intn(5)-3))
}

// amuMistico handles AMU_MISTICO (Merchant 10, "Cap.Mercenario"): the Terra
// Mistica party quest (_MSG_Quest.cpp:254-292). Requires ClassMaster Mortal,
// the quest not already done, and the caller to be the leader of a non-solo
// party. confirm==0 is a pure ask in the legacy case (SendSay only, no state
// change) — mirrored here as a no-op, matching kingArch's ask leg.
func (d *Dispatcher) amuMistico(w *world.World, s *world.Session, e *world.Entity, confirm int) {
	if e.TerraMistica != 0 || e.ClassMaster != classMasterMortal {
		d.notify(w, s, NoticeReqNotMet)
		return
	}
	if confirm == 0 {
		return
	}
	// Legacy party leaders keep Leader==0; the non-solo proof is PartyList.
	if e.Leader != 0 || partyMemberCount(e) == 0 {
		d.notify(w, s, NoticeReqNotMet)
		return
	}
	e.TerraMistica = 1
	w.SaveCharacterThen(s, func(*world.World, *world.Session) {})
	d.log.Info("terra mistica complete", "conn", s.Conn, "name", e.Name)
}

const (
	soulItem1               = 1740
	soulItem2               = 1741
	sapphireUnit1           = 697  // 1 sapphire unit
	sapphireUnit10          = 4131 // 10 sapphire units
	blackOracleCost         = 10   // sapphire units required
	pedraImortalidadeReward = immortalityStoneItem
)

// blackOracle handles BLACKORACLE (Merchant 78): merges the two soul items
// (1740 immediately followed by 1741 in Carry) plus 10 sapphire units into the
// Pedra da Imortalidade (item 1742) the King later requires in Equip[10]
// (_MSG_Quest.cpp:2257-2334; the reward is set at :2332).
// A 697 counts as 1 unit, a 4131 as 10. The legacy case never checks confirm.
func (d *Dispatcher) blackOracle(w *world.World, s *world.Session, e *world.Entity) {
	soulSlot := -1
	limit := activeCarryLimit(e)
	for i := 0; i < limit-1; i++ {
		if e.Carry[i].Index == soulItem1 && e.Carry[i+1].Index == soulItem2 {
			soulSlot = i
			break
		}
	}
	if soulSlot < 0 {
		d.notify(w, s, NoticeReqNotMet)
		return
	}
	units := 0
	for i := 0; i < limit; i++ {
		it := e.Carry[i]
		switch it.Index {
		case sapphireUnit1:
			units++
		case sapphireUnit10:
			units += 10
		}
	}
	if units < blackOracleCost {
		d.notify(w, s, NoticeReqNotMet)
		return
	}
	remaining := blackOracleCost
	for i := 0; i < limit; i++ {
		if remaining <= 0 {
			break
		}
		switch e.Carry[i].Index {
		case sapphireUnit1:
			e.Carry[i] = world.Item{}
			w.Send(s, protocol.MsgSendItem, protocol.EncodeSendItemBody(protocol.ItemPlaceCarry, i, itemToSel(e.Carry[i])))
			remaining--
		case sapphireUnit10:
			e.Carry[i] = world.Item{}
			w.Send(s, protocol.MsgSendItem, protocol.EncodeSendItemBody(protocol.ItemPlaceCarry, i, itemToSel(e.Carry[i])))
			if remaining -= 10; remaining < 0 {
				remaining = 0
			}
		}
	}
	e.Carry[soulSlot] = world.Item{}
	e.Carry[soulSlot+1] = world.Item{}
	w.Send(s, protocol.MsgSendItem, protocol.EncodeSendItemBody(protocol.ItemPlaceCarry, soulSlot, itemToSel(e.Carry[soulSlot])))
	w.Send(s, protocol.MsgSendItem, protocol.EncodeSendItemBody(protocol.ItemPlaceCarry, soulSlot+1, itemToSel(e.Carry[soulSlot+1])))

	slot := firstEmptyCarry(&e.Carry)
	if slot < 0 {
		d.notify(w, s, NoticeReqNotMet)
		return
	}
	e.Carry[slot] = world.Item{Index: pedraImortalidadeReward}
	w.Send(s, protocol.MsgSendItem, protocol.EncodeSendItemBody(protocol.ItemPlaceCarry, slot, itemToSel(e.Carry[slot])))
	d.log.Info("black oracle soul merge", "conn", s.Conn, "name", e.Name)
}

const compSephiCoinCost = pedraIdealsCraftCoin

// compSephi handles COMP_SEPHI (Merchant 19): crafts the class Sephirot
// (item 1759+npc.Class, i.e. 1760-1763) from 8 "Pedras" (items 1744-1751, one
// each) plus 30,000,000 coin (_MSG_Quest.cpp:2103-2166). confirm==0 is a pure
// ask in the legacy case (SendSay only) — mirrored as a no-op.
func (d *Dispatcher) compSephi(w *world.World, s *world.Session, e, npc *world.Entity, confirm int) {
	if confirm == 0 {
		return
	}
	const pedraCount = 8
	limit := activeCarryLimit(e)
	slots := make([]int, 0, pedraCount)
	for j := 0; j < pedraCount; j++ {
		found := -1
		for i := 0; i < limit; i++ {
			it := e.Carry[i]
			if it.Index == int16(1744+j) {
				found = i
				break
			}
		}
		if found < 0 {
			d.notify(w, s, NoticeReqNotMet)
			return
		}
		slots = append(slots, found)
	}
	if e.Coin < compSephiCoinCost {
		d.notify(w, s, NoticeReqNotMet)
		return
	}
	slot := firstEmptyCarry(&e.Carry)
	if slot < 0 {
		d.notify(w, s, NoticeReqNotMet)
		return
	}
	e.Coin -= compSephiCoinCost
	d.sendEtc(w, s, e)
	for _, i := range slots {
		e.Carry[i] = world.Item{}
		w.Send(s, protocol.MsgSendItem, protocol.EncodeSendItemBody(protocol.ItemPlaceCarry, i, itemToSel(e.Carry[i])))
	}
	// The Mestre de Skills templates carry Class 1..4 (Cap.Cavaleiros=1 ..
	// ForeLearner=4, STRUCT_MOB.Class @20), so the legacy 1759+Class yields the
	// 0-based player class's Sephirot 1760..1763 (_MSG_Quest.cpp:2157). kingArch
	// maps it back with Equip[11]-1760 (:845), so the two must stay in step.
	e.Carry[slot] = world.Item{Index: archSephirotMin - 1 + int16(npc.Class)}
	w.Send(s, protocol.MsgSendItem, protocol.EncodeSendItemBody(protocol.ItemPlaceCarry, slot, itemToSel(e.Carry[slot])))
	d.log.Info("sephirot created", "conn", s.Conn, "name", e.Name, "class", npc.Class)
}

type quest256Step struct {
	flag     uint8
	minLevel int32
	maxLevel int32
	x, y     int16
	area     questArea
}

var quest256Steps = []quest256Step{
	{flag: 1, minLevel: 39, maxLevel: 115, x: 2398, y: 2105, area: questArea{x1: 2379, y1: 2076, x2: 2426, y2: 2133}},
	{flag: 2, minLevel: 115, maxLevel: 190, x: 2234, y: 1714, area: questArea{x1: 2228, y1: 1700, x2: 2257, y2: 1728}},
	{flag: 3, minLevel: 190, maxLevel: 265, x: 464, y: 3902, area: questArea{x1: 459, y1: 3887, x2: 497, y2: 3916}},
	{flag: 4, minLevel: 265, maxLevel: 320, x: 668, y: 3756, area: questArea{x1: 658, y1: 3728, x2: 703, y2: 3762}},
	{flag: 5, minLevel: 320, maxLevel: 350, x: 1322, y: 4041, area: questArea{x1: 1312, y1: 4027, x2: 1348, y2: 4055}},
}

// The Quest 256 tickets, one per chain step: the NPC of that step only opens its
// arena for the player carrying the matching item (_MSG_Quest.cpp:315/360/404/448/492).
// They are consecutive in ItemList.csv (:5703-5711), which is what lets
// quest256StepForTicket map a right-clicked ticket back to its step.
const (
	itemVelaDoCoveiro        int16 = 4038 // "Vela_do_Coveiro"
	itemColheitaDoJardineiro int16 = 4039 // "Colheita_do_Jardineiro"
	itemCuraDoBatedor        int16 = 4040 // "Cura_do_Batedor"
	itemManaDoBatedor        int16 = 4041 // "Mana_do_Batedor"
	itemEmblemaDoGuarda      int16 = 4042 // "Emblema_do_Guarda"
)

// quest256NPC handles the item hand-in performed by the five legacy Quest 256
// NPC cases (_MSG_Quest.cpp:293/338/382/426/470). Keeping the step and ticket
// explicit avoids accidentally enabling unfinished quest NPC routes.
func (d *Dispatcher) quest256NPC(w *world.World, s *world.Session, e *world.Entity, step quest256Step, ticket int16) {
	// Legacy answers each rejection with SendSay on the NPC; this fork uses the
	// same NoticeReqNotMet message box as the other quest NPCs (perzenExchange,
	// capaverdeTeleport, molarGargula, useQuest256Ticket).
	if e.ClassMaster != classMasterMortal && e.ClassMaster != classMasterArch {
		d.notify(w, s, NoticeReqNotMet) // _NN_Level_Limit2
		return
	}
	if e.Level < step.minLevel || e.Level >= step.maxLevel {
		d.notify(w, s, NoticeReqNotMet) // _NN_Level_limit
		return
	}

	slot := -1
	for i := 0; i < activeCarryLimit(e); i++ {
		if e.Carry[i].Index == ticket {
			slot = i
			break
		}
	}
	if slot < 0 {
		d.notify(w, s, NoticeReqNotMet) // _SN_BRINGITEM
		return
	}

	// BASE_ClearItem clears the whole legacy slot (_MSG_Quest.cpp:316); Quest 256
	// tickets are not a stack consumption path (issue #259) even if a malformed
	// item carries EF_AMOUNT.
	e.Carry[slot] = world.Item{}
	d.sendSlot(w, s, world.ItemPlaceCarry, slot, e.Carry[slot])
	d.teleportQuest256Step(w, s, e, step)
	d.log.Info("quest256 NPC teleport", "conn", s.Conn, "item", ticket, "level", e.Level, "quest_flag", step.flag)
}

var masterGriffTravelDelay = 9500 * time.Millisecond

type masterGriffDestination struct {
	name string
	x, y int16
}

var masterGriffDestinations = []masterGriffDestination{
	{name: "Defensor de Almas", x: 2372, y: 2099},
	{name: "Jardim dos Deuses", x: 2220, y: 1714},
	{name: "Calabouco", x: 2365, y: 2279},
	{name: "Submundo", x: 1826, y: 1771},
}

// mestreGrifo handles the Mestre_Grifo NPC (Merchant 23) shipped in NPCGener.txt
// at Armia. This server-content shortcut sends the player to the Quest 256 arena
// matching their level and must set CMob.QuestFlag first; otherwise the legacy
// area guard recalls the player as an intruder.
func (d *Dispatcher) mestreGrifo(w *world.World, s *world.Session, e, npc *world.Entity) {
	step, ok := quest256StepForLevel(e.Level)
	if !ok {
		d.log.Debug("mestre grifo: level outside quest range", "conn", s.Conn, "npc", npc.ID, "level", e.Level)
		return
	}
	d.teleportQuest256Step(w, s, e, step)
	d.log.Info("mestre grifo teleport", "conn", s.Conn, "npc", npc.ID, "level", e.Level, "quest_flag", step.flag)
}

// masterGriff handles _MSG_MasterGriff (0x0AD9), the packet the 7662 client sends
// for the Mestre_Grifo warp UI. Real client logs show this opcode instead of
// _MSG_Quest. The client plays a travel animation after sending it, so the final
// DoTeleport is delayed a little; doing it immediately cuts the animation short.
func (d *Dispatcher) masterGriff(w *world.World, s *world.Session, _ protocol.Header, payload []byte) {
	e := w.Entity(s.Conn)
	if e == nil || e.HP <= 0 || s.Mode != world.UserPlay {
		return
	}
	warpID, ty, ok := protocol.StandardParm2(payload) // MSG_MasterGriff: int WarpID; int Ty
	if !ok {
		return
	}
	dest, ok := masterGriffDestinationForWarpID(warpID)
	if !ok {
		d.log.Debug("master griff: no destination", "conn", s.Conn, "level", e.Level, "warp_id", warpID, "ty", ty)
		return
	}
	d.log.Info("master griff travel started", "conn", s.Conn, "level", e.Level, "warp_id", warpID, "ty", ty, "dest", dest.name, "x", dest.x, "y", dest.y)
	w.Go(s, func() func(*world.World, *world.Session) {
		time.Sleep(masterGriffTravelDelay)
		return func(w *world.World, s *world.Session) {
			e := w.Entity(s.Conn)
			if e == nil || e.HP <= 0 || s.Mode != world.UserPlay {
				return
			}
			d.doTeleport(w, s, dest.x, dest.y)
			d.log.Info("master griff teleport", "conn", s.Conn, "level", e.Level, "warp_id", warpID, "ty", ty, "dest", dest.name, "x", dest.x, "y", dest.y)
		}
	})
}

func (d *Dispatcher) teleportQuest256Step(w *world.World, s *world.Session, e *world.Entity, step quest256Step) {
	e.QuestFlag = step.flag
	d.doTeleport(w, s, step.x+int16(w.Rand().Intn(5)-3), step.y+int16(w.Rand().Intn(5)-3))
}

func quest256StepForLevel(level int32) (quest256Step, bool) {
	for _, step := range quest256Steps {
		if level >= step.minLevel && level < step.maxLevel {
			return step, true
		}
	}
	return quest256Step{}, false
}

func masterGriffDestinationForWarpID(warpID int32) (masterGriffDestination, bool) {
	switch {
	case warpID == 0:
		return masterGriffDestinations[0], true
	case warpID >= 1 && int(warpID) <= len(masterGriffDestinations):
		return masterGriffDestinations[warpID-1], true
	default:
		return masterGriffDestination{}, false
	}
}

// perzenExchange implements the Perzen NPCs (_MSG_Quest.cpp PERZEN): if the player
// carries the item the NPC requires (npc.Carry[0]), consume it and hand back the
// reward (npc.Carry[1], a mount) in the same slot. The trade is fully data-driven
// by the NPC's own inventory, so the same code serves every Perzen variant.
func (d *Dispatcher) perzenExchange(w *world.World, s *world.Session, npc *world.Entity) {
	e := w.Entity(s.Conn)
	input := npc.Carry[0].Index
	reward := npc.Carry[1]
	if e == nil || input == 0 || reward.Index == 0 {
		return
	}
	slot := -1
	for i := 0; i < activeCarryLimit(e); i++ {
		if e.Carry[i].Index == input {
			slot = i
			break
		}
	}
	if slot < 0 {
		// The NPC names the item it wants: sprintf(_SN_BRINGITEM,
		// g_pItemList[npc.Carry[0]].Name) + SendSay(npcIndex)
		// (Source/Code/TMSrv/_MSG_Quest.cpp:2411-2416), i.e. a MessageChat with the
		// NPC as speaker. Sent only to the asker, like the other quest-NPC replies.
		d.sendNPCChatText(w, s, npc.ID, fmt.Sprintf(msgRuneQuestBring, d.itemNames[int(input)]))
		d.log.Info("perzen: player lacks input item", "conn", s.Conn, "want", input)
		return
	}
	// Consume the input and grant the reward mount with a 30-day expiry
	// (BASE_SetItemDate(30); the reward items are the "X(30dias)" mounts). The expiry
	// is enforced server-side on load (dropExpired), on move and by the 120 s sweep
	// (item_expiry.go). The legacy date effects are not written here: mount effects
	// carry mount state, so only ExpiresAt marks the deadline.
	e.Carry[slot] = world.Item{
		Index:     reward.Index,
		ExpiresAt: time.Now().Add(mountExpiryDays * 24 * time.Hour).Unix(),
	}
	w.Send(s, protocol.MsgSendItem, protocol.EncodeSendItemBody(protocol.ItemPlaceCarry, slot, itemToSel(e.Carry[slot])))
	d.log.Info("perzen exchange", "conn", s.Conn, "npc", npc.ID, "input", input, "reward", reward.Index)
}

// capsuleInfo handles _MSG_CapsuleInfo (0x02CD): a pure relay to the dbServer.
//
// UNVERIFIED: becomes a dbServer cash/capsule RPC (Phase 6).
func (d *Dispatcher) capsuleInfo(_ *world.World, s *world.Session, _ protocol.Header, _ []byte) {
	d.log.Debug("CapsuleInfo relay (DB cash RPC pending)", "conn", s.Conn)
}

// putoutSeal handles _MSG_PutoutSeal (0x03CC).
//
// UNVERIFIED: seal semantics not documented — stub.
func (d *Dispatcher) putoutSeal(_ *world.World, s *world.Session, _ protocol.Header, _ []byte) {
	d.log.Debug("PutoutSeal not yet implemented (UNVERIFIED)", "conn", s.Conn)
}

package handler

import (
	"fmt"

	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/protocol"
	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/refine"
	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/world"
)

// GOLD_DRAGON (_MSG_Quest.cpp:1471-1624, issue #459): o Dragão Dourado de Armia
// (Dragao_Dourado, 2068,2068). O legado o roteia pelo byte MOB.Merchant 4 do
// template (_MSG_Quest.cpp:112-113) e o caso tem três ramos, nesta ordem:
// a montagem do Mapa do Tesouro (CombineTreasureMap, Server.cpp:9337-9435), a
// troca pela tabela g_pTreasure e o encanto da arma com os 7 cristais.
const (
	goldDragonMerchant = 4

	// Peças do Mapa do Tesouro 788..793 e o que sobra de uma peça avulsa.
	treasureMapFirst    = 788
	treasureMapLast     = 793
	treasureMapLeftover = 485

	// Cristais 421..427 (um de cada) e a arma no Equip[6].
	goldDragonCrystalFirst = 421
	goldDragonCrystals     = 7
	goldDragonWeaponSlot   = 6

	// SendEmotion(conn, 23 | 15, 0) antes do encanto (_MSG_Quest.cpp:1578-1582).
	goldDragonMotionMortal = 23
	goldDragonMotionOther  = 15

	goldDragonAffectSkill = 44  // SetAffect(conn, 44, 200, 200)
	goldDragonAffectTime  = 200 // tempo e nível do SetAffect

	// treasureRoll é o rand() % 1000 sorteado contra Rate[0..4].
	treasureRoll = 1000
)

// treasureMapOffsets são as posições das seis peças contadas a partir da primeira
// (788 em i, 789 em i+1, 790 em i+9, ... 793 em i+19; Server.cpp:9341-9371).
var treasureMapOffsets = [6]int{0, 1, 9, 10, 18, 19}

// Linhas do Language.txt, nos bytes Windows-1252 da tabela.
const (
	msgGather7Crystals      = "Consiga 7 cristais, da\xed fale comigo."                  // _NN_Gather_7_Clistals (62)
	msgEquipWeaponToEnchant = "Traga uma arma para ser aben\xe7oada."                    // _NN_Equip_Weapon_To_Enchant (63)
	msgOnlyNormalWeapons    = "Somente armas comuns podem ser aben\xe7oadas."            // _NN_Only_Nomal_Weapons (64)
	msgNowIWillEnchant      = "Seu equipamento %s ser\xe1 aprimorado com os 7 cristais." // _SN_Now_I_Will_Enchant_Your (65)
	msgIWillEnchantWeapon   = "Aprimorarei sua arma %s."                                 // _SN_I_Wwill_Enchant_Your_Weapon (61)
	msgNextChance           = "Tente mais tarde."                                        // _NN_Next_Chance (200)
	msgGoldCongratulations  = "Parab\xe9ns!"                                             // _NN_Congratulations (201)
	msgTreasureMapComplete  = "Mapa do tesouro est\xe1 conclu\xeddo."                    // _NN_Treasure_Map (267)
)

// treasureEntry é STRUCT_TREASURE (Basedef.h:779): o item-fonte, até cinco
// prêmios e o limiar de cada um no rand() % 1000.
type treasureEntry struct {
	Source int16
	Target [5]world.Item
	Rate   [5]int16
}

func isGoldDragonNPC(npc *world.Entity) bool {
	return npc != nil && len(npc.Template) > 17 && npc.Template[17] == goldDragonMerchant
}

// goldDragon é o caso GOLD_DRAGON. O legado não lê o confirm.
func (d *Dispatcher) goldDragon(w *world.World, s *world.Session, e, npc *world.Entity) {
	if d.combineTreasureMap(w, s, e) {
		return
	}
	if d.goldDragonTreasure(w, s, e, npc) {
		return
	}
	d.goldDragonEnchant(w, s, e, npc)
}

// combineTreasureMap é CombineTreasureMap (Server.cpp:9337-9435). Varre os 64
// slots (MAX_CARRY, não o MaxCarry da bolsa) atrás das seis peças na grade;
// achando, consome-as e avisa _NN_Treasure_Map. Senão, cada peça avulsa vira
// o item 485 e o jogador ganha _NN_Congratulations.
func (d *Dispatcher) combineTreasureMap(w *world.World, s *world.Session, e *world.Entity) bool {
	for i := 0; i < world.MaxCarry; i++ {
		if !treasureMapAt(e, i) {
			continue
		}
		// O legado ainda manda um MSG_MessageDBRecord "ETC treasure_map" ao
		// DBServer (:9373-9384): é só registro, sem estado; aqui vira log.
		for _, off := range treasureMapOffsets {
			// O legado zera só o sIndex; zerar o item inteiro não muda o que o
			// cliente vê (sIndex 0 é slot vazio) e não deixa efeito órfão salvo.
			e.Carry[i+off] = world.Item{}
			d.sendSlot(w, s, world.ItemPlaceCarry, i+off, e.Carry[i+off])
		}
		d.sendClientMessage(w, s, msgTreasureMapComplete)
		d.log.Info("treasure map combined", "conn", s.Conn, "name", e.Name)
		return true
	}

	count := 0
	for i := 0; i < world.MaxCarry; i++ {
		if idx := e.Carry[i].Index; idx >= treasureMapFirst && idx <= treasureMapLast {
			// Só o sIndex muda (:9423): os efeitos da peça ficam no 485.
			e.Carry[i].Index = treasureMapLeftover
			d.sendSlot(w, s, world.ItemPlaceCarry, i, e.Carry[i])
			count++
		}
	}
	if count == 0 {
		return false
	}
	d.sendClientMessage(w, s, msgGoldCongratulations)
	return true
}

// treasureMapAt diz se as seis peças 788..793 estão na grade a partir de i.
func treasureMapAt(e *world.Entity, i int) bool {
	for k, off := range treasureMapOffsets {
		if i+off >= world.MaxCarry || e.Carry[i+off].Index != int16(treasureMapFirst+k) {
			return false
		}
	}
	return true
}

// goldDragonTreasure é a troca pela tabela g_pTreasure (_MSG_Quest.cpp:1479-1546):
// a primeira entrada com Source cujo item está na bolsa consome esse item e
// sorteia o prêmio. A tabela vem toda zerada do gameconfig.txt ("Treasure
// Settings", Server.cpp:1378-1410) e o legado só a preenche pelos comandos de
// GM +trsource/+trtarget/+trrate (imple.cpp:857-918), que o port não tem: com
// d.treasures zerado nenhuma entrada casa e o clique segue para o encanto,
// exatamente como no legado de referência. Nenhuma tabela é inventada.
func (d *Dispatcher) goldDragonTreasure(w *world.World, s *world.Session, e, npc *world.Entity) bool {
	limit := activeCarryLimit(e)
	for i := range d.treasures {
		tr := &d.treasures[i]
		if tr.Source == 0 {
			continue
		}
		x := 0
		for ; x < limit; x++ {
			if e.Carry[x].Index == tr.Source {
				break
			}
		}
		if x == limit {
			continue
		}

		d.log.Info("gold dragon treasure source", "conn", s.Conn, "name", e.Name, "slot", x, "item", e.Carry[x].Index)
		e.Carry[x] = world.Item{}
		d.sendSlot(w, s, world.ItemPlaceCarry, x, e.Carry[x])

		item := d.treasurePrize(tr, x, w.Rand().Intn(treasureRoll))
		if item.Index == 0 {
			d.sendNPCChatText(w, s, npc.ID, msgNextChance)
			return true
		}
		d.log.Info("gold dragon treasure prize", "conn", s.Conn, "name", e.Name, "item", item.Index)
		d.newbiePutItem(w, s, e, item)
		d.sendNPCChatText(w, s, npc.ID, msgGoldCongratulations)
		return true
	}
	return false
}

// treasurePrize escolhe o prêmio de tr para o sorteio roll (rand() % 1000).
// Quirk de paridade: o 2º limiar lê g_pTreasure[x].Rate[1], com x o slot da
// bolsa onde estava a fonte, e não o índice da entrada (_MSG_Quest.cpp:1516);
// o prêmio continua vindo de tr. Para x >= 8 o legado lê além do fim de
// g_pTreasure[8] (Server.cpp:580); UNVERIFIED: o que está depois no .data do
// MSVC — aqui esse limiar vale 0, ou seja, o 2º prêmio nunca sai.
func (d *Dispatcher) treasurePrize(tr *treasureEntry, slot, roll int) world.Item {
	rate1 := 0
	if slot < len(d.treasures) {
		rate1 = int(d.treasures[slot].Rate[1])
	}
	switch {
	case roll < int(tr.Rate[0]):
		return tr.Target[0]
	case roll < rate1:
		return tr.Target[1]
	case roll < int(tr.Rate[2]):
		return tr.Target[2]
	case roll < int(tr.Rate[3]):
		return tr.Target[3]
	case roll < int(tr.Rate[4]):
		return tr.Target[4]
	}
	return world.Item{}
}

// goldDragonEnchant é o encanto com os 7 cristais (_MSG_Quest.cpp:1548-1623):
// com um de cada cristal 421..427 e uma arma sem refino no Equip[6], zera os
// três efeitos da arma e os sorteia de novo com SetItemBonus no nível
// 25*NumCristal/10 + ReqLvl pelo caminho de quest (a3 = 1).
func (d *Dispatcher) goldDragonEnchant(w *world.World, s *world.Session, e, npc *world.Entity) {
	crystals, refusal := goldDragonEnchantCheck(e)
	if refusal != "" {
		d.sendNPCChatText(w, s, npc.ID, refusal)
		return
	}
	weapon := &e.Equip[goldDragonWeaponSlot]
	if int(weapon.Index) < 0 || int(weapon.Index) >= maxItemList {
		return
	}
	numCrystals := len(crystals)

	motion := uint16(goldDragonMotionOther)
	if e.Equip[0].Index/10 == 0 {
		motion = goldDragonMotionMortal
	}
	body := protocol.EncodeMotion(motion, 0)
	w.Send(s, protocol.MsgMotion, body)
	w.BroadcastInView(s.Conn, protocol.MsgMotion, body)

	before := weapon.Effects
	weapon.Effects = [3]world.Effect{}
	// numCrystals é sempre 7 aqui, então o nível é ReqLvl + 17. DropBonus:
	// UNVERIFIED — o port ainda não tem o CMob.DropBonus (ver mobkilled.go);
	// 0 só pesa quando o 2º efeito sairia 0, que o caminho de quest já sobe a 1.
	level := numCrystals*25/10 + int(d.itemReqs[int(weapon.Index)].Lvl)
	refine.ItemBonus(weapon, level, true, 0, d.bonusItem(weapon.Index), w.Rand().Rand)

	for _, slot := range crystals {
		e.Carry[slot] = world.Item{}
	}
	d.sendCarry(w, s, e)
	// O legado manda o formato cru, sem sprintf: o cliente recebe o "%s".
	d.sendClientMessage(w, s, msgIWillEnchantWeapon)
	d.sendSlot(w, s, world.ItemPlaceEquip, goldDragonWeaponSlot, *weapon)
	d.sendNPCChatText(w, s, npc.ID, fmt.Sprintf(msgNowIWillEnchant, e.Name))

	d.questAffect(e, goldDragonAffectSkill, goldDragonAffectTime, goldDragonAffectTime)
	d.refreshScore(e)
	d.sendScore(w, s, e)
	d.sendAffect(w, s, e)

	d.log.Info("gold dragon crystal enchant", "conn", s.Conn, "name", e.Name, "crystals", numCrystals,
		"item", weapon.Index, "from", before, "to", weapon.Effects)
}

// goldDragonEnchantCheck acha um cristal de cada (o primeiro slot de cada
// índice, :1551-1560) e aplica as recusas na ordem do legado: faltando
// cristal, _NN_Gather_7_Clistals; sem arma, _NN_Equip_Weapon_To_Enchant; arma
// refinada, _NN_Only_Nomal_Weapons. Recusa vazia = pode encantar.
func goldDragonEnchantCheck(e *world.Entity) ([goldDragonCrystals]int, string) {
	var crystals [goldDragonCrystals]int
	for i := range crystals {
		crystals[i] = -1
	}
	found := 0
	for i := 0; i < activeCarryLimit(e); i++ {
		k := int(e.Carry[i].Index) - goldDragonCrystalFirst
		if k >= 0 && k < goldDragonCrystals && crystals[k] == -1 {
			crystals[k] = i
			found++
		}
	}
	switch weapon := e.Equip[goldDragonWeaponSlot]; {
	case found < goldDragonCrystals:
		return crystals, msgGather7Crystals
	case weapon.Index == 0:
		return crystals, msgEquipWeaponToEnchant
	case itemSanc(weapon) > 0:
		return crystals, msgOnlyNormalWeapons
	}
	return crystals, ""
}

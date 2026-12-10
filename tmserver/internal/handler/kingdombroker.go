package handler

import (
	"fmt"
	"time"

	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/protocol"
	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/world"
)

// NPC do Reino (KINGDOM, _MSG_Quest.cpp:1128-1244, issue #463): por 16 safiras
// troca a capa de reino pela neutra, tirando o jogador do reino. O legado roteia
// pelo byte MOB.Merchant do template (offset 17) = 26 (_MSG_Quest.cpp:136); os
// templates são Kingdom_Broker e KingdomBrocker.
const (
	kingdomBrokerMerchant = 26
	kingdomExitCost       = 16 // Saphire = 16 (_MSG_Quest.cpp:1160)
)

// Textos do Language.txt, nos bytes Windows-1252 da tabela. Todos saem por
// SendClientMessage no legado, inclusive as bênçãos (o Rei usa SendSay).
const (
	kingdomExitWeekend      = "N\xe3o \xe9 possivel utilizar domingo."                      // _NN_NotEquip_Saturday (390)
	kingdomExitLeaving      = "Voc\xea ser\xe1 removido deste reino se trouxer 16 safiras." // _NN_Leaving_kingdom (199)
	kingdomExitNeedSapphire = "Voc\xea precisa de %d safira(as)."                           // _DN_Need_D_Sapphire (177)
)

// kingdomExitCape é a troca da capa de reino pela neutra
// (_MSG_Quest.cpp:1196-1209). Qualquer outra capa fica como está — o legado
// cobra mesmo assim.
var kingdomExitCape = map[int16]int16{
	543: 549, 544: 549,
	545: 548, 546: 548,
	3191: 3193, 3192: 3193,
	3194: 3196, 3195: 3196,
	3197: 3199, 3198: 3199,
}

func isKingdomBrokerNPC(npc *world.Entity) bool {
	return npc != nil && len(npc.Template) > 17 && npc.Template[17] == kingdomBrokerMerchant
}

// mantleClan é o trecho do GetCurrentScore que recalcula MOB.Clan pelo rosto e
// pela capa (Basedef.cpp:3211-3247): rosto de classe (Equip[0]/10 < 4) zera os
// Clans de reino 7/8/9 e a capa de reino os devolve, salvo para o Clan 4
// (invocação). O Go não roda essa derivação a cada passe de score, então o
// portão do NPC e a troca da capa a aplicam aqui.
func mantleClan(clan uint8, face, mantle int16) uint8 {
	if face/10 < 4 && (clan == clanHekalotia || clan == clanAkelonia || clan == 9) {
		clan = 0
	}
	if clan == summonClan {
		return clan
	}
	return kingClanFromCape(clan, mantle)
}

// kingdomBroker porta o KINGDOM na ordem do legado: fim de semana, Clan, aviso
// com confirm 0, contagem e consumo das safiras, troca da capa, bênção, e o
// SetClan para a vizinhança.
func (d *Dispatcher) kingdomBroker(w *world.World, s *world.Session, e *world.Entity, confirm int) {
	// localtime: sábado ou domingo recusa, com o texto que só fala em domingo
	// (_MSG_Quest.cpp:1137-1142). Lê o relógio de jogo para o /gm day valer.
	if wd := d.gameNow().Weekday(); wd == time.Saturday || wd == time.Sunday {
		d.sendClientMessage(w, s, kingdomExitWeekend)
		return
	}
	clan := mantleClan(e.Clan, e.Equip[0].Index, e.Equip[capeEquipSlot].Index)
	// Quem não é de reino recebe a bênção como recusa; dentro do if o Clan
	// nunca é 7, então é sempre a Bless2 (_MSG_Quest.cpp:1144-1152).
	if clan != clanHekalotia && clan != clanAkelonia {
		d.sendClientMessage(w, s, msgKingBless2)
		return
	}
	if confirm == 0 {
		d.sendClientMessage(w, s, kingdomExitLeaving)
		return
	}
	if sapphireValue(e) < kingdomExitCost {
		d.sendClientMessage(w, s, fmt.Sprintf(kingdomExitNeedSapphire, kingdomExitCost))
		return
	}
	// Mesmo laço do Rei: ordem da bolsa, o 4131 some inteiro sem troco, e cada
	// slot é enviado ao ser apagado (_MSG_Quest.cpp:1176-1193).
	for _, slot := range paySapphires(e, kingdomExitCost) {
		d.sendSlot(w, s, world.ItemPlaceCarry, slot, e.Carry[slot])
	}
	if neutral, ok := kingdomExitCape[e.Equip[capeEquipSlot].Index]; ok {
		e.Equip[capeEquipSlot].Index = neutral
	}
	// A bênção usa o Clan lido antes da troca (_MSG_Quest.cpp:1211-1214).
	d.sendClientMessage(w, s, kingBlessing(clan))
	d.sendSlot(w, s, world.ItemPlaceEquip, capeEquipSlot, e.Equip[capeEquipSlot])

	// GetCurrentScore (:1218) é o que tira o jogador do reino: o legado não
	// grava o Clan, a capa neutra deixa de derivá-lo.
	e.Clan = mantleClan(e.Clan, e.Equip[0].Index, e.Equip[capeEquipSlot].Index)
	d.refreshScore(e)
	// _MSG_SetClan por GridMulticast, incluindo o próprio jogador (:1220-1231).
	body := protocol.EncodeStandardParm(int32(e.Clan))
	h := protocol.Header{Type: protocol.MsgSetClan, ID: uint16(s.Conn)}
	w.ForEachInViewAt(e.X, e.Y, -1, func(vs *world.Session, _ *world.Entity) {
		w.SendTo(vs, h, body)
	})
	d.sendEquipVisual(w, s, e) // SendEquip(conn, conn) (:1233)
	w.SaveCharacterThen(s, func(*world.World, *world.Session) {})
	d.log.Info("etc,remove mantle", "conn", s.Conn, "name", e.Name, "clan", e.Clan)
}

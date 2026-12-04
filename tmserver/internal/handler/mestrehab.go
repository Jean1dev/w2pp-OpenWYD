package handler

import (
	"fmt"

	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/level"
	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/world"
)

// Mestre Haby (MESTREHAB, _MSG_Quest.cpp:142-143,1745-1893) redistributes up to
// 100 points of each attribute back into ScoreBonus. The legacy routes it by
// the template's MOB.Merchant byte (offset 17) = 31 (issue #433).
const (
	mestreHabMerchant = 31

	// statSapphire is gameconfig.txt `statsapphire 30` (Server.cpp:623).
	statSapphire = 30
	// mestreHabResetPoints caps the points taken back from each attribute.
	mestreHabResetPoints = 100

	itemSapphire        int16 = 697
	itemSapphire10      int16 = 4131 // counts as 10 sapphires
	itemRetornoHab      int16 = 3336 // Retorno_da_Habilidade: replaces the sapphires
	mestreHabAffect           = 44   // SetAffect(conn, 44, 20, 20)
	mestreHabAffectTime       = 20
)

// Language.txt 189/202/203 (Windows-1252 bytes).
const (
	wantStatInit     = "100 pontos de atributos ser\xe3o redistribu\xeddos se trouxer %d safiras." // _DN_Want_Stat_Init (203)
	needSapphire     = "Voc\xea precisa de %d safiras."                                            // _DN_Need_D_Sapphire2 (189)
	statsInitialized = "Pontos de atributos foram redistribu\xeddos."                              // _NN_Stat_Initialized (202)
)

func isMestreHabNPC(npc *world.Entity) bool {
	return npc != nil && len(npc.Template) > 17 && npc.Template[17] == mestreHabMerchant
}

// mestreHab ports the MESTREHAB case. confirm 0 only quotes the price. The
// cost is statSapphire sapphires, or one Retorno da Habilidade instead; no
// armor may be equipped (Equip[1..7]).
func (d *Dispatcher) mestreHab(w *world.World, s *world.Session, e, npc *world.Entity, confirm int32) {
	if confirm == 0 {
		d.sendNPCChatText(w, s, npc.ID, fmt.Sprintf(wantStatInit, statSapphire))
		return
	}
	for i := 1; i < 8; i++ {
		if !e.Equip[i].Empty() {
			d.sendNPCChatText(w, s, npc.ID, cantWithArmor)
			return
		}
	}
	limit := activeCarryLimit(e)
	sapphires, retorno := 0, -1
	for i := 0; i < limit; i++ {
		// The legacy counts slots, not stack amounts, and clears whole slots below.
		switch e.Carry[i].Index {
		case itemSapphire:
			sapphires++
		case itemSapphire10:
			sapphires += 10
		case itemRetornoHab:
			if retorno < 0 {
				retorno = i
			}
		}
	}
	if sapphires < statSapphire && retorno < 0 {
		d.sendNPCChatText(w, s, npc.ID, fmt.Sprintf(needSapphire, statSapphire))
		return
	}
	cls := int(e.Class)
	if retorno >= 0 {
		e.Carry[retorno] = world.Item{}
		d.sendSlot(w, s, world.ItemPlaceCarry, retorno, e.Carry[retorno])
	} else {
		sapphires = min(sapphires, statSapphire)
		for i := 0; i < limit && sapphires > 0; i++ {
			switch {
			case e.Carry[i].Index == itemSapphire:
				sapphires--
			case e.Carry[i].Index == itemSapphire10 && sapphires >= 10:
				sapphires -= 10
			default:
				continue
			}
			e.Carry[i] = world.Item{}
			d.sendSlot(w, s, world.ItemPlaceCarry, i, e.Carry[i])
		}
	}
	// DiretoReset: the payment is already taken when the class check fails.
	if cls < 0 || cls > 3 {
		return
	}
	base := level.BaseStats(e.Class)
	for i, stat := range []*int16{&e.BaseStr, &e.BaseInt, &e.BaseDex, &e.BaseCon} {
		*stat -= int16(min(int32(*stat)-base[i], mestreHabResetPoints))
	}
	e.ScoreBonus = scoreBonusFor(e)
	e.BaseMaxHP, e.BaseMaxMP = baseHpMp(e.ClassMaster, e.Class, e.BaseCon, e.BaseInt, e.Level)
	d.questAffect(e, mestreHabAffect, mestreHabAffectTime, mestreHabAffectTime)
	d.refreshScore(e)
	d.sendScore(w, s, e)
	d.sendEtc(w, s, e)
	d.sendAffect(w, s, e)
	d.sendClientMessage(w, s, statsInitialized)
	d.log.Info("mestre hab reset", "conn", s.Conn, "name", e.Name, "retorno", retorno >= 0)
}

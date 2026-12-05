package handler

import "github.com/jeanluca/w2pp-openwyd/tmserver/internal/world"

// Governo/Deus (GODGOVERNMENT, _MSG_Quest.cpp:2566-2597, issue #460): troca 100
// abates da sequência (CurKill) por 20 pontos de PK, com teto 150. O legado
// roteia pelo byte MOB.Merchant do template (offset 17) = 68 (GodGovernment).
const (
	godGovernmentMerchant = 68

	godGovernmentKillCost = 100 // CurKill gasto por troca
	godGovernmentPKGain   = 20  // PKPoint ganho por troca
	godGovernmentPKMax    = 150 // teto do SetPKPoint (GetFunc.cpp:2279-2280)
)

const moreKillPoint = "Faltam pontos de PvP (Kills)." // _NN_MOREKILLPOINT (499)

func isGodGovernmentNPC(npc *world.Entity) bool {
	return npc != nil && len(npc.Template) > 17 && npc.Template[17] == godGovernmentMerchant
}

// godGovernmentExchange devolve o PKPoint e o CurKill depois de uma troca, ou
// ok=false com menos de 100 abates. Só uma troca por clique, mesmo com 200
// abates (o teto do SetCurKill).
func godGovernmentExchange(curKill, pkPoint uint8) (newKill, newPK uint8, ok bool) {
	if curKill < godGovernmentKillCost {
		return curKill, pkPoint, false
	}
	pk := min(int(pkPoint)+godGovernmentPKGain, godGovernmentPKMax)
	return curKill - godGovernmentKillCost, uint8(pk), true
}

// godGovernment porta o GODGOVERNMENT: sem 100 abates o NPC fala
// _NN_MOREKILLPOINT; com os 100, a troca, o CreateMob reenviado para quem vê o
// jogador (o nick muda de cor pelo MobName[12]) e o SendEmotion(conn, 14, 3).
// O legado não checa confirm nem distância.
func (d *Dispatcher) godGovernment(w *world.World, s *world.Session, e, npc *world.Entity) {
	kill, pk, ok := godGovernmentExchange(e.CurKill, e.PKPoint)
	if !ok {
		d.sendNPCChatText(w, s, npc.ID, moreKillPoint)
		return
	}
	e.CurKill, e.PKPoint = kill, pk
	d.log.Info("resetpk", "conn", s.Conn, "name", e.Name, "curpk", pk, "curkill", kill)
	// GridMulticast(TargetX, TargetY, CreateMob, 0) inclui o próprio jogador.
	d.refreshGuildTag(w, s.Conn)
	d.playUnlockEmote(w, s)
}

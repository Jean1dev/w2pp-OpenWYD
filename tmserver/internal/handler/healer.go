package handler

import "github.com/jeanluca/w2pp-openwyd/tmserver/internal/world"

// Curandeiro (CURANDEIRO, _MSG_Quest.cpp:2717-2748, issue #461): enche HP e MP de
// graça, só em Armia. O legado roteia pelo byte MOB.Merchant do template
// (offset 17) = 200; o CurrentScore.Merchant do Curandeiro é 13, o mesmo do
// Shaman, por isso a rota tem de vir antes de qualquer checagem do Merchant 13
// (circle.go).
const (
	healerMerchant = 200

	healerVillage = 0 // Armia (BASE_GetVillage)

	// Limites da checagem de distância do legado (ver healerTooFar).
	healerMinX     = 2116
	healerMaxX     = 2136
	healerMinY     = 2123
	healerFallback = 2100
)

// Textos do legado: _NN_OnlyVillage vem do Language.txt; os outros dois estão
// escritos direto no _MSG_Quest.cpp.
const (
	onlyVillage  = "Apenas na cidade."           // _NN_OnlyVillage (172)
	healerTooFar = "Aproxime-se"                 // _MSG_Quest.cpp:2733
	healerHealed = "HP e MP cheios com Sucesso!" // _MSG_Quest.cpp:2745
)

func isHealerNPC(npc *world.Entity) bool {
	return npc != nil && len(npc.Template) > 17 && npc.Template[17] == healerMerchant
}

// healerOutOfReach é a checagem de distância do legado, com o defeito mantido:
// (X < 2116 && X < 2136) || (Y < 2123 && X < 2100). O segundo termo já está
// coberto pelo primeiro e o X < 2136 é redundante, então na prática basta
// X < 2116 para recusar; o Y nunca decide.
func healerOutOfReach(x, y int16) bool {
	return (x < healerMinX && x < healerMaxX) || (y < healerMinY && x < healerFallback)
}

// healer porta o CURANDEIRO. Fora de Armia: _NN_OnlyVillage; longe:
// "Aproxime-se"; senão HP = MaxHp e MP = MaxMp, sem cobrar, com um SendScore
// depois de cada um como no legado.
func (d *Dispatcher) healer(w *world.World, s *world.Session, e *world.Entity) {
	if world.Village(e.X, e.Y) != healerVillage {
		d.sendClientMessage(w, s, onlyVillage)
		return
	}
	if healerOutOfReach(e.X, e.Y) {
		d.sendClientMessage(w, s, healerTooFar)
		return
	}
	e.HP = effectiveMaxHP(e)
	d.refreshScore(e)
	setReqHp(s, e) // o pedido de HP não pode ficar abaixo do HP novo
	d.sendScore(w, s, e)

	e.MP = effectiveMaxMP(e)
	d.refreshScore(e)
	setReqMp(s, e)
	d.sendScore(w, s, e)

	d.sendClientMessage(w, s, healerHealed)
}

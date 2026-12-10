package handler

import (
	"fmt"

	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/world"
)

// GUARDA_REAL_EVT1 (_MSG_Quest.cpp:2664-2716, issues #462 e #323): o NPC de
// evento troca a Bolsa da Sorte por um Baú de Runas. O legado roteia
// MOB.Merchant 100 + EF_GRADE0 30 (_MSG_Quest.cpp:88-89); no conteúdo isso são
// os templates Guarda_da_Sorte e Egroj, ambos no NPCGener.txt. A 4104 só é
// consumida aqui em todo o Source/, então este é o "evento de teste" do #323.
const (
	guardaRealMerchant = 100
	guardaRealGrade    = 30

	itemBolsaDaSorte = 4104 // ItemList.csv:5755 "Bolsa_da_Sorte"
	itemBauDeRunas   = 4007 // ItemList.csv:5641 "Baú_de_Runas"
)

// Language.txt lines and g_pItemList names, in the table's Windows-1252 bytes.
const (
	msgItemArrived   = "!Chegou o item %s"              // _SN_Item_Arrived (478)
	msgBringItem     = "Voc\xea deve trazer o item %s." // _SN_BRINGITEM (519)
	nameBolsaDaSorte = "Bolsa_da_Sorte"
	nameBauDeRunas   = "Ba\xfa_de_Runas"
)

// Quantidade (EF_AMOUNT) do baú: _rd < 66 dá 1; o resto, 3.
const (
	guardaRealMinRoll = 66
	guardaRealLowQty  = 1
	guardaRealHighQty = 3
)

// isGuardaRealNPC lê o template como o legado (MOB.Merchant, byte 17, e
// EF_GRADE0): Entity.Merchant é o CurrentScore.Merchant, que não é o que o
// _MSG_Quest.cpp:31 consulta.
func isGuardaRealNPC(npc *world.Entity) bool {
	return npc != nil && npc.Grade == guardaRealGrade &&
		len(npc.Template) > 17 && npc.Template[17] == guardaRealMerchant
}

// guardaReal consome a primeira Bolsa da Sorte do Carry e entrega um Baú de
// Runas com quantidade (EF_AMOUNT) 1 ou 3. O legado não olha o confirm.
func (d *Dispatcher) guardaReal(w *world.World, s *world.Session, e *world.Entity, npc *world.Entity) {
	slot := -1
	for i := 0; i < activeCarryLimit(e); i++ {
		if e.Carry[i].Index == itemBolsaDaSorte {
			slot = i
			break
		}
	}
	if slot < 0 {
		d.sendNPCChatText(w, s, npc.ID, fmt.Sprintf(msgBringItem, nameBolsaDaSorte))
		return
	}
	// A bolsa sai antes do PutItem (_MSG_Quest.cpp:2680-2681), então o slot
	// liberado sempre cabe o baú: o "sem espaço" do PutItem nunca dispara aqui.
	e.Carry[slot] = world.Item{}
	d.sendSlot(w, s, world.ItemPlaceCarry, slot, e.Carry[slot])

	// Um único rand()%100 (_MSG_Quest.cpp:2686). O ramo `else if (_rd < 33)` da
	// quantidade 2 (:2694) é inalcançável — todo _rd < 33 já caiu no `< 66` —,
	// então a quantidade 2 nunca sai; o quirk é preservado por paridade.
	qty := uint8(guardaRealHighQty)
	if w.Rand().Intn(100) < guardaRealMinRoll {
		qty = guardaRealLowQty
	}
	d.newbiePutItem(w, s, e, world.Item{Index: itemBauDeRunas, Effects: [3]world.Effect{{Effect: efAmount, Value: qty}}})
	d.sendClientMessage(w, s, fmt.Sprintf(msgItemArrived, nameBauDeRunas))
	d.log.Info("guarda real exchange", "conn", s.Conn, "name", e.Name, "npc", npc.ID, "qty", qty)
}

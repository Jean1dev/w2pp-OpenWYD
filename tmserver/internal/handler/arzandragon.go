package handler

import "github.com/jeanluca/w2pp-openwyd/tmserver/internal/world"

// Dragão de Azran (ARZAN_DRAGON, _MSG_Quest.cpp:151-152,1398-1469, issue #458):
// troca 2.000.000 de gold e os cinco materiais de neve pelo Griupan (1726). O
// legado roteia pelo byte MOB.Merchant do template (offset 17) = 62; o NPC é o
// Dragao_de_Azran em Azran (2486,1687, NPCGener.txt:97623).
const (
	arzanDragonMerchant = 62

	arzanDragonCoin = 2000000

	// Os materiais são os índices consecutivos 1721..1725 (Bola de Neve, Galho,
	// Freixo de Feno, Chapéu, Cenoura): o legado indexa Materiais[sIndex-1721].
	arzanFirstMaterial = 1721

	arzanGriupan = 1726
	// Item.stEffect[0] = EF_SANC (43) com rand()%4 (_MSG_Quest.cpp:1458-1459).
	arzanGriupanSancRoll = 4
)

// arzanMaterialNeed é a quantidade exigida de cada material, em slots
// (_MSG_Quest.cpp:1419).
var arzanMaterialNeed = [5]int{10, 2, 4, 1, 1}

// Textos de Language.txt (bytes Windows-1252).
const (
	need5Materials       = "Voc\xea deve coletar cinco materiais."         // _NN_Need_5_materials (291)
	snowimpCreateSuccess = "Obteve sucesso na produ\xe7\xe3o de Griupan."  // _NN_snowimp_create_success (292)
	snowimpNeed2MGold    = "Requer 2000000 Gold para produzir um Griupan." // _NN_snowimp_need_2MGold (293)
)

func isArzanDragonNPC(npc *world.Entity) bool {
	return npc != nil && len(npc.Template) > 17 && npc.Template[17] == arzanDragonMerchant
}

// arzanMaterialSlots devolve, para cada material, os slots que o legado apaga,
// ou ok=false quando falta algum. A contagem é por SLOT, não por quantidade
// empilhada (_MSG_Quest.cpp:1408-1416 faz Materiais[Id]++ por slot): 10 Bolas
// de Neve num só slot contam 1. O consumo percorre cada material em ordem
// (1721..1725) e, dentro dele, os slots do primeiro ao último, apagando só os
// N primeiros (:1437-1449); o excedente fica no inventário.
func arzanMaterialSlots(carry []world.Item) (slots [5][]int, ok bool) {
	for i, it := range carry {
		id := int(it.Index) - arzanFirstMaterial
		if id < 0 || id >= len(arzanMaterialNeed) {
			continue
		}
		if len(slots[id]) < arzanMaterialNeed[id] {
			slots[id] = append(slots[id], i)
		}
	}
	for id, need := range arzanMaterialNeed {
		if len(slots[id]) < need {
			return slots, false
		}
	}
	return slots, true
}

// arzanDragon porta o ARZAN_DRAGON na ordem do legado: primeiro o gold
// (:1400-1404), depois os materiais (:1419-1423), ambos recusados com SendSay.
// No sucesso apaga os slots dos materiais, cobra o gold (SendEtc), sorteia a
// sanc do Griupan com rand()%4 e o entrega por PutItem; o aviso de sucesso vai
// por SendClientMessage. O legado não checa confirm nem distância. Os slots
// liberados garantem espaço para o PutItem.
func (d *Dispatcher) arzanDragon(w *world.World, s *world.Session, e, npc *world.Entity) {
	if e.Coin < arzanDragonCoin {
		d.sendNPCChatText(w, s, npc.ID, snowimpNeed2MGold)
		return
	}
	// pMob[conn].MaxCarry: a bolsa do andarilho entra na contagem.
	slots, ok := arzanMaterialSlots(e.Carry[:activeCarryLimit(e)])
	if !ok {
		d.sendNPCChatText(w, s, npc.ID, need5Materials)
		return
	}
	for _, mat := range slots {
		for _, i := range mat {
			e.Carry[i] = world.Item{}
			d.sendSlot(w, s, world.ItemPlaceCarry, i, e.Carry[i])
		}
	}
	e.Coin -= arzanDragonCoin
	d.sendEtc(w, s, e)

	// Único rand() do caso, depois do consumo, como no legado.
	item := world.Item{Index: arzanGriupan}
	item.Effects[0] = world.Effect{Effect: efSanc, Value: uint8(w.Rand().Intn(arzanGriupanSancRoll))}
	d.newbiePutItem(w, s, e, item)
	d.sendClientMessage(w, s, snowimpCreateSuccess)
	// Gold e itens raros mudaram: salva já, como os outros NPCs de quest.
	w.SaveCharacterThen(s, func(*world.World, *world.Session) {})
	d.log.Info("arzan_dragon snowimp create", "conn", s.Conn, "name", e.Name, "level", e.Level,
		"sanc", item.Effects[0].Value)
}

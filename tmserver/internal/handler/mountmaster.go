package handler

import (
	"fmt"

	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/world"
)

// Mestre de Montaria (MOUNT_MASTER, _MSG_Quest.cpp:148-149,171-236, issue #457):
// cura a montaria morta em Equip[14]. O legado roteia pelo byte MOB.Merchant do
// template (offset 17) = 58; o NPC é o M._de_Montaria de Erion (2456,2010).
const (
	mountMasterMerchant = 58

	// Faixa de montarias que o legado aceita (crias 2330..2359 e adultas
	// 2360..2389); é a mesma faixa em que BASE_GetItemAbility lê EF_MOUNT*.
	mountCureFirst = 2330
	mountCureLast  = 2389

	// Estado da montaria depois da cura (_MSG_Quest.cpp:217-219).
	mountCuredHP   = 20 // stEffect[0].sValue
	mountCuredFeed = 5  // stEffect[2].cEffect (EF_MOUNTFEED, a ração)

	// rand() % 3 de vitalidade perdida em cada cura.
	mountCureVitRoll = 3

	mountCureMaxPrice = 2000000000
)

// Textos de Language.txt (bytes Windows-1252).
const (
	cureAnimals = "Se trouxer um animal doente, eu irei cur\xe1-lo." // _NN_Cure_animals (257)
	curePrice   = "Se deseja curar %s, o custo ser\xe1 de %d Gold."  // _DS_S_cure_price_D (258)
	cured       = "Montaria foi curada."                             // _NN_Cured (259)
	cureFailed  = "Tratamento de montaria falhou."                   // _NN_Cure_failed (260)
)

// mountCureNames é g_pItemList[2330..2389].Name (Release/Common/ItemList.csv),
// usado só na fala do preço. O Dispatcher não carrega os nomes do ItemList;
// TestMountCureNamesMatchItemList confere esta tabela contra o CSV.
var mountCureNames = [mountCureLast - mountCureFirst + 1]string{
	"Cria_de_Porco",
	"Cria_de_Javali",
	"Cria_de_Lobo",
	"Cria_de_Drag\xe3o_Menor",
	"Cria_de_Urso",
	"Cria_Dente_de_Sabre",
	"Cria_de_Cavalo_s/Sela_N",
	"Cria_de_Cavalo_Fantasm_N",
	"Cria_de_Cavalo_Leve_N",
	"Cria_de_Cavalo_Equip_N",
	"Cria_de_Andaluz_N",
	"Cria_de_Cavalo_s/Sela_B",
	"Cria_de_Cavalo_Fantasm_B",
	"Cria_de_Cavalo_Leve_B",
	"Cria_de_Cavalo_Equip_B",
	"Cria_de_Andaluz_B",
	"Cria_de_Fenrir",
	"Cria_de_Drag\xe3o",
	"Cria_de_Fenrir_das_Sombras",
	"Cria_de_Tigre_de_Fogo",
	"Cria_de_Drag\xe3o_Vermelho",
	"Cria_de_Unic\xf3rnio",
	"Cria_de_Pegasus",
	"Cria_de_Unisus",
	"Cria_de_Grifo",
	"Cria_de_Hipogrifo",
	"Cria_de_Grifo_Sangrento",
	"Cria_de_Svadilfari",
	"Cria_de_Sleipnir",
	"Criade_Pantera_Negra",
	"Porco",
	"Javali",
	"Lobo",
	"Drag\xe3o_Menor",
	"Urso",
	"Dente_de_Sabre",
	"Cavalo_s/Sela_N",
	"Cavalo_Fantasm_N",
	"Cavalo_Leve_N",
	"Cavalo_Equip_N",
	"Andaluz_N",
	"Cavalo_s/Sela_B",
	"Cavalo_Fantasm_B",
	"Cavalo_Leve_B",
	"Cavalo_Equip_B",
	"Andaluz_B",
	"Fenrir",
	"Drag\xe3o",
	"Fenrir_das_Sombras",
	"Tigre_de_Fogo",
	"Drag\xe3o_Vermelho",
	"Unic\xf3rnio",
	"Pegasus",
	"Unisus",
	"Grifo",
	"Hipogrifo",
	"Grifo_Sangrento",
	"Svadilfari",
	"Sleipnir",
	"Pantera_Negra",
}

func isMountMasterNPC(npc *world.Entity) bool {
	return npc != nil && len(npc.Template) > 17 && npc.Template[17] == mountMasterMerchant
}

// mountLife é EF_MOUNTLIFE (79): a vitalidade da montaria em stEffect[1].cValue
// (BASE_GetItemAbility, Basedef.cpp:1768-1769).
func mountLife(it world.Item) int {
	return int(it.Effects[1].Value)
}

// cureMountVit aplica a perda de vitalidade de uma cura: vit - rand()%3. A cura
// só vinga com o resultado > 0; senão a montaria some (_MSG_Quest.cpp:212-226).
func cureMountVit(vit, roll int) (int, bool) {
	vit -= roll % mountCureVitRoll
	return vit, vit > 0
}

// mountMaster porta o MOUNT_MASTER. Montaria ausente, fora da faixa ou viva:
// _NN_Cure_animals. confirm 0 só fala o preço (Price do ItemList). No confirm
// cobra o gold e tira 0..2 de vitalidade; se ainda sobrar vitalidade a montaria
// volta com HP 20 e ração 5, senão o slot 14 é apagado — e o gold fica cobrado,
// como no legado.
func (d *Dispatcher) mountMaster(w *world.World, s *world.Session, e, npc *world.Entity, confirm int32) {
	mount := &e.Equip[mountEquipSlot]
	idx := int(mount.Index)
	if idx < mountCureFirst || idx > mountCureLast || mountHP(*mount) > 0 {
		d.sendNPCChatText(w, s, npc.ID, cureAnimals)
		return
	}
	price := d.itemPrices[idx]
	if confirm == 0 {
		d.sendNPCChatText(w, s, npc.ID, fmt.Sprintf(curePrice, mountCureNames[idx-mountCureFirst], price))
		return
	}
	if e.Coin < price {
		d.sendClientMessage(w, s, notEnoughMoney)
		return
	}
	if price < 0 || price > mountCureMaxPrice {
		return
	}
	e.Coin -= price

	vit, ok := cureMountVit(mountLife(*mount), w.Rand().Rand())
	if ok {
		d.sendNPCChatText(w, s, npc.ID, cured)
		// cValue é unsigned char no legado: o valor sempre cabe, pois vit só desce.
		mount.Effects[1].Value = uint8(vit)
		putShort(&mount.Effects[0], mountCuredHP)
		mount.Effects[2].Effect = mountCuredFeed
	} else {
		d.sendNPCChatText(w, s, npc.ID, cureFailed)
		*mount = world.Item{}
	}

	d.refreshScore(e)
	d.sendScore(w, s, e)
	d.sendSlot(w, s, world.ItemPlaceEquip, mountEquipSlot, *mount)
	// MountProcess(conn, 0) não faz nada: com montaria NULL o IsEqual fica 1 e a
	// função retorna logo (Server.cpp:4639-4643). A cria curada só volta a ser
	// invocada pelos caminhos que já chamam refreshBabyMountSummon.
	d.sendEtc(w, s, e)
	d.log.Info("mount ressurect", "conn", s.Conn, "index", mount.Index, "vit", vit, "price", price)
}

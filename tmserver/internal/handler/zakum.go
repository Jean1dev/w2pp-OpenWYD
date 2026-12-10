package handler

import (
	"fmt"

	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/world"
)

// NPC do Zakum (ZAKUM, _MSG_Quest.cpp:239-250, issue #464): informa quem está
// progredindo na quest do Castelo Zakum. O legado roteia pelo byte
// MOB.Merchant do template (offset 17) = 30 (_MSG_Quest.cpp:139-140); no
// Release é o Leaky_Zakum/LeakyZakum.
const zakumMerchant = 30

// zakumQuestBox é o retângulo passado ao GetUserInArea (_MSG_Quest.cpp:243),
// com as duas bordas inclusivas (Server.cpp:4624). Difere do castleQuestBox
// (y2 1269) de propósito: é a constante desta fala no legado.
var zakumQuestBox = areaBox{2180, 1160, 2296, 1270}

// Language.txt lines, in the table's Windows-1252 bytes.
const (
	msgZakumQuestBy    = "Agora %s e %d est\xe3o progredindo na quest."      // _SD_Zakum_Quest_by_S_N (222)
	msgZakumQuestEmpty = "N\xe3o h\xe1 ningu\xe9m atacando o Castelo Zakum." // _NN_Zakum_Quest_empty (223)
)

func isZakumNPC(npc *world.Entity) bool {
	return npc != nil && len(npc.Template) > 17 && npc.Template[17] == zakumMerchant
}

// usersInArea porta o GetUserInArea (Server.cpp:4612-4630): conta os jogadores
// em USER_PLAY com pMob vivo dentro do retângulo, varrendo conn de 0 a
// MAX_USER. O nome devolvido é o do último encontrado, porque o legado
// sobrescreve o buffer (strncpy) a cada acerto, e é ele que a fala nomeia.
func usersInArea(w *world.World, box areaBox) (count int, lastName string) {
	// ForEachPlaying percorre as sessões por conn crescente, a mesma ordem do
	// for i < MAX_USER do legado.
	w.ForEachPlaying(-1, func(_ *world.Session, e *world.Entity) {
		if box.contains(e.X, e.Y) {
			lastName = e.Name
			count++
		}
	})
	return count, lastName
}

// zakumQuestText monta a fala do ZAKUM: sem ninguém na área,
// _NN_Zakum_Quest_empty; senão _SD_Zakum_Quest_by_S_N com o nome do último
// jogador encontrado e o número dos outros (count - 1, _MSG_Quest.cpp:248).
func zakumQuestText(count int, name string) string {
	if count < 1 {
		return msgZakumQuestEmpty
	}
	return fmt.Sprintf(msgZakumQuestBy, name, count-1)
}

// zakum porta o case ZAKUM. O legado não checa confirm nem distância e fala
// via SendSay(npcIndex, ...); o Go entrega a fala do NPC a quem clicou, como
// os demais NPCs de quest (sendNPCChatText).
func (d *Dispatcher) zakum(w *world.World, s *world.Session, npc *world.Entity) {
	count, name := usersInArea(w, zakumQuestBox)
	d.sendNPCChatText(w, s, npc.ID, zakumQuestText(count, name))
}

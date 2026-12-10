package handler

import (
	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/protocol"
	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/world"
)

// Refinement texts, named after their legacy _NN_* keys and copied byte for byte
// from Release/TMsrv/run/Language.txt (Windows-1252), the table the legacy
// g_pMessageStringTable is loaded from. The other dust branches (sealed,
// celestial, earrings — _MSG_UseItem.cpp:173-776) send these same keys.
const (
	onlyToEquips   = "Poss\xedvel somente com armas e armaduras equipadas." // _NN_Only_To_Equips (74)
	cantRefineMore = "Este item n\xe3o pode ser mais refinado."             // _NN_Cant_Refine_More (75)
	failToRefine   = "Refina\xe7\xe3o falhou."                              // _NN_Fail_To_Refine (76)
	refineSuccess  = "Obteve sucesso na refina\xe7\xe3o."                   // _NN_Refine_Success (176)
	incubated      = "Incuba\xe7\xe3o sucedida."                            // _NN_INCUBATED (253)
	incuWaitMore   = "Incuba\xe7\xe3o n\xe3o est\xe1 pronta."               // _NN_Incu_Wait_More (261)
)

// Classe A-E refusals. These are this port's own texts (see useClasseItem),
// not Language.txt entries.
const (
	classeMessageMismatch   = "A Classe n\xe3o \xe9 compat\xedvel com este item."
	classeMessageInventory  = "O item deve estar no invent\xe1rio."
	classeMessageCantRefine = "Este item n\xe3o pode ser refinado."
)

const (
	refineMotionSuccess     = 14
	refineMotionFailureFace = 15
	refineMotionFailureBase = 20
	refineMotionSuccessParm = 3
)

// refineMessage sends a refinement text the way the legacy does: every refine
// branch of _MSG_UseItem calls SendClientMessage (_MSG_UseItem.cpp:173-933), a
// MSG_MessagePanel with HEADER.ID 0 (SendFunc.cpp:27-43). It must go through
// sendClientMessage rather than w.Send: w.Send stamps the session's conn into
// HEADER.ID and the 7662 client ignores a panel whose ID is not 0
// (TMScene.cpp:1371), so the player saw no refinement text at all (issue #480).
// Notice's MessageBoxOk body is only a placeholder and is not understood as
// text by the client either.
func (d *Dispatcher) refineMessage(w *world.World, s *world.Session, message string) {
	d.sendClientMessage(w, s, message)
}

// sendRefineMotion reproduces SendEmotion: the player and everyone in view see
// the same motion, identified by the player's entity id in HEADER.ID.
func (d *Dispatcher) sendRefineMotion(w *world.World, s *world.Session, entityID, motion, parm int) {
	body := protocol.EncodeMotion(uint16(motion), uint16(parm))
	w.Send(s, protocol.MsgMotion, body)
	w.BroadcastInView(entityID, protocol.MsgMotion, body)
}

func (d *Dispatcher) sendRefineFailureMotion(w *world.World, s *world.Session, e *world.Entity) {
	d.sendRefineMotion(w, s, e.ID, refineFailureMotion(e), 0)
}

func refineFailureMotion(e *world.Entity) int {
	if e.Equip[0].Index/10 != 0 {
		return refineMotionFailureFace
	}
	return refineMotionFailureBase
}

package handler

import (
	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/protocol"
	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/world"
)

// Consumables of issue #479: Fogos de Artifício (Vol 19), Selo das Almas
// (Vol 206) and the kingdom contracts (Vol 41-49), which used to fall into
// rejectUnimplementedConsumable.
const (
	volFireworks          = 19  // Fogos_de_Artifício 1728 (_MSG_UseItem.cpp:1709)
	volKingdomContractLo  = 41  // Contrato(...) 436.. — Evock = Vol-41 (_MSG_UseItem.cpp:1872)
	volKingdomContractHi  = 49  // the legacy bound is Vol < 50
	volSeloDasAlmas       = 206 // Selo_das_Almas 3443 (_MSG_UseItem.cpp:5788)
	kingdomContractRedLow = 5   // Evock >= 5 belongs to Clan 8 (Akelonia), below to Clan 7

	// fireworksMotion is the SendEmotion motion the client plays as fireworks;
	// fireworksVariants is the rand()%5 spread of its Parm (_MSG_UseItem.cpp:1711).
	fireworksMotion   = 100
	fireworksVariants = 5
)

// Legacy refusal panels (Release/TMsrv/run/Language.txt), Windows-1252 bytes.
const (
	onlySameKingdom   = "Somente para o mesmo Reino."                                  // _NN_Only_same_kingdom (282)
	onlyWhenCastleWar = "Voc\xea pode utilizar isto somente na Guerra entre Castelos." // _NN_Only_when_castle_war (279)
	god2CharOnly      = "Somente personagem Celestial."                                // _NN_GOD2CHARONLY_ (498)
)

// sendEmotion mirrors SendEmotion (SendFunc.cpp:933-949): a MSG_Motion from
// conn GridMulticast with skip 0, so the user sees it as well as everyone in view.
func (d *Dispatcher) sendEmotion(w *world.World, s *world.Session, motion, parm uint16) {
	b := protocol.EncodeMotion(motion, parm)
	w.Send(s, protocol.MsgMotion, b)
	w.BroadcastInView(s.Conn, protocol.MsgMotion, b)
}

// useFireworks ports _MSG_UseItem.cpp:1709-1723: emotion 100 with a rand()%5
// variant, then one unit is consumed. The rand() is the only draw and comes
// before the consumption, as in the legacy, so the LCG stays in step.
func (d *Dispatcher) useFireworks(w *world.World, s *world.Session, e *world.Entity, src int) {
	d.sendEmotion(w, s, fireworksMotion, uint16(w.Rand().Intn(fireworksVariants)))
	consumeOneItem(&e.Carry[src])
	d.sendSlot(w, s, world.ItemPlaceCarry, src, e.Carry[src])
	d.log.Info("useitem,fogos_de_artificio", "conn", s.Conn)
}

// useKingdomContract ports _MSG_UseItem.cpp:1872-1917. Contracts 0-4 summon for
// Clan 7 (Hekalotia), 5-8 for Clan 8 (Akelonia); anyone else is refused with
// _NN_Only_same_kingdom. Past that, the summon needs the castle war running
// (CastleState != 0). The Noatun castle war is not modeled in this port, so
// CastleState is always 0 here and every contract ends in the legacy's
// _NN_Only_when_castle_war refusal — the GenerateSummon(conn, Evock+28, 0, 1)
// branch arrives with the war. Each refusal re-sends the slot (SendItem).
func (d *Dispatcher) useKingdomContract(w *world.World, s *world.Session, e *world.Entity, src, vol int) {
	d.sendClientMessage(w, s, kingdomContractRefusal(vol, e.Clan))
	d.sendSlot(w, s, world.ItemPlaceCarry, src, e.Carry[src])
}

// kingdomContractRefusal picks the legacy refusal text, in the legacy order:
// the three kingdom checks first, then the castle-war gate.
func kingdomContractRefusal(vol int, clan uint8) string {
	evock := vol - volKingdomContractLo
	switch {
	case clan != clanHekalotia && clan != clanAkelonia,
		evock < kingdomContractRedLow && clan == clanAkelonia,
		evock >= kingdomContractRedLow && clan == clanHekalotia:
		return onlySameKingdom
	default:
		return onlyWhenCastleWar
	}
}

// useSeloDasAlmas ports _MSG_UseItem.cpp:5788-5820. An empty seal
// (stEffect[0].cEffect == 0) is usable only by a Sub-Celestial (SCELESTIAL):
// everyone else gets _NN_GOD2CHARONLY_ and the slot back. The Sub-Celestial
// path (CharLogOut + _MSG_DBPutInCapsule, turning the character into a
// capsule) needs the capsule system, which is not ported yet, so it keeps the
// generic refusal instead of eating the seal. A filled seal is a silent return
// in the legacy; the slot is resynced so the client does not lose the item it
// moved optimistically (issue #204).
func (d *Dispatcher) useSeloDasAlmas(w *world.World, s *world.Session, e *world.Entity, src int) {
	if e.Carry[src].Effects[0].Effect != 0 {
		d.sendSlot(w, s, world.ItemPlaceCarry, src, e.Carry[src])
		return
	}
	if e.ClassMaster != classMasterSCelestial {
		d.sendClientMessage(w, s, god2CharOnly)
		d.sendSlot(w, s, world.ItemPlaceCarry, src, e.Carry[src])
		return
	}
	d.rejectUnimplementedConsumable(w, s, e, src)
}

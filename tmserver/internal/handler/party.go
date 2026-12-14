package handler

import (
	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/level"
	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/protocol"
	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/world"
)

// partyDif is the max level difference allowed in a party: PARTY_DIF = 200
// (Server.cpp:51, `partydif 200` in Release/TMsrv/run/gameconfig.txt:30), the
// same 200 the _NN_Party_Level_Limit text tells the player (issue #543).
const partyDif = 200

// Legacy party refusal panels (Release/TMsrv/run/Language.txt), in the table's
// Windows-1252 bytes, sent through sendClientMessage like the SendClientMessage
// calls in _MSG_SendReqParty.cpp and _MSG_AcceptParty.cpp.
const (
	notConnected             = "O jogador n\xe3o est\xe1 conectado."                                              // _NN_Not_Connected (91)
	otherPartysMember        = "Este jogador j\xe1 \xe9 membro de um grupo."                                      // _NN_Other_Partys_Member (119)
	haveOwnPartyAlready      = "Este jogador j\xe1 criou um grupo."                                               // _NN_Have_Own_Party_Already (120)
	droppedCurrentPartyFirst = "N\xe3o pode ingressar no grupo pois voc\xea j\xe1 possui um."                     // _NN_Dropped_Current_Party_First (121)
	partysFull               = "O grupo est\xe1 cheio."                                                           // _NN_Partys_Full (122)
	partyLevelLimit          = "Grupo \xe9 poss\xedvel somente para jogadores com diferen\xe7a de 200 n\xedveis." // _NN_Party_Level_Limit (215)
)

// partyLevel is the level the party gate compares: the raw level for Mortal and
// Arch, level+celestialBonus for the celestial tiers, so a Celestial 11 reads
// as 210 against a Mortal (_MSG_SendReqParty.cpp:69-70,
// _MSG_AcceptParty.cpp:93-94). ClassMaster 0 is the port's "never persisted"
// Mortal (character.go).
func partyLevel(e *world.Entity, celestialBonus int32) int32 {
	switch e.ClassMaster {
	case 0, classMasterMortal, classMasterArch:
		return e.Level
	}
	return e.Level + celestialBonus
}

// partyTier normalizes ClassMaster 0 to Mortal for the same-tier shortcut.
func partyTier(e *world.Entity) uint8 {
	if e.ClassMaster == 0 {
		return classMasterMortal
	}
	return e.ClassMaster
}

// partyLevelInRange is the gate shared by invite and accept: the member in
// [leader-PARTY_DIF, leader+PARTY_DIF), either side at 1000+, or the same tier
// (_MSG_SendReqParty.cpp:72, _MSG_AcceptParty.cpp:96). The range is half-open,
// so it is not symmetric between the two sides.
func partyLevelInRange(leaderLV, memberLV int32, sameTier bool) bool {
	return memberLV >= leaderLV-partyDif && memberLV < leaderLV+partyDif ||
		memberLV >= 1000 || leaderLV >= 1000 || sameTier
}

// inviteLevelOK is the invite gate: both sides get +MAX_CLEVEL outside
// Mortal/Arch (_MSG_SendReqParty.cpp:69-72).
func inviteLevelOK(leader, target *world.Entity) bool {
	return partyLevelInRange(partyLevel(leader, level.MaxCLevel), partyLevel(target, level.MaxCLevel),
		partyTier(leader) == partyTier(target))
}

// acceptLevelOK is the accept gate. The legacy adds MAX_CLEVEL+1 to a celestial
// leader but only MAX_CLEVEL to the one accepting (_MSG_AcceptParty.cpp:93-94),
// so an invite can pass and its accept still fail by one level (issue #488 PT-08).
func acceptLevelOK(leader, member *world.Entity) bool {
	return partyLevelInRange(partyLevel(leader, level.MaxCLevel+1), partyLevel(member, level.MaxCLevel),
		partyTier(leader) == partyTier(member))
}

// sendReqParty handles _MSG_SendReqParty (0x037F): invite a player to a party.
func (d *Dispatcher) sendReqParty(w *world.World, s *world.Session, _ protocol.Header, payload []byte) {
	e := w.Entity(s.Conn)
	if e == nil || e.HP <= 0 || s.Mode != world.UserPlay {
		return
	}
	var body protocol.MsgSendReqPartyBody
	if err := body.Decode(payload); err != nil {
		return
	}
	if int(body.PartyID) != s.Conn { // PartyID must be the inviter
		return
	}
	if e.Leader != 0 { // already a member elsewhere (_MSG_SendReqParty.cpp:35-39)
		d.sendClientMessage(w, s, droppedCurrentPartyFirst)
		return
	}
	target := int(body.Unk)
	if target == 0 && body.Target != 0 {
		target = int(body.Target)
	}
	if target <= 0 || target >= world.MaxUser { // the legacy only logs (:40-44)
		return
	}
	other := w.Session(target)
	te := w.Entity(target)
	if other == nil || other.Mode != world.UserPlay || te == nil { // :46-50
		d.sendClientMessage(w, s, notConnected)
		return
	}
	if te.Leader != 0 { // :51-55
		d.sendClientMessage(w, s, otherPartysMember)
		return
	}
	if partyMemberCount(te) != 0 { // the target leads a party of its own (:88-97)
		d.sendClientMessage(w, s, haveOwnPartyAlready)
		return
	}
	if !inviteLevelOK(e, te) { // :82-86
		d.sendClientMessage(w, s, partyLevelLimit)
		return
	}
	te.LastReqParty = s.Conn // anti-forge gate for AcceptParty
	out := d.reqPartyBody(e, s.Conn)
	w.SendTo(other, protocol.Header{Type: protocol.MsgSendReqParty, ID: protocol.IDScene}, out.Encode())
}

// acceptParty handles _MSG_AcceptParty (0x03AB): join the inviter's party. The
// LastReqParty gate blocks forged accepts (PARTYHACK).
func (d *Dispatcher) acceptParty(w *world.World, s *world.Session, _ protocol.Header, payload []byte) {
	e := w.Entity(s.Conn)
	if e == nil || s.Mode != world.UserPlay {
		return
	}
	var body protocol.MsgAcceptPartyBody
	if err := body.Decode(payload); err != nil {
		return
	}
	leaderConn := int(body.LeaderID)
	if leaderConn <= 0 || leaderConn >= world.MaxUser {
		return
	}
	if e.LastReqParty != leaderConn { // forged accept without a matching invite
		d.log.Warn("PARTYHACK: accept without invite", "conn", s.Conn, "leader", leaderConn)
		w.AddCrackError(s, 1, 0)
		return
	}
	leaderSess, le := w.Session(leaderConn), w.Entity(leaderConn)
	// A leader gone or renamed reads as not connected (_MSG_AcceptParty.cpp:36-40, :60-64).
	if leaderSess == nil || leaderSess.Mode != world.UserPlay || le == nil || cstr(body.MobName[:]) != le.Name {
		d.sendClientMessage(w, s, notConnected)
		return
	}
	if le.Leader != 0 { // the inviter joined another party meanwhile (:54-58)
		d.sendClientMessage(w, s, otherPartysMember)
		return
	}
	if isInParty(e) { // Leader (:65-69) or an own PartyList (:83-91)
		d.sendClientMessage(w, s, droppedCurrentPartyFirst)
		return
	}
	if !acceptLevelOK(le, e) { // :148-149, to the one accepting
		d.sendClientMessage(w, s, partyLevelLimit)
		return
	}
	slot, ok := addMember(le, s.Conn)
	if !ok { // :111-115
		d.sendClientMessage(w, s, partysFull)
		return
	}
	e.Leader = leaderConn
	e.LastReqParty = 0
	d.syncAcceptedParty(w, leaderConn, s.Conn, slot+1)
}

// removeParty handles _MSG_RemoveParty (0x037E): members leave, leaders can
// kick a member, and a leader leaving promotes the next member when possible.
// Parm is the target; out of range or self means "me".
func (d *Dispatcher) removeParty(w *world.World, s *world.Session, _ protocol.Header, payload []byte) {
	e := w.Entity(s.Conn)
	if e == nil {
		return
	}
	target := s.Conn
	if parm, ok := protocol.StandardParm(payload); ok && parm > 0 && int(parm) < world.MaxUser {
		target = int(parm)
	}
	if target != s.Conn && !hasMember(e, target) {
		target = s.Conn
	}
	if e.Leader != 0 {
		d.leaveParty(w, s.Conn)
		return
	}
	if target == s.Conn {
		d.leaderLeaveParty(w, s.Conn)
		return
	}
	d.kickPartyMember(w, s.Conn, target)
}

// SessionEnd unlinks a leaving connection from its party. It ports the
// RemoveParty(conn) the legacy runs on logout and on socket teardown
// (_MSG_CharacterLogout.cpp:23, CloseUser → Server.cpp:7654), which the port
// was missing: the leaver stayed a ghost in the leader's PartyList, so that
// leader read as "already partied" forever (isInParty) and a reused conn slot
// inherited the rows. Registered with world.SetSessionEndHandler and also called
// from characterLogout. Idempotent — the second run finds an empty party.
func (d *Dispatcher) SessionEnd(w *world.World, s *world.Session) {
	// A P2P trade dies with either side (CloseUser → RemoveTrade in the legacy):
	// the opponent gets _MSG_QuitTrade instead of a window bound to a ghost.
	if s.Trade.Active {
		d.removeTrade(w, s)
	}
	e := w.Entity(s.Conn)
	if e == nil || !isInParty(e) {
		return // nothing to unlink; don't push a party packet at a partyless client
	}
	if e.Leader != 0 {
		d.leaveParty(w, s.Conn)
		return
	}
	// Leaders (and solo pet holders) dissolve; leaderLeaveParty promotes the next
	// member and resyncs, like the synthetic AcceptParty at Server.cpp:8246-8260.
	d.leaderLeaveParty(w, s.Conn)
}

func (d *Dispatcher) reqPartyBody(e *world.Entity, partyID int) protocol.MsgSendReqPartyBody {
	body := protocol.MsgSendReqPartyBody{
		Class:    e.Class,
		PartyPos: 0,
		Level:    uint16(clampPartyWire(e.Level)),
		MaxHP:    uint16(partyHPWire(effectiveMaxHP(e))),
		HP:       uint16(partyHPWire(e.HP)),
		PartyID:  int16(partyID),
	}
	copy(body.MobName[:], e.Name)
	return body
}

func (d *Dispatcher) syncAcceptedParty(w *world.World, leaderConn, newMember, newMemberPartyPos int) {
	le := w.Entity(leaderConn)
	if le == nil {
		return
	}
	if partyMemberCount(le) == 1 {
		d.sendAddParty(w, leaderConn, leaderConn, 0)
		d.sendAddParty(w, newMember, newMember, newMemberPartyPos)
	}
	d.sendAddParty(w, newMember, leaderConn, 0)
	d.sendAddParty(w, leaderConn, newMember, newMemberPartyPos)
	for j, memberID := range le.PartyList {
		if memberID == 0 {
			continue
		}
		if memberID != newMember {
			d.sendAddParty(w, newMember, memberID, newMemberPartyPos)
		}
		d.sendAddParty(w, memberID, newMember, j+1)
	}
}

func (d *Dispatcher) leaveParty(w *world.World, conn int) {
	e := w.Entity(conn)
	if e == nil {
		return
	}
	leaderConn := e.Leader
	// A member's summons occupy slots in the LEADER's PartyList (summon.go:205),
	// so cutting the bond without reaping them leaves them alive and untracked —
	// the next evocation then counts zero pets and spawns a whole new set (#234).
	d.despawnSummonsOf(w, leaderConn, conn)
	d.despawnSummonsOf(w, conn, 0)
	e.Leader = 0
	e.PartyList = [world.MaxParty]int{}
	d.sendRemoveParty(w, conn, 0)
	if le := w.Entity(leaderConn); le != nil {
		removeMember(le, conn)
		for _, m := range le.PartyList {
			if m == 0 {
				continue
			}
			d.sendRemoveParty(w, m, conn)
		}
		d.sendRemoveParty(w, leaderConn, conn)
	}
}

func (d *Dispatcher) kickPartyMember(w *world.World, leaderConn, conn int) {
	e := w.Entity(conn)
	le := w.Entity(leaderConn)
	if e == nil || le == nil || e.Leader != leaderConn {
		return
	}
	d.despawnSummonsOf(w, leaderConn, conn) // same reaping as leaveParty (#234)
	d.despawnSummonsOf(w, conn, 0)
	e.Leader = 0
	e.PartyList = [world.MaxParty]int{}
	removeMember(le, conn)
	d.sendRemoveParty(w, conn, 0)
	d.sendRemoveParty(w, leaderConn, conn)
	for _, m := range le.PartyList {
		if m != 0 {
			d.sendRemoveParty(w, m, conn)
		}
	}
}

func (d *Dispatcher) leaderLeaveParty(w *world.World, leaderConn int) {
	le := w.Entity(leaderConn)
	if le == nil {
		return
	}
	// Every summon in the list goes, whoever evoked it. The legacy only deletes
	// the leaver's own and merely zeroes Summoner on the rest (Server.cpp:8237-8243),
	// relying on its global Type-24 sweep to reap them; here the lifespan ticks
	// inside summonTick, which is gated on Summoner != 0 (mobai.go:61), so copying
	// that would leak permanent ownerless mobs. This branch is also the solo-BM
	// path — a pet holder has Leader == 0, so RemoveParty lands here (#234).
	d.despawnSummonsOf(w, leaderConn, 0)
	members := partyMembers(le)
	le.PartyList = [world.MaxParty]int{}
	for _, memberID := range members {
		if me := w.Entity(memberID); me != nil && me.Leader == leaderConn {
			me.Leader = 0
			me.PartyList = [world.MaxParty]int{}
		}
		d.sendRemoveParty(w, memberID, 0)
	}
	d.sendRemoveParty(w, leaderConn, 0)
	if len(members) == 0 {
		return
	}
	newLeader := members[0]
	nle := w.Entity(newLeader)
	if nle == nil {
		return
	}
	transferRuneQuestLeader(w, leaderConn, le.Name, newLeader, nle.Name)
	nle.Leader = 0
	nle.PartyList = [world.MaxParty]int{}
	for _, memberID := range members[1:] {
		me := w.Entity(memberID)
		if me == nil {
			continue
		}
		slot, ok := addMember(nle, memberID)
		if !ok {
			return
		}
		me.Leader = newLeader
		d.syncAcceptedParty(w, newLeader, memberID, slot+1)
	}
}

func (d *Dispatcher) sendRemoveParty(w *world.World, conn, connExit int) {
	if conn <= 0 || conn >= world.MaxUser {
		return
	}
	if ms := w.Session(conn); ms != nil && ms.Mode == world.UserPlay {
		body := protocol.MsgRemovePartyBody{LeaderConn: int16(connExit)}
		w.SendTo(ms, protocol.Header{Type: protocol.MsgRemoveParty, ID: protocol.IDScene}, body.Encode())
	}
}

// addMember puts conn in the leader's first free party slot (idempotent).
func addMember(leader *world.Entity, conn int) (int, bool) {
	for i := range leader.PartyList {
		if leader.PartyList[i] == conn {
			return i, true
		}
		if leader.PartyList[i] == 0 {
			leader.PartyList[i] = conn
			return i, true
		}
	}
	return -1, false
}

func removeMember(leader *world.Entity, conn int) {
	for i := range leader.PartyList {
		if leader.PartyList[i] == conn {
			leader.PartyList[i] = 0
		}
	}
}

func hasMember(leader *world.Entity, conn int) bool {
	for _, memberID := range leader.PartyList {
		if memberID == conn {
			return true
		}
	}
	return false
}

func partyMemberCount(leader *world.Entity) int {
	n := 0
	for _, memberID := range leader.PartyList {
		if memberID != 0 {
			n++
		}
	}
	return n
}

func partyMembers(leader *world.Entity) []int {
	members := make([]int, 0, world.MaxParty)
	for _, memberID := range leader.PartyList {
		if memberID > 0 && memberID < world.MaxUser {
			members = append(members, memberID)
		}
	}
	return members
}

func isInParty(e *world.Entity) bool {
	return e.Leader != 0 || partyMemberCount(e) != 0
}

func (d *Dispatcher) sendAddParty(w *world.World, recipientID, entryID, partyPos int) {
	if recipientID <= 0 || recipientID >= world.MaxUser {
		return
	}
	rs := w.Session(recipientID)
	entry := w.Entity(entryID)
	if rs == nil || rs.Mode != world.UserPlay || entry == nil {
		return
	}
	leaderConn := uint16(30000)
	if partyPos == 0 {
		leaderConn = uint16(entryID)
	}
	body := protocol.MsgCNFAddPartyBody{
		LeaderConn: leaderConn,
		Level:      uint16(clampPartyWire(entry.Level)),
		MaxHP:      uint16(partyHPWire(effectiveMaxHP(entry))),
		HP:         uint16(partyHPWire(entry.HP)),
		PartyID:    uint16(entryID),
		Target:     52428,
	}
	copy(body.MobName[:], entry.Name)
	w.SendTo(rs, protocol.Header{Type: protocol.MsgCNFAddParty, ID: protocol.IDScene}, body.Encode())
}

func partyHPWire(v int32) int32 {
	if v < 0 {
		return 0
	}
	if v > 32000 {
		v = (v + 1) / 100
	}
	return clampPartyWire(v)
}

func clampPartyWire(v int32) int32 {
	if v < 0 {
		return 0
	}
	if v > 0xFFFF {
		return 0xFFFF
	}
	return v
}

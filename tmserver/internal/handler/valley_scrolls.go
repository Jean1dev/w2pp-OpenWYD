package handler

import (
	"fmt"

	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/world"
)

// EF_VOLATILE 212 scrolls besides the Nightmare deed (5137), issue #478. They
// share the volatile value, so useItem routes them by sIndex like the legacy
// `Vol == 212 && item->sIndex == N` chain in _MSG_UseItem.cpp.
const (
	itemFrozenValleyScroll = 4149 // Pergaminho_do_Vale_Congelado
	itemDesertValleyScroll = 3221 // Pergaminho_do_Vale_do_Deserto
	itemGuildFameScroll    = 3220 // Pergaminho_de_Fama_da_Guild

	guildFameScrollBonus = 100 // GuildInfo[usGuild].Fame += 100 (_MSG_UseItem.cpp:6188)
	guildLevelLeader     = 9   // MOB.GuildLevel of the guild leader
	maxGuildFame         = 2_000_000_000
)

// Literal SendClientMessage texts of _MSG_UseItem.cpp (not Language.txt
// entries), in Windows-1252 like the rest of the client strings.
const (
	msgWelcomeFrozenValley = "Bem vindo ao Vale Congelado"                                        // :6144
	msgWelcomeDesertValley = "Bem vindo ao Vale do Deserto"                                       // :6160
	msgGuildLeaderOnly     = "Uso permitido somente ao l\xedder da Guild"                         // :6170
	msgGuildFameAdded      = "Foi adicionado 100 de fama para sua Guild. ID [%d] Fama Atual [%d]" // :6195
)

// valleyScrollDest is the base corner of each valley; the legacy adds
// rand()%3 to each axis (_MSG_UseItem.cpp:6136 and :6152).
var valleyScrollDest = map[int16]struct {
	x, y int16
	msg  string
}{
	itemFrozenValleyScroll: {3895, 2878, msgWelcomeFrozenValley},
	itemDesertValleyScroll: {1090, 1766, msgWelcomeDesertValley},
}

// isVolatile212Scroll reports whether an EF_VOLATILE 212 item is one of the
// scrolls this file ports; the rest of the family keeps its own route (the
// Nightmare deed) or the generic refusal.
func isVolatile212Scroll(idx int16) bool {
	return idx == itemFrozenValleyScroll || idx == itemDesertValleyScroll || idx == itemGuildFameScroll
}

// useVolatile212Scroll routes the scrolls of isVolatile212Scroll by sIndex.
func (d *Dispatcher) useVolatile212Scroll(w *world.World, s *world.Session, e *world.Entity, src int) {
	if idx := e.Carry[src].Index; idx == itemGuildFameScroll {
		d.useGuildFameScroll(w, s, e, src)
	} else {
		d.useValleyScroll(w, s, e, src, idx)
	}
}

// useValleyScroll ports the Vale Congelado (_MSG_UseItem.cpp:6134-6147) and
// Vale do Deserto (:6150-6163) scrolls: an unconditional DoTeleport to a 3x3
// box, one unit consumed and the welcome panel. The legacy sends no SendItem;
// the slot resync here keeps the client stack in step, as the other Go
// teleport scrolls do (useHuntingScroll).
func (d *Dispatcher) useValleyScroll(w *world.World, s *world.Session, e *world.Entity, src int, idx int16) {
	dest := valleyScrollDest[idx]
	// RNG parity: x then y, the same order as the other `base + rand()%3`
	// teleports in this package (chat.go teleportKefra).
	x := dest.x + int16(w.Rand().Intn(3))
	y := dest.y + int16(w.Rand().Intn(3))
	d.doTeleport(w, s, x, y)
	consumeOneItem(&e.Carry[src])
	d.sendSlot(w, s, world.ItemPlaceCarry, src, e.Carry[src])
	d.sendClientMessage(w, s, dest.msg)
	d.log.Info("valley scroll used", "conn", s.Conn, "item", idx, "to_x", x, "to_y", y)
}

// useGuildFameScroll ports the Pergaminho de Fama da Guild
// (_MSG_UseItem.cpp:6166-6207): only a guild leader (Guild != 0 and
// GuildLevel == 9) may use it; it adds 100 to GuildInfo[Guild].Fame and spends
// one unit. The legacy refusal returns before touching the item; the resync
// restores a slot the client may have emptied optimistically.
//
// The legacy also ships the updated GuildInfo to DBSrv (MSG_GuildInfo,
// :6186-6191). The Go guild registry has no fame-write RPC yet — the GTorre
// prize (towerwar.go endTowerWar) has the same in-memory-only update — so the
// fame lives in world.GuildInfo until that RPC exists.
func (d *Dispatcher) useGuildFameScroll(w *world.World, s *world.Session, e *world.Entity, src int) {
	if e.Guild == 0 || e.GuildLevel != guildLevelLeader {
		d.sendClientMessage(w, s, msgGuildLeaderOnly)
		d.sendSlot(w, s, world.ItemPlaceCarry, src, e.Carry[src])
		return
	}
	info, _ := w.GuildInfo(e.Guild) // an unregistered guild starts at 0, like the zeroed GuildInfo[]
	fame := info.Fame + guildFameScrollBonus
	if info.Fame > maxGuildFame-guildFameScrollBonus {
		fame = maxGuildFame // same int32 guard as the GTorre prize
	}
	w.SetGuildFame(e.Guild, fame)
	d.sendClientMessage(w, s, fmt.Sprintf(msgGuildFameAdded, e.Guild, fame))
	consumeOneItem(&e.Carry[src])
	d.sendSlot(w, s, world.ItemPlaceCarry, src, e.Carry[src])
	d.log.Info("guild fame scroll used", "conn", s.Conn, "guild", e.Guild, "fame", fame)
}

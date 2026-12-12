package handler

import (
	"context"
	"fmt"

	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/protocol"
	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/world"
)

// Guild war/alliance notices (Language.txt, Windows-1252 bytes). Each takes
// the acting guild's name, then the other guild's (BASE_GetGuildName).
const (
	msgWarDeclared        = "Guilda %s declarou guerra para a Guilda %s."                     // _SS_War_Declared (210)
	msgWarStarted         = "Guilda %s aceitou o desafio da Guilda %s."                       // _SS_War_Started (211)
	msgWarCanceled        = "Guilda %s solicitou o cancelamento da guerra com Guilda %s."     // _SS_War_Canceled (212)
	msgWarDeclareCanceled = "Guilda %s cancelou a declara\xe7\xe3o de guerra \xe0 Guilda %s." // _SS_War_declare_canceled (221)
	msgAllyCanceled       = "Guilda %s finalizou alian\xe7a com Guilda %s."                   // _SS_Ally_Canceled (286)
	msgAllyDeclared       = "Guilda %s solicitou alian\xe7a com Guilda %s."                   // _SS_Ally_Declared (287)
)

// maxGuildID bounds every guild id the legacy relation code accepts
// (max_guild = 65536 in DoWar/DoAlly/SendWarInfo).
const maxGuildID = 65536

// doWar ports DoWar (Server.cpp:8543-8625). In the legacy the TM relays
// _MSG_War to the DB, which broadcasts it back to every TM; here the decision
// runs in the loop on the live relation map and only the result is persisted.
//
//   - target != 0, no war of our own, the target not at war with us: a
//     one-sided declaration — _SS_War_Declared to both guilds, no WarInfo;
//   - target != 0, no war of our own, the target already at war with us: the
//     war starts — _SS_War_Started to everyone and WarInfo to both guilds;
//   - a war of our own already set: dropped (the legacy logs err,dowar), so a
//     second declaration never replaces the first (issue #540, GW-08);
//   - target == 0 (/fimguerra): a mutual war is cancelled on both sides
//     (_SS_War_Canceled, WarInfo to both), a pending declaration only on ours
//     (_SS_War_declare_canceled); both guilds get the notice.
func (d *Dispatcher) doWar(w *world.World, myGuild, target uint16) {
	if myGuild == 0 {
		return
	}
	myName, targetName := d.guildName(w, myGuild), d.guildName(w, target)
	myWar := d.guildWars[myGuild]
	targetWar := d.guildWars[target]

	if target != 0 {
		switch {
		case myWar != 0:
			d.log.Info("guild war dropped: already at war", "guild", myGuild, "target", target, "current", myWar, "target_war", targetWar)
		case targetWar == myGuild:
			d.noticeAll(w, fmt.Sprintf(msgWarStarted, myName, targetName))
			d.setGuildWar(w, myGuild, target)
			d.sendWarInfoToGuilds(w, myGuild, target)
		default:
			text := fmt.Sprintf(msgWarDeclared, myName, targetName)
			d.noticeGuild(w, myGuild, text)
			d.noticeGuild(w, target, text)
			d.setGuildWar(w, myGuild, target)
		}
		return
	}

	if myWar == 0 {
		return
	}
	enemyName := d.guildName(w, myWar)
	var text string
	if d.guildWars[myWar] == myGuild {
		text = fmt.Sprintf(msgWarCanceled, myName, enemyName)
		d.setGuildWar(w, myWar, 0)
		d.setGuildWar(w, myGuild, 0)
		d.sendWarInfoToGuilds(w, myGuild, myWar)
	} else {
		text = fmt.Sprintf(msgWarDeclareCanceled, myName, enemyName)
		d.setGuildWar(w, myGuild, 0)
	}
	d.noticeGuild(w, myGuild, text)
	d.noticeGuild(w, myWar, text)
}

// doAlly ports DoAlly (Server.cpp:8636-8690). An alliance is one-directional
// and never replaced in one step: a guild without an ally declares it
// (_SS_Ally_Declared to everyone); a guild that already has one only breaks it
// (_SS_Ally_Canceled naming the current ally) and the new target is ignored,
// so a second _MSG_GuildAlly is a cancel (issue #540, AL-02). target 0 comes
// from /fimirma. Either way the guild's members get a fresh WarInfo.
func (d *Dispatcher) doAlly(w *world.World, myGuild, target uint16) {
	if myGuild == 0 {
		return
	}
	myName := d.guildName(w, myGuild)
	if ally := d.guildAllies[myGuild]; ally != 0 {
		d.noticeAll(w, fmt.Sprintf(msgAllyCanceled, myName, d.guildName(w, ally)))
		d.setGuildRelation(w, myGuild, 0, world.GuildRelationAlly)
	} else if target != 0 {
		d.noticeAll(w, fmt.Sprintf(msgAllyDeclared, myName, d.guildName(w, target)))
		d.setGuildRelation(w, myGuild, target, world.GuildRelationAlly)
	}
	d.sendWarInfoToGuilds(w, myGuild)
}

// setGuildRelation applies one relation in memory and persists it off the loop.
// The in-memory map is authoritative while the server runs (the legacy keeps
// g_pGuildWar in the TM too); a failed write is logged and heals on the next
// relation change or is lost on restart, like the other fire-and-forget guild
// writes (persistGuildMember).
func (d *Dispatcher) setGuildRelation(w *world.World, guild, target uint16, kind world.GuildRelationKind) {
	d.applyGuildRelation(guild, target, kind)
	d.persistGuildRelation(w, guild, target, kind)
}

func (d *Dispatcher) setGuildWar(w *world.World, guild, target uint16) {
	d.setGuildRelation(w, guild, target, world.GuildRelationWar)
}

func (d *Dispatcher) persistGuildRelation(w *world.World, guild, target uint16, kind world.GuildRelationKind) {
	p := w.Persistence()
	if p == nil {
		return
	}
	w.GoDetached(func() func(*world.World) {
		err := p.SetGuildRelation(context.Background(), guild, target, kind)
		return func(*world.World) {
			if err != nil {
				d.log.Warn("persist guild relation failed", "guild", guild, "target", target, "kind", kind, "err", err)
			}
		}
	})
}

// guildName is BASE_GetGuildName: the registered name, empty when unknown.
func (d *Dispatcher) guildName(w *world.World, id uint16) string {
	if id == 0 {
		return ""
	}
	gi, _ := w.GuildInfo(id)
	return gi.Name
}

// noticeAll is SendNotice (SendFunc.cpp:139-154): the text to every player in
// play, as a SendClientMessage panel.
func (d *Dispatcher) noticeAll(w *world.World, text string) {
	w.ForEachPlaying(-1, func(s *world.Session, _ *world.Entity) {
		d.sendClientMessage(w, s, text)
	})
}

// noticeGuild is SendGuildNotice (SendFunc.cpp:259-269): the text to every
// member of guild in play.
func (d *Dispatcher) noticeGuild(w *world.World, guild uint16, text string) {
	if guild == 0 {
		return
	}
	w.ForEachPlaying(-1, func(s *world.Session, e *world.Entity) {
		if e.Guild == guild {
			d.sendClientMessage(w, s, text)
		}
	})
}

// sendWarInfoToGuilds sends SendWarInfo to every member in play of any of the
// given guilds (the per-player loops of DoWar/DoAlly).
func (d *Dispatcher) sendWarInfoToGuilds(w *world.World, guilds ...uint16) {
	w.ForEachPlaying(-1, func(s *world.Session, e *world.Entity) {
		if e.Guild == 0 {
			return
		}
		for _, g := range guilds {
			if e.Guild == g {
				d.sendWarInfo(w, s, e)
				return
			}
		}
	})
}

// sendWarInfo ports SendWarInfo (SendFunc.cpp:1524-1545): Parm1 is the enemy
// guild only while the war is mutual (a one-sided declaration shows nothing),
// Parm2 the Clan of guild zone 4, Parm3 the ally.
func (d *Dispatcher) sendWarInfo(w *world.World, s *world.Session, e *world.Entity) {
	guild := e.Guild
	var war, ally uint16
	if guild != 0 {
		if enemy := d.guildWars[guild]; enemy != 0 && d.guildWars[enemy] == guild {
			war = enemy
		}
		ally = d.guildAllies[guild]
	}
	body := protocol.EncodeStandardParm3(int32(war), int32(d.guildZones[4].Clan), int32(ally))
	w.SendTo(s, protocol.Header{Type: protocol.MsgSendWarInfo, ID: protocol.IDScene}, body)
}

// msgOnlyNamedGuild is _NN_Only_Named_Guild (173).
const msgOnlyNamedGuild = "Dispon\xedvel somente para guildas com nomes."

// endGuildRelation runs /fimguerra (kind War) and /fimirma (kind Ally), the
// cancel path the client opcodes refuse (_MSG_MessageWhisper.cpp:1216-1330).
// Any guild rank may cancel, not only the leader, but the legacy demands a
// guild id in (0, 65536), GuildLevel != 0 and something in Equip[15]; anyone
// else is ignored without a word (GW-09). An unregistered guild name gets
// _NN_Only_Named_Guild (GW-10).
func (d *Dispatcher) endGuildRelation(w *world.World, s *world.Session, kind world.GuildRelationKind) {
	e := w.Entity(s.Conn)
	if e == nil || s.Mode != world.UserPlay {
		return
	}
	if e.Guild == 0 || int(e.Guild) >= maxGuildID || e.GuildLevel == 0 || e.Equip[reinoCapeSlot].Index == 0 {
		return
	}
	if d.guildName(w, e.Guild) == "" {
		d.sendClientMessage(w, s, msgOnlyNamedGuild)
		return
	}
	if kind == world.GuildRelationWar {
		d.doWar(w, e.Guild, 0)
		return
	}
	d.doAlly(w, e.Guild, 0)
}

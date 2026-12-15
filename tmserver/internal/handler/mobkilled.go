package handler

import (
	"encoding/binary"
	"fmt"

	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/level"
	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/loot"
	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/protocol"
	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/world"
)

// coinCap is the total-gold overflow guard (game-rules.md §7, MobKilled.cpp:2715).
const coinCap = 2_000_000_000

// expPanelDefaultColor is TNColor::Default from Basedef.h. The alpha byte is
// required by the unmodified client; RGB alone leaves the panel text invisible.
const expPanelDefaultColor uint32 = 0xFFCCAAFF

// Level-up effect (captura-wyd-levelup.md §7): MSG_Motion with these values is the
// client-side level-up animation/sound.
const (
	motionLevelUp     = 14
	motionLevelUpParm = 3
)

// mountLevel is _NN_Mount_Level (263, Release/TMsrv/run/Language.txt): the
// panel MobKilled.cpp:312 sends the summoner when the cria levels up.
const mountLevel = "Sua montaria cresceu."

// babyMountLevelCap is the mount-growth ceiling from MobKilled.cpp:296.
const (
	babyMountGrowthHi = 2390
	babyMountLevelCap = 100
)

// mobKilled runs the death rewards for a mob slain by a player or a player's
// summon (game-rules.md §1-2, MobKilled.cpp). This batch implements the exact
// drop rolls (gold §2.1 and per-slot item §2.2 using the real g_pDropRate table).
// The mob's Carry is its loot table.
//
// UNVERIFIED / deferred: the _MSG_CNFMobKill kill confirmation. Water Scroll regions use their dedicated
// legacy distribution below.
func (d *Dispatcher) mobKilled(w *world.World, killer, mob *world.Entity) {
	// Record the event even if a summon owner disconnected before the kill.
	// Refill auxiliaries after DespawnMob releases their population slot.
	defer d.kefraMobKilled(w, mob)
	d.kingdomKingKilled(w, mob)
	reward := killer
	if killer.Summoner != 0 {
		d.growBabyMountOnKill(w, killer, mob)
		owner := w.Entity(killer.Summoner)
		mode, ok := w.SessionMode(killer.Summoner)
		if owner == nil || !world.IsPlayer(owner.ID) || !ok || mode != world.UserPlay {
			sendDieAction(w, mob)
			w.DespawnMob(mob.ID, 1)
			d.nightmareMobKilled(w, mob)
			return
		}
		reward = owner
	}
	if d.towerKilled(w, reward, mob) {
		return
	}
	d.castleBossKilled(w, reward, mob)
	d.waterMobKilled(w, reward, mob)
	d.runeQuestMobKilled(w, reward, mob)
	// The reward target is a player, so its entity id equals its connection slot;
	// the session is needed for gold/level-up packets (nil if it disconnected).
	ks := w.Session(reward.ID)
	// Nightmare's legacy death script draws DieSay and regenerates BEFORE
	// rolling loot (MobKilled.cpp:1430,1882,2693). Keep the dying mob counted
	// until the final despawn: GenerateMob's population clamp depends on it.
	nightmareDeath := world.NightmareGenerator(int(mob.GenIndex)) >= 0
	if nightmareDeath {
		sendDieAction(w, mob)
		d.nightmareMobKilled(w, mob)
	}

	// Gold drop → reward target's coin (clamped). The new total is pushed to the target's
	// client (MSG_UpdateEtc); otherwise the gain isn't visible until relog.
	if gold := loot.GoldDrop(w.Rand(), int(mob.Level), int(mob.Coin)); gold > 0 {
		reward.Coin += int32(gold)
		if reward.Coin > coinCap {
			reward.Coin = coinCap
		}
		if ks != nil {
			d.sendEtc(w, ks, reward)
		}
	}

	// Experience → rewarder and its nearby party (grantExp). The raw total reaches the client via the attack
	// handler's MSG_Attack echo (CurrentExp); grantExp also applies any level-ups.
	// Clan 4 mobs never award EXP: the legacy wraps the whole distribution in
	// `MOB.Clan != 4` (MobKilled.cpp:402); gold and drops sit outside that gate.
	if mob.Clan != 4 && !d.grantNightmareExp(w, reward, mob) && !d.grantWaterExp(w, reward, mob) {
		d.grantExp(w, ks, reward, mob)
	}

	d.tryWorldEventDrop(w, reward)

	// Item drop: each occupied loot slot rolls against its g_pDropRate odds.
	for slot := range mob.Carry {
		it := mob.Carry[slot]
		// MobKilled.cpp only admits real droppable catalog entries here. Low
		// indices are internal/legacy objects and 454 is explicitly suppressed.
		if it.Index <= 390 || int(it.Index) >= maxItemList || it.Index == 454 {
			continue
		}
		// UNVERIFIED: killer.DropBonus (item/event bonus) → 0 placeholder.
		rate := loot.EffectiveDropRate(slot, 0, int(mob.Level))
		if loot.Drops(w.Rand(), rate) {
			if d.castleKeyDrop(w, reward, it) {
				continue
			}
			// Ordinary legacy mob loot goes through PutItem: it is delivered
			// directly to the killer's Carry and synchronized with SendItem. It is
			// not a floor object and therefore must not use CreateGroundItem.
			d.putMobDrop(w, reward, it)
		}
	}
	d.terraMisticaKill(w, ks, reward, mob)

	gen := int(mob.GenIndex)
	if w.Entity(mob.ID) != mob {
		// A rune track hook already deleted it (the Lich cleanup), and its slot
		// may hold a fresh spawn: keep only the DieSay draw.
		w.Rand().Intn(4)
	} else {
		if !nightmareDeath {
			sendDieAction(w, mob)
		}

		// Despawn: tell in-view clients the mob died (RemoveMob, type 1 = death) and
		// free its grid cell + entity slot, so the corpse disappears and it can't be
		// retargeted. Without this the client keeps rendering the dead mob.
		w.DespawnMob(mob.ID, 1)
	}
	d.runeQuestMobRemoved(w, reward, gen)
}

// putMobDrop mirrors legacy PutItem for common mob loot. A full accessible Carry
// loses the rolled item and gets the same _NN_You_Have_No_Space_To_Trade panel
// (Server.cpp:1082 SendClientMessage); there is no fallback to the ground.
func (d *Dispatcher) putMobDrop(w *world.World, reward *world.Entity, it world.Item) bool {
	if reward == nil {
		return false
	}
	slot := firstEmptyAccessibleCarry(reward)
	if slot < 0 {
		if s := w.Session(reward.ID); s != nil {
			d.sendClientMessage(w, s, noSpaceToTrade)
		}
		return false
	}
	reward.Carry[slot] = it
	if s := w.Session(reward.ID); s != nil {
		d.sendSlot(w, s, world.ItemPlaceCarry, slot, it)
	}
	return true
}

func (d *Dispatcher) growBabyMountOnKill(w *world.World, killer, mob *world.Entity) {
	if !babyMountKillEligible(killer, mob) {
		return
	}
	owner := w.Entity(killer.Summoner)
	if owner == nil {
		return
	}
	if m, ok := w.SessionMode(owner.ID); !ok || m != world.UserPlay {
		return
	}
	mount := &owner.Equip[mountEquipSlot]
	changed, leveled := applyBabyMountKill(mount, int(mob.Level))
	if !changed {
		return
	}
	if s := w.Session(owner.ID); s != nil {
		if leveled {
			d.sendClientMessage(w, s, mountLevel) // issue #545
		}
		d.sendSlot(w, s, world.ItemPlaceEquip, mountEquipSlot, *mount)
	}
}

func babyMountKillEligible(killer, mob *world.Entity) bool {
	return killer != nil &&
		mob != nil &&
		killer.ID >= world.MaxUser &&
		killer.Clan == summonClan &&
		killer.Summoner > 0 &&
		killer.Summoner < world.MaxUser &&
		killer.EquipVisual[0] >= babyMountFaceLo &&
		killer.EquipVisual[0] <= babyMountFaceHi &&
		!world.IsPlayer(mob.ID) &&
		mob.Clan != summonClan
}

func applyBabyMountKill(mount *world.Item, mobLevel int) (changed, leveled bool) {
	if mount == nil || mount.Index < babyMountLo || mount.Index >= babyMountGrowthHi {
		return false, false
	}
	xp := mount.Effects[1].Effect
	if int(xp) >= mobLevel || xp >= babyMountLevelCap {
		return false, false
	}
	growth := mount.Effects[2].Value + 1
	if growth < babyMountGrowthThreshold(*mount) {
		mount.Effects[2].Value = growth
		return true, false
	}
	mount.Effects[2].Value = 1
	mount.Effects[1].Effect = xp + 1
	return true, true
}

func babyMountGrowthThreshold(mount world.Item) uint8 {
	xp := mount.Effects[1].Effect
	switch mount.Index {
	case 2330:
		return xp + 25
	case 2331:
		return xp + 35
	case 2332:
		return xp + 45
	case 2333:
		return xp + 55
	case 2334:
		return xp + 65
	case 2335:
		return xp + 75
	default:
		return xp + 100
	}
}

func sendDieAction(w *world.World, mob *world.Entity) {
	if mob == nil {
		return
	}
	say := w.Rand().Intn(4) // MobKilled.cpp draws DieSay after rewards, before DeleteMob.
	gen := w.GeneratorAt(int(mob.GenIndex))
	if gen == nil || mob.Leader != 0 || gen.DieAction[say] == "" {
		return
	}
	sendMobChat(w, mob.ID, gen.DieAction[say])
}

// grantExp awards general-field PvE experience to the killer and applies any resulting
// level-ups (captura-wyd-levelup.md, CMob::CheckGetLevel). The gain is
// GetExpApply-scaled by the attacker↔target level ratio; the total is clamped to
// the curve ceiling. Each level raises MaxHp/MaxMp by the per-class increment,
// refills HP/MP, and recomputes the free attribute points (BASE_GetBonusScorePoint
// — idempotent from level+stats, so it need not be persisted). On a level gain the
// killer's client gets a fresh score and the level-up effect, with the effect also
// shown to in-view players.
//
// The reward is shared with the killer's party (MobKilled.cpp:405-436,1272):
// every member alive and within HALFGRID of the killer earns a full share rated
// at its own level and tier, capped by the killer's GetExpApply and boosted by
// the killer's item bonus (level.PartyExpReward). Members are visited in the
// legacy order — the leader's PartyList, then the leader — which only orders
// the packets: this branch draws no rand().
//
// UNVERIFIED / deferred: the per-level reward items (DoItemLevel) and the
// DayLog/Hold banking (:1386-1408).
func (d *Dispatcher) grantExp(w *world.World, ks *world.Session, killer, mob *world.Entity) {
	// UNK_3 gate (:411-419): the attacker's ClassMaster must be 1..MAX_PARTY,
	// which every real tier (1..5) satisfies.
	if killer.ClassMaster == 0 || int(killer.ClassMaster) > world.MaxParty {
		return
	}
	// A quest-locked Arch/Celestial killer gets 0 from GetExpApply, so eMob —
	// and with it every member's share — is 0 (GetFunc.cpp:1030-1047).
	if archExpLocked(killer) || celestialExpLocked(killer) {
		return
	}
	killerCap := level.KillerExpCap(mob.Exp, killer.Level, mob.Level, killer.ClassMaster, d.expEvents)
	bonus := d.expBonus(killer)
	for _, r := range partyExpRecipients(w, ks, killer) {
		if r.e.HP <= 0 || archExpLocked(r.e) || celestialExpLocked(r.e) {
			continue
		}
		var gain int64
		if d.trainingFieldBonus(w, r.e, mob) {
			gain = level.PartyTrainingFieldExpReward(mob.Exp, r.e.Level, mob.Level, r.e.ClassMaster, killerCap, bonus, d.fieldExp)
		} else {
			gain = level.PartyExpReward(mob.Exp, r.e.Level, mob.Level, r.e.ClassMaster, killerCap, bonus, d.expEvents)
		}
		d.applyMobExp(w, r.s, r.e, gain)
	}
}

// partyExpRange is HALFGRIDX/HALFGRIDY (Basedef.h): a member shares the kill
// only while its position is within ±16 tiles of the killer on both axes
// (MobKilled.cpp:1272).
const partyExpRange = 16

type expRecipient struct {
	e *world.Entity
	s *world.Session // nil for a detached killer; packets are then skipped
}

// partyExpRecipients lists who may share a general-field kill, in the legacy
// loop order (MobKilled.cpp:436-442): the leader's PartyList slots, then the
// leader. Members other than the killer must be connected players in play and
// within partyExpRange of the killer; summons parked in the PartyList are not
// players and are skipped. Alive/lock checks stay with the caller.
//
// The legacy skips id 0 (`party > 0`) because 0 marks an empty PartyList slot;
// the killer is appended if the walk never reached it (slot 0, or a stale
// party link) so a kill never pays less than the solo reward.
func partyExpRecipients(w *world.World, ks *world.Session, killer *world.Entity) []expRecipient {
	leader := killer
	if killer.Leader > 0 {
		if le := w.Entity(killer.Leader); le != nil && world.IsPlayer(le.ID) {
			leader = le
		}
	}
	ids := make([]int, 0, world.MaxParty+1)
	for _, id := range leader.PartyList {
		if id > 0 {
			ids = append(ids, id)
		}
	}
	ids = append(ids, leader.ID)

	out := make([]expRecipient, 0, len(ids))
	seen := make(map[int]bool, len(ids))
	for _, id := range ids {
		if !world.IsPlayer(id) || seen[id] {
			continue
		}
		seen[id] = true
		if id == killer.ID {
			out = append(out, expRecipient{e: killer, s: ks})
			continue
		}
		e, s := w.Entity(id), w.Session(id)
		if e == nil || s == nil || s.Mode != world.UserPlay || !withinPartyExpRange(killer, e) {
			continue
		}
		out = append(out, expRecipient{e: e, s: s})
	}
	if !seen[killer.ID] {
		out = append(out, expRecipient{e: killer, s: ks})
	}
	return out
}

func withinPartyExpRange(killer, e *world.Entity) bool {
	dx, dy := int(e.X)-int(killer.X), int(e.Y)-int(killer.Y)
	return dx >= -partyExpRange && dx <= partyExpRange && dy >= -partyExpRange && dy <= partyExpRange
}

// trainingFieldTopLevel is the first stored level the training grounds refuse
// (_MSG_Action.cpp:215 blocks Level >= 35, i.e. displayed 36+); the field bonus
// stops at the same edge.
const trainingFieldTopLevel = 35

// trainingFieldBonus reports whether a kill earns the training-grounds EXP
// multiplier (issue #383): the mob came from a generator on an AttributeMap
// 0x80 cell and the killer is a mortal the field still admits.
func (d *Dispatcher) trainingFieldBonus(w *world.World, killer, mob *world.Entity) bool {
	if d.fieldExp <= 0 || killer.ClassMaster != classMasterMortal || killer.Level >= trainingFieldTopLevel {
		return false
	}
	gen := w.GeneratorAt(int(mob.GenIndex))
	return gen != nil && gen.TrainingField
}

// applyMobExp applies an already calculated PvE reward without recalculating bonuses.
func (d *Dispatcher) applyMobExp(w *world.World, ks *world.Session, killer *world.Entity, gain int64) {
	if archExpLocked(killer) {
		return
	}
	if gain <= 0 {
		return
	}
	previousExp := killer.Exp
	killer.Exp += gain
	if killer.Exp > level.MaxExp {
		killer.Exp = level.MaxExp
	}
	if applied := killer.Exp - previousExp; applied > 0 && ks != nil {
		body := protocol.EncodeExpPanelBody(fmt.Sprintf("+%d de EXP", applied), expPanelDefaultColor)
		w.Send(ks, protocol.MsgExpPanel, body)
	}

	// A player attack carries the post-kill EXP in its authoritative attack
	// echo. Summon kills do not produce that owner attack echo, so refresh the
	// complete etc state here when the reward did not cross a level boundary.
	// Level-up handling already sends MSG_UpdateEtc with the new score fields.
	if applied := killer.Exp - previousExp; applied > 0 {
		if !d.applyLevelUps(w, ks, killer) && ks != nil {
			d.sendEtc(w, ks, killer)
		}
	}
}

// grantDirectExp awards a fixed, already-calculated amount. Quest rewards must
// not pass through monster level scaling, equipment bonuses, or EXP events.
func (d *Dispatcher) grantDirectExp(w *world.World, s *world.Session, e *world.Entity, gain int64) int64 {
	if archExpLocked(e) {
		return 0
	}
	if gain <= 0 {
		return 0
	}
	previous := e.Exp
	e.Exp += gain
	if e.Exp > level.MaxExp {
		e.Exp = level.MaxExp
	}
	applied := e.Exp - previous
	if applied <= 0 || s == nil {
		return applied
	}
	w.Send(s, protocol.MsgExpPanel, protocol.EncodeExpPanelBody(fmt.Sprintf("+%d de EXP", applied), expPanelDefaultColor))
	if !d.applyLevelUps(w, s, e) {
		d.sendEtc(w, s, e)
	}
	motion := protocol.EncodeMotion(motionLevelUp, motionLevelUpParm)
	w.Send(s, protocol.MsgMotion, motion)
	w.BroadcastInView(e.ID, protocol.MsgMotion, motion)
	return applied
}

// archExpLocked uses >= so characters that bypassed a lock before issue #327
// cannot keep progressing until Lindy completes their missing unlocks.
func archExpLocked(e *world.Entity) bool {
	return e.ClassMaster == classMasterArch && ((e.Level >= 354 && e.ArchLv355 == 0) || (e.Level >= 369 && e.ArchLv370 == 0))
}

// celestialExpLocked is GetExpApply's CELESTIAL quest gate (GetFunc.cpp:1040-1047):
// a plain CELESTIAL at level 39+ without the Lv40 unlock, or 89+ without Lv90,
// earns no kill EXP at all (not just a blocked level-up). CELESTIALCS/SCELESTIAL
// are not gated there.
func celestialExpLocked(e *world.Entity) bool {
	return e.ClassMaster == classMasterCelestial &&
		((e.Level >= 39 && e.CelLv40 == 0) || (e.Level >= 89 && e.CelLv90 == 0))
}

// isCelestialTier reports whether the tier rides the Celestial curve (g_pNextLevel_2)
// and cap (MAX_CLEVEL): CELESTIAL/CELESTIALCS/SCELESTIAL (CMob.cpp:1085).
func isCelestialTier(classMaster uint8) bool {
	return classMaster == classMasterCelestial ||
		classMaster == classMasterCelestialCS ||
		classMaster == classMasterSCelestial
}

// applyLevelUps ports CMob::CheckGetLevel after Exp has already been raised to the
// desired total. It is tier-aware: Mortal/Arch ride g_pNextLevel to MAX_LEVEL and
// gain skill/special points per level; Celestial tiers ride g_pNextLevel_2 to
// MAX_CLEVEL, gain only AC + attribute points, and stay gated at levels 40/90 until
// /destravar40 and /destravar90 set the flags (CMob.cpp:1107, 1121-1151). Shared by
// kill EXP, quest EXP, Ehre and the Celestial reset; each level reached also
// runs SetCircletSubGod, as the legacy does after CheckGetLevel returns 4
// (SendFunc.cpp:1039, _MSG_UseItem.cpp:2393/2431/2471/3599,
// _MSG_CombineItemEhre.cpp:165).
func (d *Dispatcher) applyLevelUps(w *world.World, s *world.Session, e *world.Entity) bool {
	return d.levelUps(w, s, e, true)
}

// applyLevelUpsWithoutCirclet is applyLevelUps for the legacy level checks that
// never call SetCircletSubGod: Poeira de Fada (_MSG_UseItem.cpp:1019/1036),
// the attacker's own check after a heal (_MSG_Attack.cpp:1764) and the GM exp
// command (imple.cpp:159). A Sub-Celestial that reaches 120/150/180/199 there
// keeps its AddNNN flag at 0 and, since the add only fires at that exact level,
// never gets that diadem add (issue #409).
func (d *Dispatcher) applyLevelUpsWithoutCirclet(w *world.World, s *world.Session, e *world.Entity) bool {
	return d.levelUps(w, s, e, false)
}

func (d *Dispatcher) levelUps(w *world.World, s *world.Session, e *world.Entity, circlet bool) bool {
	gained := int32(0) // levels actually crossed — the Chaos Point grant below is per level
	celestial := isCelestialTier(e.ClassMaster)
	levelCap := level.MaxLevelForTier(e.ClassMaster)
	for e.Level < levelCap && e.Exp >= level.NextLevelExpTier(e.Level, e.ClassMaster) {
		if archExpLocked(e) {
			break
		}
		// Celestial quest gates: the 40/90 caps stay locked until /destravar40 and
		// /destravar90 set the flags. At the gate CheckGetLevel returns 0 without
		// leveling (CMob.cpp:1107), so stop the loop here.
		if celestial && ((e.Level == 39 && e.CelLv40 == 0) || (e.Level == 89 && e.CelLv90 == 0)) {
			break
		}
		e.Level++
		// The HP/MP increments belong to the BaseScore (CMob.cpp:1116) — writing
		// only the live MaxHP would be undone by the next refreshScore (= base +
		// equip).
		e.BaseMaxHP = addClamp(e.BaseMaxHP, level.IncHP(e.Class), level.MaxHPCap)
		e.BaseMaxMP = addClamp(e.BaseMaxMP, level.IncMP(e.Class), level.MaxMPCap)
		// +1 AC per level for every tier (CMob.cpp:1133,1145,1150). This keeps the
		// live value right for the rest of the session; playerBaseAC rebuilds the
		// same total from the (now higher) level on the next login.
		e.BaseAC++
		// SkillBonus +3/level (+4 from 200) and SpecialBonus +2/level are Mortal/Arch
		// grants only; Celestial tiers grant AC + attribute points and nothing else
		// (CMob.cpp:1121-1151).
		if !celestial {
			if e.Level >= 200 {
				e.SkillBonus += 4
			} else {
				e.SkillBonus += 3
			}
			e.SpecialBonus += 2
		}
		// The legacy levels once per CheckGetLevel and runs SetCircletSubGod
		// after each one, so check every level crossed, not only the last.
		if circlet {
			d.setCircletSubGod(w, s, e)
		}
		gained++
	}
	if gained == 0 {
		return false
	}
	// BASE_GetBonusScorePoint reads the equipment-free BaseScore attributes: it
	// derives "points already spent" as (attr − class base). The live e.Str/e.Int/…
	// are CurrentScore (base + equipment), so feeding them here over-counts the spend
	// by whatever the gear adds and drives the grant to 0 — the "no points on level-up"
	// bug for any character wearing attribute gear. Use the allocated BaseScore.
	e.ScoreBonus = scoreBonusFor(e)
	d.refreshScore(e)             // fold the base HP/MP gains into the live score
	e.HP, e.MP = e.MaxHP, e.MaxMP // full heal on level-up

	// Visible level-up: a fresh score window (own attributes) + the etc packet that
	// carries the new ScoreBonus (free attribute points) — UpdateScore does NOT carry
	// it, so without SendEtc the client never shows the points gained. Plus the
	// level-up sparkle to the killer and everyone who can see it.
	motion := protocol.EncodeMotion(motionLevelUp, motionLevelUpParm)
	if s != nil {
		d.sendScore(w, s, e)
		d.sendEtc(w, s, e)
		w.Send(s, protocol.MsgMotion, motion)
	}
	w.BroadcastInView(e.ID, protocol.MsgMotion, motion)

	// Chaos Points paid back for the levels just gained (issue #279). Last on
	// purpose: it can emit a CreateMob that recolors the nick, which must land
	// after the score/etc refresh above, not in the middle of it.
	d.grantLevelUpPKPoint(w, s, e, gained)
	return true
}

// addClamp returns v+inc clamped to [0, limit], avoiding int32 overflow.
func addClamp(v, inc, limit int32) int32 {
	sum := int64(v) + int64(inc)
	if sum > int64(limit) {
		return limit
	}
	if sum < 0 {
		return 0
	}
	return int32(sum)
}

// Terra Mistica step 2 (MobKilled.cpp:2909-2921): after the loot rolls, a
// kill of a face-239/241 mob has a 1-in-20 chance to move the reward target's
// flag 1 -> 2. The legacy short-circuits the face test before rand(), so
// other mobs draw nothing; the roll happens whatever the flag is.
const (
	terraMisticaMissionFlag = 1
	terraMisticaFaceA       = 239
	terraMisticaFaceB       = 241
	terraMisticaKillOdds    = 20

	// mobFaceOffset is STRUCT_MOB.Equip[0].sIndex in the 816-byte template.
	mobFaceOffset = 140
)

// msgWatchingTownSuccess is Language.txt _NN_Watching_Town_Success (4), in Windows-1252.
const msgWatchingTownSuccess = "Quest: Voc\xea aprova a prote\xe7\xe3o da cidade."

// mobFace returns the mob's Equip[0].sIndex from its template. EquipVisual
// carries the refine overlay, so the raw template is the faithful source.
func mobFace(mob *world.Entity) int {
	if len(mob.Template) < mobFaceOffset+2 {
		return 0
	}
	return int(binary.LittleEndian.Uint16(mob.Template[mobFaceOffset:]))
}

func (d *Dispatcher) terraMisticaKill(w *world.World, ks *world.Session, reward, mob *world.Entity) {
	if !world.IsPlayer(reward.ID) {
		return
	}
	if face := mobFace(mob); face != terraMisticaFaceA && face != terraMisticaFaceB {
		return
	}
	if w.Rand().Intn(terraMisticaKillOdds) != 0 || reward.TerraMistica != terraMisticaMissionFlag {
		return
	}
	reward.TerraMistica = terraMisticaRewardFlag
	if ks == nil {
		return
	}
	d.sendClientMessage(w, ks, msgWatchingTownSuccess)
	// Persist off the loop, like amuMistico and exploitLeader.
	w.SaveCharacterThen(ks, func(*world.World, *world.Session) {})
	d.log.Info("terra mistica mission", "conn", ks.Conn, "name", reward.Name)
}

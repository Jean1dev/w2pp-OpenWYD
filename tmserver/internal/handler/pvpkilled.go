package handler

import (
	"fmt"

	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/level"
	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/world"
)

// Kill-streak clamps (GetFunc.cpp SetCurKill/SetTotKill).
const (
	maxCurKill = 200
	maxTotKill = 32767
)

// pkPointMin/pkPointMax are the legacy SetPKPoint clamp bounds (GetFunc.cpp:
// value<1→1, value>150→150); 0 is reserved to mean "never persisted" (see
// completeCharacterLogin).
const (
	pkPointMin uint8 = 1
	pkPointMax uint8 = 150
)

// pvpKilled runs the death penalties for a player slain by another player
// (MobKilled.cpp "#pragma region PvP", issue #210). This is a straight-line port
// of the reliably-extractable formulas only — MobKilled.cpp's actual PvP branch
// is riddled with what looks like a decompiler artifact (an orphaned, brace-less
// `if` on a coordinate check that appears to swallow the entire arena/exp/
// CurKill block), so this mirrors mobKilled's clean linear style instead of
// replicating that control flow.
//
// Geography (issue #421): a death inside a city or a guild war area (victim's
// position, BASE_GetArena/BASE_GetVillage) takes the legacy arena branch — the
// victim keeps their EXP and gets _NN_In_Arena_No_Exp_Loss, and the killer pays
// the arena CP rate (pvpLostPkZone). Everywhere else takes the field branch.
// The orphaned `if (killed_x == 1 && killed_y == 31)` sets ZoneUnk (its body was
// lost in decompilation), so a death on map block (1,31) — the duel arena —
// takes the arena branch too (mapPKZone, issue #427).
//
// Deferred/UNVERIFIED (documented, not ported — see the plan for issue #210):
//   - Castle-siege/RvR-Tower AtWar bypasses — those systems are themselves
//     UNVERIFIED (tmserver/internal/war/tower.go); only the guild-war bypass is
//     implemented (guildsAtWar).
//   - SameClan's RvR-area respawn (MobKilled.cpp:3296-3311: a Clan 7/8 victim
//     inside x 1017-1290, y 1911-2183 is teleported to its base with 2 HP and
//     scores g_pRvrWar.Points) — the RvR war is not modeled; the rest of
//     SameClan (opposite kingdoms, issue #494) is ported.
//   - #ifdef PKDrop item-loss-on-death — disabled in the reference build
//     (Basedef.h:89, `//#define PKDrop`); intentionally not ported.
//   - extra.Hold/DEADPOINT banked-EXP-loss indirection — no analogue anywhere in
//     this codebase; the victim's EXP loss below is an IMMEDIATE deduction
//     instead (documented divergence in intent vs. mechanism).
func (d *Dispatcher) pvpKilled(w *world.World, killer, victim *world.Entity) {
	ks := w.Session(killer.ID)
	vs := w.Session(victim.ID)
	sameClan := oppositeKingdoms(killer.Clan, victim.Clan)
	inZone := world.PvPZone(victim.X, victim.Y) || mapPKZone(victim.X, victim.Y)
	if inZone {
		d.pvpKilledInZone(w, ks, vs, killer, victim)
	} else {
		d.pvpKilledInField(w, ks, vs, killer, victim, sameClan)
	}

	// Kill-streak bookkeeping. The arena branch's brace-less
	// `if (SameClan) SetCurKill(target, 0); else ++killer_curkill;`
	// (MobKilled.cpp:3202-3206) means an opposite-kingdom arena kill resets the
	// victim but does not grow the killer's streak; the field SameClan branch
	// grows it (:3268-3275). Outside SameClan the legacy field branch leaves the
	// streaks alone, but this port keeps the always-count behavior (issue #210).
	if (!inZone || !sameClan) && killer.CurKill < maxCurKill {
		killer.CurKill++
	}
	if killer.TotKill < maxTotKill {
		killer.TotKill++
	}
	victim.CurKill = 0

	if ks != nil {
		d.broadcastPKState(w, ks, killer)
	}
	if vs != nil {
		d.broadcastPKState(w, vs, victim)
	}
	d.playerDeathAftermath(w, victim)
}

// mapPKZone reports whether (x,y) lies on map block (1,31), the legacy ZoneUnk
// (MobKilled.cpp:3095 `killed_x = TargetX / 128`, :3131). Read literally, the
// body-less `if` would nest the whole arena block inside (1,31) and silence
// Armia's arena too; the adopted reading is that (1,31) sets ZoneUnk, which the
// duel arena (x 142–195, y 4007–4082) falls inside entirely.
func mapPKZone(x, y int16) bool {
	return x/128 == 1 && y/128 == 31
}

// pvpKilledInZone is the legacy arena branch (MobKilled.cpp:3131-3228): no EXP
// loss, no victim PKPoint recovery, and — unless the victim was already Guilty —
// the killer loses CP at the arena rate, announced with _DD_PKPointMinus even
// when the loss rounds to 0 (the legacy sends it inside `if (!killed_guilty)`).
// The arena branch does not consult AtWar.
func (d *Dispatcher) pvpKilledInZone(w *world.World, ks, vs *world.Session, killer, victim *world.Entity) {
	if vs != nil {
		d.sendClientMessage(w, vs, inArenaNoExpLoss)
	}
	if pkGuilty(victim) {
		return
	}
	lost := pvpLostPkZone(victim.PKPoint)
	killer.PKPoint = clampPKPoint(int(killer.PKPoint) + lost)
	if ks != nil {
		// The legacy prints the negative Lostpk as-is ("Menos_-9").
		d.sendClientMessage(w, ks, fmt.Sprintf(pkPointMinus, int(killer.PKPoint)-75, lost))
	}
}

// pvpKilledInField is the open-field branch: EXP loss for the victim, the
// field CP rate for the killer, and the victim's PKPoint recovery. sameClan
// (opposite kingdoms, oppositeKingdoms) swaps in the legacy SameClan branch:
// the victim's streak inflates the EXP loss and the killer pays the /-20 rate.
func (d *Dispatcher) pvpKilledInField(w *world.World, ks, vs *world.Session, killer, victim *world.Entity, sameClan bool) {
	atWar := d.guildsAtWar(killer.Guild, victim.Guild)

	// victim.CurKill is still the pre-death streak here (killed_curkill is read
	// before any SetCurKill, MobKilled.cpp:3084).
	base := pvpExpLoss(victim.Level, victim.ClassMaster, victim.PKPoint)
	if loss := pvpFieldExpLoss(base, victim.CurKill, sameClan); loss > 0 {
		victim.Exp -= loss
		if victim.Exp < 0 {
			victim.Exp = 0
		}
		if vs != nil {
			d.sendChatText(w, vs, fmt.Sprintf("Voce perdeu %d pontos de experiencia", loss))
		}
	}

	switch {
	case sameClan:
		// MobKilled.cpp:3278-3293: the kingdom-war rate (/-20, like the arena)
		// and _DD_PKPointMinus sent even when the loss rounds to 0, with the
		// negative Lostpk printed as-is. No cape multiplier in this branch.
		if !atWar && !pkGuilty(victim) {
			lost := pvpLostPkZone(victim.PKPoint)
			killer.PKPoint = clampPKPoint(int(killer.PKPoint) + lost)
			if ks != nil {
				d.sendClientMessage(w, ks, fmt.Sprintf(pkPointMinus, int(killer.PKPoint)-75, lost))
			}
		}
	default:
		cape := pkCapeTriples(killer) || pkCapeTriples(victim)
		if lost := pvpLostPk(victim.PKPoint, pkGuilty(victim), atWar, cape); lost != 0 {
			killer.PKPoint = clampPKPoint(int(killer.PKPoint) + lost)
			if ks != nil {
				d.sendChatText(w, ks, notifyPKPointDelta(killer.PKPoint, lost))
			}
		}
	}
	if victim.PKPoint < pkPointNeutral && !atWar {
		victim.PKPoint++
		if vs != nil {
			d.sendChatText(w, vs, notifyPKPointDelta(victim.PKPoint, 1))
		}
	}
}

// pvpExpLoss is the victim's EXP loss on a PvP death (MobKilled.cpp "Lose EXP"
// region): a tiered per-level divisor of the exp span between the victim's
// current and next level, scaled by how chaotic the victim already was, then a
// flat /6.
func pvpExpLoss(victimLevel int32, victimClassMaster uint8, victimPKPoint uint8) int64 {
	// The FREEEXP gate covers PvP deaths too (MobKilled.cpp:3248, issue #492).
	if freeExpProtected(victimLevel, victimClassMaster) {
		return 0
	}
	nextExp := level.NextLevelExpTier(victimLevel, victimClassMaster)
	curExp := level.NextLevelExpTier(victimLevel-1, victimClassMaster)
	alpha := nextExp - curExp
	delta := alpha / 20
	switch {
	case victimLevel >= 250:
		delta = alpha / 100
	case victimLevel >= 200:
		delta = alpha / 85
	case victimLevel >= 150:
		delta = alpha / 70
	case victimLevel >= 100:
		delta = alpha / 55
	case victimLevel >= 90:
		delta = alpha / 50
	case victimLevel >= 80:
		delta = alpha / 45
	case victimLevel >= 70:
		delta = alpha / 40
	case victimLevel >= 60:
		delta = alpha / 35
	case victimLevel >= 50:
		delta = alpha / 30
	case victimLevel >= 40:
		delta = alpha / 25
	case victimLevel >= 30:
		delta = alpha / 22
	}
	if delta < 0 {
		delta = 0
	}
	if delta > 150000 {
		delta = 150000
	}
	if victimPKPoint > 10 && victimPKPoint <= 25 {
		delta *= 3
	} else {
		delta *= 5
	}
	return delta / 6
}

// pvpLostPk is the killer's PKPoint change for landing a PvP kill
// (MobKilled.cpp:3316-3334, "PK Drop - CP"): scaled by how chaotic the victim
// already was, clamped to [-9,0], and zeroed entirely against an already-guilty
// victim or during a guild war. cape is the 548/549 rule (pkCapeTriples): the
// legacy multiplies by 3 AFTER the clamp (:3329-3330), so the floor becomes -27.
func pvpLostPk(victimPKPoint uint8, victimGuilty, atWar, cape bool) int {
	if victimGuilty || atWar {
		return 0
	}
	lost := clampLostPk(3 * int(victimPKPoint) / -25)
	if cape {
		lost *= 3
	}
	return lost
}

// pkCapeTriples reports whether e wears cape 548 or 549 in Equip[15] — the
// neutral (kingdom-less) capes the King later converts (kingdomCapeTarget).
// Either the killer or the victim wearing one triples the field CP loss
// (MobKilled.cpp:3329).
func pkCapeTriples(e *world.Entity) bool {
	idx := e.Equip[capeEquipSlot].Index
	return idx == 548 || idx == 549
}

// oppositeKingdoms is the legacy SameClan flag (MobKilled.cpp:3107-3108): set
// only when one side is Clan 7 (Hekalotia) and the other Clan 8 (Akelonia) —
// despite its name, a kill across kingdoms, not within one.
func oppositeKingdoms(a, b uint8) bool {
	return a == clanHekalotia && b == clanAkelonia || a == clanAkelonia && b == clanHekalotia
}

// pvpFieldExpLoss finishes the field EXP loss from pvpExpLoss's base
// (MobKilled.cpp:3238-3245): a SameClan kill adds a quarter of the loss per
// point of the victim's kill streak, then the loss is capped at 30000.
func pvpFieldExpLoss(base int64, victimCurKill uint8, sameClan bool) int64 {
	if sameClan {
		base += int64(victimCurKill) * base / 4
	}
	if base > 30000 {
		base = 30000
	}
	if base < 0 {
		base = 0
	}
	return base
}

// pvpLostPkZone is the killer's PKPoint change for a kill inside a city or a
// guild war area (MobKilled.cpp arena branch): the /-20 rate instead of the
// field's /-25, clamped to [-9,0]. The Guilty check is the caller's.
func pvpLostPkZone(victimPKPoint uint8) int {
	return clampLostPk(3 * int(victimPKPoint) / -20)
}

func clampLostPk(lost int) int {
	if lost < -9 {
		lost = -9
	}
	if lost > 0 {
		lost = 0
	}
	return lost
}

// clampPKPoint enforces the legacy SetPKPoint write bounds (GetFunc.cpp:
// [1,150]) — 0 is reserved to mean "never persisted" elsewhere in this code, so
// arithmetic must never produce it.
func clampPKPoint(v int) uint8 {
	if v < int(pkPointMin) {
		return pkPointMin
	}
	if v > int(pkPointMax) {
		return pkPointMax
	}
	return uint8(v)
}

// guildsAtWar reports mutual guild war (the only AtWar bypass implemented;
// MobKilled.cpp:3113-3125's guild-war check), mirroring the legacy double-check
// against d.guildWars (guild_state.go).
func (d *Dispatcher) guildsAtWar(a, b uint16) bool {
	if a == 0 || b == 0 {
		return false
	}
	return d.guildWars[a] == b && d.guildWars[b] == a
}

package handler

import (
	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/content"
	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/protocol"
	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/world"
)

// eighthSkillCoin is the gold price of the exclusive 8th skill of a tree
// (_MSG_ApplyBonus.cpp: 50M regardless of tier).
const eighthSkillCoin = 50_000_000

// deriveSkillBonus recomputes the free skill points from level and the learned
// mask — SkillBonus is DERIVED, not persisted (BASE_GetBonusSkillPoint,
// Basedef.cpp:850, called on character load): level*3 (+1/level past 199,
// +9 once the Pílula do Poder Mágico was taken — QuestInfo.Mortal.PilulaOrc,
// Basedef.cpp:865-868, issue #404) minus the SkillPoint cost of every learned
// class skill (bits 0-23; the Sephira bits 24-31 are book-taught and cost
// nothing). The tier adders are Basedef.cpp:854-858: ARCH +112, and +1500
// for every tier that is neither ARCH nor MORTAL (the Celestial tiers) — without
// them a fresh Celestial (Level 0) read 0 skill points (issue #433).
// A negative rest clamps to 0 (the legacy would wrap an unsigned field).
// celestialSkillBonus is the Celestial-tier skill point adder of
// BASE_GetBonusSkillPoint (Basedef.cpp:857-858) and the flat budget the learn
// gate uses for those tiers (_MSG_ApplyBonus.cpp:146-147).
const celestialSkillBonus = 1500

// isMortalOrArch reports whether the tier keeps the item level requirement on
// skill learning (_MSG_ApplyBonus.cpp:192). 0 is a pre-persistence row, Mortal.
func isMortalOrArch(classMaster uint8) bool {
	return classMaster == classMasterMortal || classMaster == classMasterArch || classMaster == 0
}

func (d *Dispatcher) deriveSkillBonus(e *world.Entity) {
	if d.spells == nil {
		e.SkillBonus = 0
		return
	}
	per := int(e.Level) * 3
	switch e.ClassMaster {
	case classMasterArch:
		per += 112
	case classMasterMortal, 0: // 0 = pre-persistence rows, treated as Mortal
	default:
		per += celestialSkillBonus
	}
	if mod := int(e.Level) - 199; mod > 0 {
		per += mod
	}
	if e.PilulaOrc != 0 {
		per += pilulaOrcSkillBonus
	}
	spent := 0
	for j := 0; j < content.MaxSkill; j++ {
		if e.LearnedSkill&(1<<j) == 0 {
			continue
		}
		if sp, ok := d.spells.Get(int(e.Class)*content.MaxSkill + j); ok {
			spent += sp.SkillPoint
		}
	}
	rest := per - spent
	if rest < 0 {
		rest = 0
	}
	e.SkillBonus = uint16(rest)
}

// learnSkill is ApplyBonus BonusType==2 (_MSG_ApplyBonus.cpp:131-249): learn the
// skill g_pItemList index Detail (5000+idx) from a class-master NPC (TargetID).
// Runs in the loop goroutine.
func (d *Dispatcher) learnSkill(w *world.World, s *world.Session, e *world.Entity, detail int, targetID int) {
	if d.spells == nil || detail < 5000 || detail > 5095 {
		return
	}
	if targetID < world.MaxUser || targetID >= world.MaxMob {
		return // learn requests must come through an NPC
	}
	skillclass := (detail - 5000) / content.MaxSkill
	skillpos := (detail - 5000) % content.MaxSkill
	if int(e.Class) != skillclass {
		d.notify(w, s, NoticeOtherClassSkill)
		return
	}
	sp, ok := d.spells.Get(skillpos + content.MaxSkill*skillclass)
	if !ok {
		return
	}
	// The Celestial tiers check the cost against a flat 1500 instead of the
	// live SkillBonus (_MSG_ApplyBonus.cpp:144-147).
	mySkillBonus := int(e.SkillBonus)
	if isCelestialTier(e.ClassMaster) {
		mySkillBonus = celestialSkillBonus
	}
	if sp.SkillPoint > mySkillBonus {
		d.notify(w, s, NoticeNotEnoughSkillPoint)
		return
	}
	isEighth := skillpos == 7 || skillpos == 15 || skillpos == 23
	if isEighth {
		// The 8th skill of each tree is exclusive: only one of the three, only
		// after the tree's 7 previous skills, and it costs 50M gold on top.
		if e.LearnedSkill&(1<<7|1<<15|1<<23) != 0 {
			d.notify(w, s, NoticeOnlyOneEighthSkill)
			return
		}
		learned := 0
		for i := 1; i <= 7; i++ {
			if e.LearnedSkill&(1<<(skillpos-i)) != 0 {
				learned++
			}
		}
		if learned != 7 {
			d.notify(w, s, NoticeLearnPrereq)
			return
		}
		if e.Coin < eighthSkillCoin {
			d.notify(w, s, NoticeNotEnoughCoin)
			return
		}
	}
	if e.LearnedSkill&(1<<skillpos) != 0 {
		d.notify(w, s, NoticeAlreadyLearned)
		return
	}
	// Learn requirements live in g_pItemList[5000+idx] (ItemList.csv: level,
	// then per-tree mastery vs the live Special[1..3]). The level requirement
	// only applies to MORTAL and ARCH: every other tier restarts at Level 0, so
	// the legacy zeroes it there (_MSG_ApplyBonus.cpp:192) — without that a
	// fresh Celestial could not relearn any skill with a level requirement.
	if req, ok := d.itemReqs[detail]; ok {
		reqLvl := int32(req.Lvl)
		if !isMortalOrArch(e.ClassMaster) {
			reqLvl = 0
		}
		if e.Level < reqLvl {
			d.notify(w, s, NoticeReqNotMet)
			return
		}
		if e.Special[1] < req.Int || e.Special[2] < req.Dex || e.Special[3] < req.Con {
			d.notify(w, s, NoticeReqNotMet)
			return
		}
	}
	if isEighth {
		e.Coin -= eighthSkillCoin
	}
	e.LearnedSkill |= 1 << skillpos
	// The legacy subtracts unconditionally; with the Celestial 1500 gate the
	// cost can exceed the live points, so clamp instead of wrapping the uint16
	// (login re-derives it anyway).
	if int(e.SkillBonus) >= sp.SkillPoint {
		e.SkillBonus -= uint16(sp.SkillPoint)
	} else {
		e.SkillBonus = 0
	}
	d.refreshScore(e)
	d.sendScore(w, s, e)
	d.sendEtc(w, s, e)
	d.log.Info("skill learned", "conn", s.Conn, "skill", skillpos+content.MaxSkill*skillclass,
		"name", sp.Name, "cost", sp.SkillPoint, "rest", e.SkillBonus)
}

// applySpecialBonus is ApplyBonus BonusType==1 (_MSG_ApplyBonus.cpp:85-129):
// allocate one mastery point into BaseSpecial[detail]. The per-point caps: half
// of 3*(level+1), and an absolute 200 — raised to 255 for the tree whose 8th
// skill is learned (bits 7/15/23 ↔ Detail 1/2/3).
func (d *Dispatcher) applySpecialBonus(w *world.World, s *world.Session, e *world.Entity, detail int) {
	if e.SpecialBonus == 0 {
		d.sendEtc(w, s, e)
		return
	}
	if detail < 0 || detail > 3 {
		return
	}
	maxSpecialLevel := 3 * (int(e.Level) + 1)
	maxSpecial := int16(200)
	if (detail == 1 && e.LearnedSkill&(1<<7) != 0) ||
		(detail == 2 && e.LearnedSkill&(1<<15) != 0) ||
		(detail == 3 && e.LearnedSkill&(1<<23) != 0) {
		maxSpecial = 255
	}
	// The Celestial tiers start back at Level 0, so without this adder the
	// level cap stopped them after one point (issue #433).
	if isCelestialTier(e.ClassMaster) {
		maxSpecialLevel += 3 * 400
	}
	if int(e.BaseSpecial[detail]) >= maxSpecialLevel>>1 || e.BaseSpecial[detail] >= maxSpecial {
		d.notify(w, s, NoticeMaxPoint)
		return
	}
	e.SpecialBonus--
	e.BaseSpecial[detail]++
	d.refreshScore(e)
	d.sendScore(w, s, e)
	d.sendEtc(w, s, e)
}

// setShortSkill handles _MSG_SetShortSkill (0x0378, 32-byte body): the client
// pushes its hotbar layout — Skill1[4] → MOB.SkillBar (persisted with the
// character), Skill2[16] → CUser.CharShortSkill (echoed back at login in the
// CNFCharacterLogin tail). No response (_MSG_SetShortSkill.cpp).
func (d *Dispatcher) setShortSkill(w *world.World, s *world.Session, _ protocol.Header, payload []byte) {
	e := w.Entity(s.Conn)
	if e == nil || s.Mode != world.UserPlay {
		return
	}
	if len(payload) < 20 {
		return
	}
	copy(e.SkillBar[:], payload[0:4])
	copy(s.ShortSkill[:], payload[4:20])
}

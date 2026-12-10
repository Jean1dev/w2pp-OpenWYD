package handler

import (
	"testing"

	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/level"
	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/world"
)

// TestGrantExpSharesWithParty covers issue #489: a general-field kill pays every
// party member alive and within HALFGRID (16 tiles) of the killer a share rated
// at the member's own level and tier, capped by the killer's GetExpApply
// (MobKilled.cpp:1272-1425). The killer always keeps its solo reward.
func TestGrantExpSharesWithParty(t *testing.T) {
	addr, d, w, _ := startKefraServer(t, partyDB())
	a := enterWorldAs(t, addr, "tester")
	defer a.Close()
	b := enterWorldAs(t, addr, "tradeb")
	defer b.Close()
	c := enterWorldAs(t, addr, "third")
	defer c.Close()

	const (
		mobExp   = 295
		mobLevel = 3
		kx, ky   = 200, 200
	)
	ev := level.ExpEvents{KefraLive: true}
	trainingCap := level.KillerExpCap(mobExp, 5, mobLevel, classMasterMortal, level.ExpEvents{})
	tests := []struct {
		name         string
		memberLevel  int32
		memberClass  uint8
		dx, dy       int16
		memberHP     int32
		killerLeads  bool // false: the member leads and the killer sits in its PartyList
		trainingMult int64
		killerBonus  int32
		wantMember   int64
	}{
		{name: "member gets the killer's item exp bonus", memberLevel: 3, memberClass: classMasterMortal, dx: 1, memberHP: 100, killerLeads: true, killerBonus: 20,
			wantMember: level.PartyExpReward(mobExp, 3, mobLevel, classMasterMortal, level.KillerExpCap(mobExp, 5, mobLevel, classMasterMortal, ev), 20, ev)},
		{name: "near mortal earns by own level, killer cap", memberLevel: 3, memberClass: classMasterMortal, dx: 4, dy: 1, memberHP: 100, killerLeads: true,
			wantMember: level.PartyExpReward(mobExp, 3, mobLevel, classMasterMortal, level.KillerExpCap(mobExp, 5, mobLevel, classMasterMortal, ev), 0, ev)},
		{name: "exactly 16 tiles still shares", memberLevel: 3, memberClass: classMasterMortal, dx: 16, dy: -16, memberHP: 100, killerLeads: true,
			wantMember: level.PartyExpReward(mobExp, 3, mobLevel, classMasterMortal, level.KillerExpCap(mobExp, 5, mobLevel, classMasterMortal, ev), 0, ev)},
		{name: "17 tiles away earns nothing", memberLevel: 3, memberClass: classMasterMortal, dx: 17, memberHP: 100, killerLeads: true},
		{name: "dead member earns nothing", memberLevel: 3, memberClass: classMasterMortal, dx: 2, memberHP: 0, killerLeads: true},
		{name: "killer as member, leader shares", memberLevel: 3, memberClass: classMasterMortal, dy: 5, memberHP: 100, killerLeads: false,
			wantMember: level.PartyExpReward(mobExp, 3, mobLevel, classMasterMortal, level.KillerExpCap(mobExp, 5, mobLevel, classMasterMortal, ev), 0, ev)},
		{name: "arch member uses arch divisors", memberLevel: 250, memberClass: classMasterArch, dx: 3, memberHP: 100, killerLeads: true,
			wantMember: level.PartyExpReward(mobExp, 250, mobLevel, classMasterArch, level.KillerExpCap(mobExp, 5, mobLevel, classMasterMortal, ev), 0, ev)},
		{name: "celestial member rated at MAX_LEVEL", memberLevel: 10, memberClass: classMasterCelestial, dx: 3, memberHP: 100, killerLeads: true,
			wantMember: level.PartyExpReward(mobExp, 10, mobLevel, classMasterCelestial, level.KillerExpCap(mobExp, 5, mobLevel, classMasterMortal, ev), 0, ev)},
		{name: "training field pays the member its field share", memberLevel: 3, memberClass: classMasterMortal, dx: 2, memberHP: 100, killerLeads: true, trainingMult: 6,
			wantMember: level.PartyTrainingFieldExpReward(mobExp, 3, mobLevel, classMasterMortal, trainingCap, 0, 6)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			runInLoop(t, w, func() {
				ks, _ := w.SessionByName("Hero")
				ms, _ := w.SessionByName("HeroB")
				ns, _ := w.SessionByName("HeroC")
				killer, member, outsider := w.Entity(ks.Conn), w.Entity(ms.Conn), w.Entity(ns.Conn)
				killer.Level, killer.ClassMaster, killer.Exp, killer.HP = 5, classMasterMortal, level.NextLevelExp(4), 100
				killer.AffExpBonus, killer.EquipExpBonus = tt.killerBonus, 0
				member.Level, member.ClassMaster, member.HP = tt.memberLevel, tt.memberClass, tt.memberHP
				member.Exp = level.NextLevelExpTier(tt.memberLevel-1, tt.memberClass)
				member.CelLv40, member.CelLv90 = 1, 1
				outsider.Level, outsider.ClassMaster, outsider.HP, outsider.Exp = 3, classMasterMortal, 100, 0
				w.SetEntityPos(killer.ID, kx, ky)
				w.SetEntityPos(member.ID, kx+tt.dx, ky+tt.dy)
				w.SetEntityPos(outsider.ID, kx+1, ky+1) // nearby but not in the party
				for _, e := range []*world.Entity{killer, member, outsider} {
					e.Leader, e.PartyList = 0, [world.MaxParty]int{}
				}
				if tt.killerLeads {
					killer.PartyList[0] = member.ID
					member.Leader = killer.ID
				} else {
					member.PartyList[0] = killer.ID
					killer.Leader = member.ID
				}
				d.expEvents = ev
				d.fieldExp = tt.trainingMult
				mob := &world.Entity{Exp: mobExp, Level: mobLevel, GenIndex: -1}
				wantKiller := level.SoloExpReward(mobExp, 5, mobLevel, classMasterMortal, tt.killerBonus, ev)
				if tt.trainingMult > 0 {
					w.RegisterGenerators([]*world.Generator{{TrainingField: true}})
					mob.GenIndex = 0
					wantKiller = level.TrainingFieldExpReward(mobExp, 5, mobLevel, classMasterMortal, 0, tt.trainingMult)
				}
				killerBefore, memberBefore := killer.Exp, member.Exp

				d.grantExp(w, ks, killer, mob)

				if got := killer.Exp - killerBefore; got != wantKiller {
					t.Errorf("killer gain = %d, want %d", got, wantKiller)
				}
				if got := member.Exp - memberBefore; got != tt.wantMember {
					t.Errorf("member gain = %d, want %d", got, tt.wantMember)
				}
				if outsider.Exp != 0 {
					t.Errorf("non-member gained %d", outsider.Exp)
				}
				for _, e := range []*world.Entity{killer, member} {
					e.Leader, e.PartyList = 0, [world.MaxParty]int{}
				}
			})
		})
	}
}

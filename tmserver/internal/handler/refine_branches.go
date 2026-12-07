package handler

import (
	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/protocol"
	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/refine"
	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/rng"
	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/world"
)

// The three dust branches that put the item itself at risk (issue #483). Each
// one rolls once, and on a failure either resets the item to +0 or destroys it.
const (
	// mobTypeCelestial is the EF_MOBTYPE of the celestial/HC gear that takes the
	// g_pCelestialRate branch (_MSG_UseItem.cpp:385).
	mobTypeCelestial = 3
	// celestialMaxSanc: the celestial branch refuses at REF_15 (:387).
	celestialMaxSanc = 15
	// sealedMaxSanc: a sealed item refuses at +9 (:227).
	sealedMaxSanc = 9

	// The earring branch (:716): a Lac on the earring worn in Equip[8], nPos 256,
	// from +9 to REF_14.
	earringSlot    = 8
	earringNPos    = 256
	earringMinSanc = 9
	earringMaxSanc = 14
	// earringRate is compared with `<=` against rand()%100 (:736-738), so the
	// real odds are 16 in 100.
	earringRate = 15

	// The sealed and celestial roll: rand()%115, then values ABOVE 100 drop by
	// 15 (:264-267, :420-423). Note the strict `>`: combine.Roll folds `>= 100`
	// (_MSG_CombineItem.cpp:81), so 100 stays 100 here. The celestial table never
	// sits in 85..99, so the two folds agree on the outcome; this one is kept
	// literal anyway.
	riskRollModulo   = 115
	riskFoldAbove    = 100
	riskFoldAmount   = 15
	earringRollRange = 100
)

// isSealedItem reports the sealed items the legacy refines from the inventory
// on their own branch (_MSG_UseItem.cpp:198-199, "itemtype = 5").
//
// PR #516 adds the same list as isSealedRefinable for the destination lock;
// once both are in main, one of the two should go.
func isSealedItem(it world.Item) bool {
	i := it.Index
	return i >= 1234 && i <= 1237 || i >= 1369 && i <= 1372 || i >= 1519 && i <= 1522 ||
		i >= 1669 && i <= 1672 || i >= 1901 && i <= 1910 || i == 1714
}

// riskRoll is the sealed/celestial roll (_MSG_UseItem.cpp:264-267). One rand().
func riskRoll(r *rng.MSVC) int {
	v := r.Intn(riskRollModulo)
	if v > riskFoldAbove {
		v -= riskFoldAmount
	}
	return v
}

// refineRiskBranch routes a dust to the sealed, celestial or earring branch, in
// the legacy's order, and reports whether one of them took it. It runs after
// the EF_VOLATILE, EF_NOSANC and Ori-at-+6 locks and before the standard path's
// +9 wall, which is where the legacy places all three (:224, :385, :716).
//
// The pedras arcanas branch (:514) sits between the celestial and the earring
// one; it is left out because those stones carry EF_NOSANC, so it is
// unreachable.
func (d *Dispatcher) refineRiskBranch(w *world.World, s *world.Session, e *world.Entity, dst *world.Item, body protocol.MsgUseItemBody, src, vol, level int) bool {
	t := refineTarget{item: dst, place: int(body.DestType), slot: int(body.DestPos)}
	switch {
	case t.place == world.ItemPlaceCarry && isSealedItem(*dst):
		// The legacy reaches the sealed branch only from the inventory (:169).
		// Main still lets every inventory item through to the standard path; the
		// lock that refuses the others is PR #516.
		d.refineCelestialFamily(w, s, e, t, src, level, sealedMaxSanc, true)
	case t.place == world.ItemPlaceEquip && d.itemAbility(*dst, efMobType) == mobTypeCelestial:
		d.refineCelestialFamily(w, s, e, t, src, level, celestialMaxSanc, false)
	case t.place == world.ItemPlaceEquip && t.slot == earringSlot && vol == volDustLac &&
		level >= earringMinSanc && level <= earringMaxSanc && d.itemPos[int(dst.Index)] == earringNPos:
		d.refineEarring(w, s, e, t, src, level)
	default:
		return false
	}
	return true
}

// refineCelestialFamily is the shared body of the sealed (_MSG_UseItem.cpp:225-330)
// and celestial/HC (:385-512) branches: g_pCelestialRate against the folded
// rand()%115. They differ only in the cap and in the failure: the sealed item is
// destroyed (BASE_ClearItem, :318), the celestial one goes back to +0
// (BASE_SetItemSanc(dest, 0, 0), :499).
//
// Both branches repeat the Ori-at-+6 lock (:234, :393); refineItem already ran
// it, so it is not repeated here.
func (d *Dispatcher) refineCelestialFamily(w *world.World, s *world.Session, e *world.Entity, t refineTarget, src, level, maxLevel int, destroy bool) {
	if level >= maxLevel {
		d.refineDustReject(w, s, e, src, refineMessageCantMore)
		return
	}
	// The same bootstrap as the standard path (:241-262, :400-418), before the
	// roll: a refusal here draws no rand().
	if level == 0 && !refine.Bootstrap(t.item) {
		d.refineDustReject(w, s, e, src, refineMessageCantMore)
		return
	}

	// The rate is read with the level as is: no pity, no anvil, no Âmago row
	// (:276, :454). Lactolerium_100 gets no 100% here.
	if riskRoll(w.Rand()) <= refine.CelestialRate(level) {
		d.refineRiskSucceed(w, s, e, t, src, level)
		return
	}
	d.refineRiskFail(w, s, e, t, src, destroy)
}

// refineEarring is the +9..+14 earring branch (_MSG_UseItem.cpp:716-799): a flat
// 15 against rand()%100, and the earring destroyed on a failure
// (BASE_ClearItem, :787). It needs no bootstrap: the earring is at +9 or more.
func (d *Dispatcher) refineEarring(w *world.World, s *world.Session, e *world.Entity, t refineTarget, src, level int) {
	if w.Rand().Intn(earringRollRange) <= earringRate {
		d.refineRiskSucceed(w, s, e, t, src, level)
		return
	}
	d.refineRiskFail(w, s, e, t, src, true)
}

// refineRiskSucceed raises the item one level and clears the aux counter, in the
// legacy's send order (:280-301, :458-481, :742-762): message, score, the item,
// then the motion. From +10 up the aux is the gem index, so BASE_SetItemSanc's
// 0 drops the gem too; reproduced.
func (d *Dispatcher) refineRiskSucceed(w *world.World, s *world.Session, e *world.Entity, t refineTarget, src, level int) {
	d.sendRefineMessage(w, s, refineMessageSuccess)
	refine.Set(t.item, level+1, 0)
	d.refreshScore(e)
	d.sendScore(w, s, e)
	consumeOneItem(&e.Carry[src])
	d.sendSlot(w, s, t.place, t.slot, *t.item)
	d.sendRefineMotion(w, s, e.ID, refineMotionSuccess, refineMotionSuccessParm)
}

// refineRiskFail destroys the item or resets it to +0 (:305-327, :485-508,
// :766-796). Unlike the standard path, no second rand() is drawn: there is no
// pity on these branches.
func (d *Dispatcher) refineRiskFail(w *world.World, s *world.Session, e *world.Entity, t refineTarget, src int, destroy bool) {
	d.sendRefineMessage(w, s, refineMessageFailure)
	consumeOneItem(&e.Carry[src])
	if destroy {
		*t.item = world.Item{}
	} else {
		refine.Set(t.item, 0, 0)
	}
	// Deliberate deviation: the legacy does not recompute the score on a failure,
	// so a destroyed earring or a celestial back at +0 kept its old bonus until
	// the next GetCurrentScore. The Go server recomputes it here, which draws no
	// rand(). The sealed item lives in the inventory and does not count.
	if t.place == world.ItemPlaceEquip {
		d.refreshScore(e)
		d.sendScore(w, s, e)
	}
	d.sendSlot(w, s, t.place, t.slot, *t.item)
	d.sendRefineFailureMotion(w, s, e)
}

package level

// Celestial EXP balancing (deliberate divergence from the legacy, decided after
// issue #437/#442 and the player report in wyd-automation-tests#17). With the real
// g_pNextLevel_2 curve (20M EXP for the first Celestial level) and GetExpApply
// rating every celestial tier as MAX_LEVEL, a fresh Celestial needs ~8,000 kills
// of a level-399 mob per level and earns nothing from mobs below ~level 203. Two
// knobs, both carried in ExpEvents so every kill path (solo, Water, Nightmare)
// reads the same server configuration; their zero values are the legacy reward.
//
// Only the celestial tiers (CELESTIAL, CELESTIALCS, SCELESTIAL) are affected —
// the recipient's tier decides, so a Mortal in a Celestial's party is unchanged.
// The Lv39/Lv89 quest gates (handler celestialExpLocked) zero the kill before
// any of this runs: they are progression locks, not the level-gap rule, and the
// floor does not reopen them.

// celestialExpApply is GetExpApply's result for a celestial-tier recipient after
// the EXP floor: max(isExp, mobExp × FloorPct / 100).
//
// The base of the percent is the mob template EXP (STRUCT_MOB.Exp), which is
// exactly the isExp GetExpApply returns at ratio 100 (no level-gap penalty).
// It is NOT the EXP the player sees: the floored isExp still runs through the
// rest of the pipeline — ×450/(30+lvl+MAX_LEVEL+1), the ÷320 celestial tier
// divisor, ×0.6, item bonus, Kefra ÷2 and newbie ±15%, then CelestialExpMult —
// so for a fresh Celestial on default events the paid reward is about
// mobExp × FloorPct/100 × 0.00083 × mult (Sombra_Novel, 25,950 EXP: 22 at 100%,
// 220 with ×10). Since every later stage is linear in isExp, the floor is
// FloorPct percent of what the kill would pay without the level-gap penalty;
// 100 (the default) removes that penalty for celestials altogether. It is
// applied as a minimum — not only when the penalty yields exactly zero — so the
// reward never drops at the ~level-203 edge where the ×2−100 rule crosses zero. Non-celestial
// tiers and FloorPct <= 0 return isExp unchanged: level.ExpApply itself is not
// touched, so its own zero guard keeps holding for Mortal/Arch.
func celestialExpApply(isExp, mobExp int64, classMaster uint8, ev ExpEvents) int64 {
	if !isCelestialTier(classMaster) || ev.CelestialExpFloorPct <= 0 || mobExp <= 0 {
		return isExp
	}
	return max(isExp, mobExp*ev.CelestialExpFloorPct/100)
}

// celestialExpScale multiplies a finished celestial-tier reward (after the item
// bonus and the global events) by CelestialExpMult. A multiplier of 0 or 1 is
// the legacy reward. The product is capped at the (0,10M] award gate, as the
// training-field multiplier is.
func celestialExpScale(exp int64, classMaster uint8, ev ExpEvents) int64 {
	mult := ev.CelestialExpMult
	if exp <= 0 || mult <= 1 || !isCelestialTier(classMaster) {
		return exp
	}
	if exp > soloExpGate/mult {
		return soloExpGate
	}
	return exp * mult
}

package level

const (
	classArch        uint8 = 1
	classMortal      uint8 = 2
	classCelestial   uint8 = 3
	classCelestialCS uint8 = 4
	classSCelestial  uint8 = 5

	// soloExpGate is the award window (MobKilled.cpp:1284): a 450-scaled reward
	// outside (0, 10M] skips the whole award — the legacy gate does NOT clamp.
	soloExpGate int64 = 10_000_000
)

// ExpEvents are the global EXP modifiers: the legacy event flags
// (MobKilled.cpp:1372-1384 globals NewbieEventServer / DOUBLEMODE / KefraLive)
// plus the Celestial balancing knobs (celestial_exp.go). The zero value of the
// Celestial fields is the legacy reward.
type ExpEvents struct {
	DoubleMode  bool
	NewbieEvent bool
	KefraLive   bool // Legacy name: true means defeated (city open); false halves EXP.

	// CelestialExpMult multiplies the kill EXP of celestial-tier recipients
	// (solo, Water, Nightmare). 0 or 1 = legacy.
	CelestialExpMult int64
	// CelestialExpFloorPct is the minimum GetExpApply value (isExp) for
	// celestial-tier recipients, as a percent of the mob template EXP — the
	// isExp GetExpApply returns at ratio 100, before the ×450/(30+lvl), tier
	// divisor, ×0.6, item bonus and event stages. 100 removes the level-gap
	// penalty for celestials. 0 = legacy (the level-gap rule may zero the kill).
	CelestialExpFloorPct int64
}

// SoloExpReward computes the solo PvE experience for a killer at killerLevel
// slaying a mob at mobLevel whose template reward is mobExp. It is the
// general-field branch of the legacy distribution (MobKilled.cpp:1272-1425)
// collapsed to a party of one — the branch that governs normal maps, including
// the training grounds. (game-rules.md §1 previously transcribed the
// Nightmare-map branch at :443-590, whose divisor tables differ.)
//
// Pipeline, in legacy order: GetExpApply level-ratio scaling (celestial tiers
// rated at MAX_LEVEL, ExpApplyLevel) → +MAX_LEVEL+1
// level offset for celestial tiers → ×450/(30+myLevel) → the (0,10M] gate →
// per-tier level divisors → ×0.6 → capped at the un-split GetExpApply value
// (eMob, :1360) → item exp bonus → newbie +25% → double ×2 → Kefra-alive ÷2 →
// ±15% newbie swing → Celestial EXP multiplier (celestial tiers only; the
// Celestial EXP floor applies to the GetExpApply value, see celestial_exp.go).
//
// Not modeled (deferred with the systems they belong to): the party split and
// its g_EmptyMob/PARTYBONUS factor, the fairy-pet bonus, the RvR-war +5%, and
// the DayLog/Hold banking (:1386-1408).
func SoloExpReward(mobExp int64, killerLevel, mobLevel int32, classMaster uint8, expBonus int32, ev ExpEvents) int64 {
	exp := soloBaseExp(mobExp, killerLevel, mobLevel, classMaster, expBonus, ev)
	if exp <= 0 {
		return 0
	}
	if ev.NewbieEvent && killerLevel < 100 && !isCelestialTier(classMaster) {
		exp += exp / 4
	}
	if ev.DoubleMode {
		exp *= 2
	}
	if !ev.KefraLive {
		exp /= 2
	}
	if ev.NewbieEvent {
		exp += exp * 15 / 100
	} else {
		exp -= exp * 15 / 100
	}
	if exp <= 0 {
		return 0
	}
	return celestialExpScale(exp, classMaster, ev)
}

// TrainingFieldExpReward is the solo reward for a kill on the training grounds
// (generators spawning on AttributeMap 0x80 cells): the event-free base reward
// of SoloExpReward times mult. Deliberate divergence from the legacy (issue
// #383): the field must take a fresh character to displayed level 35 in about
// 15 minutes, so its pace must not depend on the global events — the Kefra ÷2
// and the newbie ±15% (×0.425 on a default server) are skipped, and so is
// DOUBLEMODE. The product is capped at the (0,10M] award gate.
func TrainingFieldExpReward(mobExp int64, killerLevel, mobLevel int32, classMaster uint8, expBonus int32, mult int64) int64 {
	exp := soloBaseExp(mobExp, killerLevel, mobLevel, classMaster, expBonus, ExpEvents{})
	if exp <= 0 || mult <= 0 {
		return 0
	}
	if exp > soloExpGate/mult {
		return soloExpGate
	}
	return exp * mult
}

// soloBaseExp is the event-independent head of the general-field pipeline:
// everything up to and including the item exp bonus. ev only contributes the
// Celestial EXP floor, applied to the GetExpApply value before it feeds both
// the reward and its eMob cap.
func soloBaseExp(mobExp int64, killerLevel, mobLevel int32, classMaster uint8, expBonus int32, ev ExpEvents) int64 {
	isExp := celestialExpApply(ExpApply(mobExp, ExpApplyLevel(killerLevel, classMaster), mobLevel), mobExp, classMaster, ev)
	if isExp <= 0 {
		return 0
	}
	// Solo: the killer is the only party member, so the per-member cap eMob is
	// its own GetExpApply value (:1276 and :1360 compute the same expression).
	eMob := isExp
	myLevel := int64(killerLevel)
	if classMaster != classMortal && classMaster != classArch {
		myLevel += int64(MaxLevel) + 1
	}
	exp := 450 * isExp / (30 + myLevel)
	if exp <= 0 || exp > soloExpGate {
		return 0
	}
	exp = applyTierDivisors(exp, myLevel, classMaster)
	exp = 6 * exp / 10
	if exp > eMob {
		exp = eMob
	}
	if expBonus > 0 && expBonus < 500 {
		exp += exp * int64(expBonus) / 100
	}
	return exp
}

// ExpApplyLevel is the attacker level GetExpApply compares against the mob
// (GetFunc.cpp:1049-1050): the celestial tiers (CELESTIAL/CELESTIALCS/
// SCELESTIAL) are always rated as MAX_LEVEL, whatever their celestial level, so
// a fresh Celestial earns the full ratio only from level-399 mobs, half from
// ~300 and nothing from mobs below ~203 (the ×2−100 penalty). Every other tier
// uses its own level. The 39/89 quest-gate zeroing (:1040-1047) needs the
// QuestInfo flags and lives with the caller (handler celestialExpLocked).
func ExpApplyLevel(killerLevel int32, classMaster uint8) int32 {
	if isCelestialTier(classMaster) {
		return MaxLevel
	}
	return killerLevel
}

func isCelestialTier(classMaster uint8) bool {
	switch classMaster {
	case classCelestial, classCelestialCS, classSCelestial:
		return true
	default:
		return false
	}
}

// applyTierDivisors is the per-tier level-band divisor table of the
// general-field branch (MobKilled.cpp:1286-1356). The C code divides an int by
// mixed float/double literals (`exp /= 1.07f` vs `exp /= 1.70`), truncating
// back to int; the float32/float64 width is preserved per literal so the
// truncation edges match.
func applyTierDivisors(exp, myLevel int64, classMaster uint8) int64 {
	div32 := func(d float32) int64 { return int64(float32(exp) / d) }
	div64 := func(d float64) int64 { return int64(float64(exp) / d) }
	switch classMaster {
	case classMortal:
		switch {
		case myLevel <= 200: // ÷1
		case myLevel <= 300:
			exp = div32(1.07)
		case myLevel <= 356:
			exp = div32(1.25)
		case myLevel <= 370:
			exp = div64(1.70)
		case myLevel <= 380:
			exp = div32(2.10)
		case myLevel <= 390:
			exp = div64(2.60)
		case myLevel <= 399:
			exp /= 4
		}
	case classArch:
		switch {
		case myLevel <= 200: // ÷1
		case myLevel <= 300:
			exp = div32(0.85)
		case myLevel <= 356:
			exp = div32(0.90)
		case myLevel <= 360:
			exp = div32(4.50)
		case myLevel <= 370:
			exp = div32(5.90)
		case myLevel <= 380:
			exp /= 11
		case myLevel <= 390:
			exp /= 17
		case myLevel <= 400:
			exp /= 35
		}
	default:
		switch {
		case myLevel < 120:
			exp /= 10
		case myLevel < 150:
			exp /= 20
		case myLevel < 170:
			exp /= 40
		case myLevel < 180:
			exp /= 80
		case myLevel < 190:
			exp /= 160
		default:
			exp /= 320
		}
	}
	return exp
}

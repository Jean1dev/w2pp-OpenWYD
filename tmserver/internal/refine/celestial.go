package refine

// celestialRate is g_pCelestialRate (Basedef.cpp:103-106), indexed by the TRUE
// refine level 0..14. The legacy indexes it with the REF_* sentinels translated
// back to plain levels (_MSG_UseItem.cpp:436-452), which is the space Level
// already reports. Both the sealed branch (:276) and the celestial/HC branch
// (:454) read it.
var celestialRate = [...]int{100, 100, 100, 100, 100, 100, 100, 100, 70, 50, 40, 40, 40, 10, 5}

// CelestialRate returns the success rate of a dust on a sealed or celestial item
// at the given level, or 0 outside the table. The legacy never indexes past +14:
// both branches refuse first (+9 for the sealed, REF_15 for the celestial).
func CelestialRate(level int) int {
	if level < 0 || level >= len(celestialRate) {
		return 0
	}
	return celestialRate[level]
}

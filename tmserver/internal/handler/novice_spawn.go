package handler

import "github.com/jeanluca/w2pp-openwyd/tmserver/internal/rng"

// A Mortal below FREEEXP is still in the newbie bracket, and the legacy DoRecall
// (Server.cpp:8522-8526) pins it to the Armia newbie area instead of its last
// city: x = 2112 + rand()%5 - 3, y = 2042 + rand()%5 - 3.
//
// The legacy login has the same gate with another anchor (ProcessDBMessage.cpp:
// 918-922, 2100 + rand()%5 - 2), but the port deliberately keeps login in the
// last visited city (TestCharacterLoginLowLevelMortalUsesLastCitySpawn), so only
// the recall side is reproduced here.
const (
	noviceRecallX, noviceRecallY = 2112 - 3, 2042 - 3
	noviceSpread                 = 5 // rand() % 5
)

// isNovice reports the legacy FREEEXP gate: ClassMaster == MORTAL and level < 35.
// classMaster 0 is the "never persisted" convention for old rows, treated as
// MORTAL like the login hydration does (issue #43).
func isNovice(classMaster uint8, level int) bool {
	if classMaster == 0 {
		classMaster = classMasterMortal
	}
	return classMaster == classMasterMortal && level < freeExpLevel
}

// noviceRecallSpawn rolls the DoRecall newbie destination. Two rand() draws,
// x first then y, in the legacy order so the LCG stream stays in parity.
func noviceRecallSpawn(r *rng.MSVC) (int16, int16) {
	x := int16(noviceRecallX + r.Intn(noviceSpread))
	y := int16(noviceRecallY + r.Intn(noviceSpread))
	return x, y
}

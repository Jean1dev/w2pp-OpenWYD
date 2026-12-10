package handler

import "github.com/jeanluca/w2pp-openwyd/tmserver/internal/world"

// belowLv20NoExpLoss is _NN_Below_lv20_No_Exp_Loss (Language.txt 141, in its
// Windows-1252 bytes). The text says "20" although FREEEXP is 35: the legacy
// table was never updated when the gate moved.
const belowLv20NoExpLoss = "Abaixo de n\xedvel 20 n\xe3o h\xe1 perda de EXP."

// Death charms in Equip[13] (MobKilled.cpp:3485, "10X HP MOB - 20X HP MOB"):
// each player death spends one EF_SANC charge.
const (
	deathCharm10x = 753
	deathCharm20x = 1726
)

// freeExpProtected reports the FREEEXP gate (freeExpLevel, Server.cpp:50): the
// legacy only applies the EXP loss when `tlevel >= 35 || ClassMaster != MORTAL`
// (MobKilled.cpp:3248), whoever the killer is.
func freeExpProtected(level int32, classMaster uint8) bool {
	return classMaster == classMasterMortal && level < freeExpLevel
}

// playerDeathAftermath runs the parts of the legacy player-death branch
// (MobKilled.cpp "#pragma region PvP", entered for any killer of a player) that
// are shared by every death path — mob (mobai.go), PvP (pvpKilled) and duel:
//
//   - In the open field (not a city, guild-war area or map block 1,31), a
//     protected Mortal gets _NN_Below_lv20_No_Exp_Loss — the else-if of the EXP
//     loss (MobKilled.cpp:3263-3264). The arena branch sends
//     _NN_In_Arena_No_Exp_Loss instead (:3138), which its callers own.
//   - The 753/1726 charm in Equip[13] spends a charge, whatever the place
//     (MobKilled.cpp:3485-3503 sits after the arena/field if-else).
//
// The legacy sends the notice mid-penalty; here it follows the caller's own
// texts, which only reorders panel lines on the client.
func (d *Dispatcher) playerDeathAftermath(w *world.World, victim *world.Entity) {
	vs := w.Session(victim.ID)
	field := !world.PvPZone(victim.X, victim.Y) && !mapPKZone(victim.X, victim.Y)
	if vs != nil && field && freeExpProtected(victim.Level, victim.ClassMaster) {
		d.sendClientMessage(w, vs, belowLv20NoExpLoss)
	}
	if spendDeathCharm(&victim.Equip[fairyEquipSlot]) && vs != nil {
		d.sendSlot(w, vs, world.ItemPlaceEquip, fairyEquipSlot, victim.Equip[fairyEquipSlot])
	}
}

// spendDeathCharm applies MobKilled.cpp:3485-3503 to the Equip[13] item and
// reports whether it was a charm (so the slot must be resent). The charge is
// BASE_GetItemSanc (refine.Level); a charged charm writes sanc-1 back into the
// first EF_SANC effect of slots 0..2 — the decoded value, so any pity counter
// packed in it is dropped, as in the legacy — and an empty one is cleared
// (BASE_ClearItem).
func spendDeathCharm(it *world.Item) bool {
	if it.Index != deathCharm10x && it.Index != deathCharm20x {
		return false
	}
	sanc := itemSanc(*it)
	if sanc <= 0 {
		*it = world.Item{}
		return true
	}
	sanc--
	for i := range it.Effects {
		if it.Effects[i].Effect == efSanc {
			it.Effects[i].Value = uint8(sanc) //nolint:gosec // sanc is a decoded refine level, 0..14
			break
		}
	}
	return true
}

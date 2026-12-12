package handler

import (
	"time"

	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/world"
)

// Timed-item expiry (issue: costumes never expired).
//
// The legacy encodes an expiry date in the item's own effects (BASE_SetItemDate,
// Basedef.cpp:7387-7416: EF_DATE/EF_MONTH/EF_YEAR in effect slots 0/1/2) and checks
// it with BASE_CheckItemDate (Basedef.cpp:7418-7435). It enforces it in three places:
//   - _MSG_TradingItem.cpp:290-311: a costume 4150-4188 with no effects gets 30 days
//     when moved; an expired costume 4150-4188 or premium mount 3980-3989 that is
//     moved is deleted.
//   - ProcessSecMinTimer.cpp:585-645: every 120 s, expired Equip[12] costumes,
//     Equip[14] premium mounts and Carry[60/61] wanderer bags are cleared.
//
// The Go server keeps the authoritative expiry in Item.ExpiresAt (persisted as
// item.expires_at). It ALSO writes the legacy date effects when it stamps a costume,
// because the client tooltip reads EF_DATE/EF_MONTH/EF_YEAR to show the expiry
// (SGrid.cpp, 4150-4189 / 3980-3999 ranges; TMFieldScene.cpp Bag_View for 3467).
// Items that only carry the legacy date effects (imported/legacy saves) are treated
// as expiring at local midnight of that date.

// Legacy item-effect bytes for the expiry date (ItemEffect.h: EF_DATE=106,
// EF_YEAR=109, EF_MONTH=110; the server source names EF_DATE as EF_WDAY).
const (
	efDate  = 106
	efYear  = 109
	efMonth = 110
)

const (
	costumeFirst       = 4150
	costumeLast        = 4188
	premiumMountFirst  = 3980
	premiumMountLast   = 3989
	costumeEquipSlot   = 12
	costumeExpiryDays  = 30
	expirySweepTicks   = 60 // SecCounter%120 of the 500 ms ProcessSecTimer (ProcessSecMinTimer.cpp:585) = 60 s; 1 tick = 1 s (issue #530)
	legacyDateYearBase = 2000
)

func isCostume(index int16) bool { return index >= costumeFirst && index <= costumeLast }

// isLegacyDatedItem reports whether the legacy checks this item's in-effect date
// (BASE_CheckItemDate callers: costumes, premium mounts, wanderer bag).
func isLegacyDatedItem(index int16) bool {
	return isCostume(index) || index >= premiumMountFirst && index <= premiumMountLast || index == itemWandererBag
}

// legacyItemDate decodes the BASE_SetItemDate layout (effect 0 = EF_DATE day,
// 1 = EF_MONTH 1..12, 2 = EF_YEAR year-2000) into local midnight of that day.
func legacyItemDate(it world.Item, loc *time.Location) (time.Time, bool) {
	e := it.Effects
	if e[0].Effect != efDate || e[1].Effect != efMonth || e[2].Effect != efYear {
		return time.Time{}, false
	}
	day, month := int(e[0].Value), int(e[1].Value)
	if day < 1 || day > 31 || month < 1 || month > 12 {
		return time.Time{}, false
	}
	return time.Date(legacyDateYearBase+int(e[2].Value), time.Month(month), day, 0, 0, 0, 0, loc), true
}

// itemExpired reports whether a timed item has passed its expiry: Item.ExpiresAt
// when set, otherwise the legacy in-effect date for the legacy-dated families.
func itemExpired(it world.Item, now time.Time) bool {
	if it.Empty() {
		return false
	}
	if it.ExpiresAt != 0 {
		return now.Unix() >= it.ExpiresAt
	}
	if !isLegacyDatedItem(it.Index) {
		return false
	}
	date, ok := legacyItemDate(it, now.Location())
	return ok && !now.Before(date)
}

// setItemExpiry stamps the expiry on an item: ExpiresAt (authoritative) plus the
// legacy EF_DATE/EF_MONTH/EF_YEAR effects so the client tooltip shows the date.
// Only call it on items whose effects are free (legacy stamps only effect-less items).
func setItemExpiry(it *world.Item, expires time.Time) {
	it.ExpiresAt = expires.Unix()
	it.Effects = [3]world.Effect{
		{Effect: efDate, Value: uint8(expires.Day())},
		{Effect: efMonth, Value: uint8(expires.Month())},
		{Effect: efYear, Value: uint8(expires.Year() - legacyDateYearBase)},
	}
}

// stampCostumeExpiry gives a costume 4150-4188 with no expiry and no effects its
// 30-day lifetime (_MSG_TradingItem.cpp:290-299). It reports whether it stamped.
func stampCostumeExpiry(it *world.Item, now time.Time) bool {
	if !isCostume(it.Index) || it.ExpiresAt != 0 || it.Effects != ([3]world.Effect{}) {
		return false
	}
	setItemExpiry(it, now.Add(costumeExpiryDays*24*time.Hour))
	return true
}

// applyMoveExpiry is the _MSG_TradingItem/_MSG_Trade expiry hook for one item that
// just changed place: stamp a fresh costume, then delete it if already expired
// (_MSG_TradingItem.cpp:290-311). It reports whether the item changed.
func applyMoveExpiry(it *world.Item, now time.Time) bool {
	changed := stampCostumeExpiry(it, now)
	if itemExpired(*it, now) {
		*it = world.Item{}
		changed = true
	}
	return changed
}

// dropExpired clears any timed item whose expiry has passed (now = Unix seconds).
// It runs on character load.
func dropExpired(items []world.Item, now int64) {
	t := time.Unix(now, 0)
	for i := range items {
		if itemExpired(items[i], t) {
			items[i] = world.Item{}
		}
	}
}

// sweepExpiredItems is the periodic expiry pass (ProcessSecMinTimer.cpp:585-645,
// every 120 s): every in-play player's expired Equip/Carry items are removed, the
// client is told via _MSG_SendItem, the derived state is refreshed and the
// character is persisted. The legacy only checks Equip[12]/Equip[14]/Carry[60/61];
// since ExpiresAt is the Go server's explicit timed-item marker, every slot is
// checked (it is 80 comparisons per player every two minutes).
func (d *Dispatcher) sweepExpiredItems(w *world.World, now time.Time) {
	w.ForEachPlayer(func(s *world.Session, e *world.Entity) {
		if d.expirePlayerItems(w, s, e, now) {
			w.SaveCharacterAsync(s)
		}
	})
}

// expirePlayerItems removes one player's expired items and resyncs the client.
// It reports whether anything was removed.
func (d *Dispatcher) expirePlayerItems(w *world.World, s *world.Session, e *world.Entity, now time.Time) bool {
	equipChanged, mountChanged, carryChanged := false, false, false
	for slot := range e.Equip {
		if !itemExpired(e.Equip[slot], now) {
			continue
		}
		d.log.Info("timed item expired", "conn", s.Conn, "place", "equip", "slot", slot, "item", e.Equip[slot].Index)
		e.Equip[slot] = world.Item{}
		d.sendSlot(w, s, world.ItemPlaceEquip, slot, e.Equip[slot])
		equipChanged = true
		if slot == mountEquipSlot {
			mountChanged = true
		}
	}
	for slot := range e.Carry {
		if !itemExpired(e.Carry[slot], now) {
			continue
		}
		d.log.Info("timed item expired", "conn", s.Conn, "place", "carry", "slot", slot, "item", e.Carry[slot].Index)
		e.Carry[slot] = world.Item{}
		d.sendSlot(w, s, world.ItemPlaceCarry, slot, e.Carry[slot])
		carryChanged = true
	}
	if equipChanged {
		d.refreshEquip(w, s, e)
	}
	if mountChanged {
		d.refreshBabyMountSummon(w, s, e)
	}
	if carryChanged {
		d.sendCarry(w, s, e) // Carry[60/61] bags change the usable inventory size
	}
	return equipChanged || carryChanged
}

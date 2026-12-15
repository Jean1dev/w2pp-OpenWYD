package handler

import (
	"fmt"

	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/combine"
	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/level"
	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/protocol"
	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/refine"
	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/world"
)

const (
	ailynCost int32 = 50_000_000
	tinyCost  int32 = 100_000_000
)

// Language.txt lines the combine NPCs say on a refusal, in the table's
// Windows-1252 bytes (issue #535).
const (
	msgDCost            = "Voc\xea precisa de %d Gold."               // _DN_D_Cost (204)
	msgWrongCombination = "H\xe1 algo de errado na combina\xe7\xe3o." // _NN_Wrong_Combination (271)
	msgCombineFailed    = "Combina\xe7\xe3o de item falhou."          // _NN_CombineFailed (269)
)

// combineRolled sends the legacy outcome of a combine that passed validation:
// the SendClientMessage text, then MSG_CombineComplete — _NN_Processing_Complete
// before 1, _NN_CombineFailed before 2 (issue #554).
func (d *Dispatcher) combineRolled(w *world.World, s *world.Session, success bool) {
	if success {
		d.sendClientMessage(w, s, msgProcessingComplete)
		sendCombineComplete(w, s, combineSuccess)
		return
	}
	d.sendClientMessage(w, s, msgCombineFailed)
	sendCombineComplete(w, s, combineFailed)
}

// refuseCombine is the legacy refusal pair: the SendClientMessage text, then
// MSG_CombineComplete 0. Gold and items are left untouched.
func (d *Dispatcher) refuseCombine(w *world.World, s *world.Session, text string) {
	d.sendClientMessage(w, s, text)
	sendCombineComplete(w, s, combineInvalid)
}

func (d *Dispatcher) variantInputs(w *world.World, s *world.Session, payload []byte) (*world.Entity, [protocol.MaxCombine]world.Item, [protocol.MaxCombine]int, []int, bool) {
	e := w.Entity(s.Conn)
	if e == nil || e.HP <= 0 || s.Mode != world.UserPlay {
		return nil, [protocol.MaxCombine]world.Item{}, [protocol.MaxCombine]int{}, nil, false
	}
	var body protocol.MsgCombineItemBody
	if body.Decode(payload) != nil {
		return nil, [protocol.MaxCombine]world.Item{}, [protocol.MaxCombine]int{}, nil, false
	}
	items, slots, active, ok := d.resolveComboInputs(w, s, e, body)
	return e, items, slots, active, ok
}

func consumePositions(w *world.World, s *world.Session, e *world.Entity, slots [protocol.MaxCombine]int, active []int, keep func(int) bool) {
	for _, i := range active {
		if keep != nil && keep(i) {
			continue
		}
		e.Carry[slots[i]] = world.Item{}
		sendCarrySlot(w, s, e, slots[i])
	}
}

func (d *Dispatcher) combineItemAilyn(w *world.World, s *world.Session, _ protocol.Header, payload []byte) {
	e, it, sl, active, ok := d.variantInputs(w, s, payload)
	if !ok {
		return
	}
	if e.Coin < ailynCost {
		d.refuseCombine(w, s, fmt.Sprintf(msgDCost, ailynCost))
		return
	}
	rate := combine.MatchAilyn(d.combineCatalog, it[:], d.compRate.ChanceBase("Ailyn"))
	if rate == 0 {
		d.refuseCombine(w, s, msgWrongCombination)
		return
	}
	consumePositions(w, s, e, sl, active, func(i int) bool { return i < 2 })
	e.Coin -= ailynCost
	d.sendEtc(w, s, e)
	if _, success := combine.Roll(w.Rand(), rate); !success {
		d.combineRolled(w, s, false) // _MSG_CombineItemAilyn.cpp:145-148
		return
	}
	// The original consumes rand()%1 here. Though its result is constant, the draw
	// is part of the shared MSVC stream and therefore must remain ordered.
	w.Rand().Intn(1)
	result := it[0]
	result.Effects = it[1].Effects
	refine.Set(&result, 10, int(it[3].Index)-2441)
	e.Carry[sl[0]] = result
	e.Carry[sl[1]] = world.Item{}
	sendCarrySlot(w, s, e, sl[1])
	d.combineRolled(w, s, true) // _MSG_CombineItemAilyn.cpp:128-130
	sendCarrySlot(w, s, e, sl[0])
}

func (d *Dispatcher) combineItemTiny(w *world.World, s *world.Session, _ protocol.Header, payload []byte) {
	e, it, sl, active, ok := d.variantInputs(w, s, payload)
	if !ok {
		return
	}
	if e.Coin < tinyCost {
		// The legacy says _NN_Wrong_Combination here, not _DN_D_Cost
		// (_MSG_CombineItemTiny.cpp:46-50).
		d.refuseCombine(w, s, msgWrongCombination)
		return
	}
	rate := combine.MatchTiny(d.combineCatalog, it[:], d.compRate.ChanceBase("Tiny"))
	if rate == 0 {
		d.refuseCombine(w, s, msgWrongCombination)
		return
	}
	consumePositions(w, s, e, sl, active, func(i int) bool { return i < 2 })
	if _, success := combine.Roll(w.Rand(), rate); !success {
		e.Carry[sl[0]] = world.Item{}
		sendCarrySlot(w, s, e, sl[0])
		d.combineRolled(w, s, false) // _MSG_CombineItemTiny.cpp:134-137
		return
	}
	result := it[0]
	result.Effects = it[1].Effects
	refine.Set(&result, 7, 0)
	e.Carry[sl[0]] = result
	e.Carry[sl[1]] = world.Item{}
	e.Coin -= tinyCost
	d.sendEtc(w, s, e)
	sendCarrySlot(w, s, e, sl[1])
	d.combineRolled(w, s, true) // _MSG_CombineItemTiny.cpp:113-118
	sendCarrySlot(w, s, e, sl[0])
}

func (d *Dispatcher) combineItemAgatha(w *world.World, s *world.Session, _ protocol.Header, payload []byte) {
	e, it, sl, active, ok := d.variantInputs(w, s, payload)
	if !ok {
		return
	}
	rate := combine.MatchAgatha(d.combineCatalog, it[:], d.compRate.ChanceBase("Agatha"))
	if rate == 0 {
		d.refuseCombine(w, s, msgWrongCombination)
		return
	}
	consumePositions(w, s, e, sl, active, func(i int) bool { return i == 1 })
	if _, success := combine.Roll(w.Rand(), rate); !success {
		d.combineRolled(w, s, false) // _MSG_CombineItemAgatha.cpp:122-125
		return
	}
	result := it[0]
	result.Effects = it[1].Effects
	refine.Set(&result, 7, 0)
	e.Carry[sl[0]] = result
	e.Carry[sl[1]] = world.Item{}
	sendCarrySlot(w, s, e, sl[1])
	d.combineRolled(w, s, true) // _MSG_CombineItemAgatha.cpp:105-107
	sendCarrySlot(w, s, e, sl[0])
}

func (d *Dispatcher) combineItemShany(w *world.World, s *world.Session, _ protocol.Header, payload []byte) {
	e, it, sl, active, ok := d.variantInputs(w, s, payload)
	if !ok {
		return
	}
	if e.ClassMaster == classMasterMortal || (e.ClassMaster == classMasterArch && e.Level < 355) || !combine.MatchShany(it[:]) {
		d.refuseCombine(w, s, msgWrongCombination)
		return
	}
	consumePositions(w, s, e, sl, active, nil)
	if _, success := combine.Roll(w.Rand(), d.compRate.ChanceBase("Shany")); !success {
		d.combineRolled(w, s, false) // _MSG_CombineItemShany.cpp:109-111
		return
	}
	// The legacy ignores PutItem's result (_MSG_CombineItemShany.cpp:97-101):
	// the consume above always frees a slot, and a full bag still reads as a
	// success after PutItem's own no-space notice.
	d.putMobDrop(w, e, world.Item{Index: 633})
	d.combineRolled(w, s, true)
}

func (d *Dispatcher) combineItemAlquimia(w *world.World, s *world.Session, _ protocol.Header, payload []byte) {
	e, it, sl, active, ok := d.variantInputs(w, s, payload)
	if !ok {
		return
	}
	if e.Class != 3 {
		sendCombineComplete(w, s, combineInvalid)
		return
	}
	id := combine.MatchAlquimia(it[:])
	if id < 0 {
		sendCombineComplete(w, s, combineInvalid)
		return
	}
	consumePositions(w, s, e, sl, active, nil)
	rate := (effectiveSpecial(e, 2) + 1) / 6
	if _, success := combine.Roll(w.Rand(), rate); !success {
		sendCombineComplete(w, s, combineFailed)
		return
	}
	e.Carry[sl[0]] = world.Item{Index: int16(3200 + id)}
	sendCarrySlot(w, s, e, sl[0])
	sendCombineComplete(w, s, combineSuccess)
}

func (d *Dispatcher) combineItemLindy(w *world.World, s *world.Session, _ protocol.Header, payload []byte) {
	e, it, sl, active, ok := d.variantInputs(w, s, payload)
	if !ok {
		return
	}
	if e.ClassMaster != classMasterArch || e.Level < 354 || !combine.MatchLindy(it[:]) {
		sendCombineComplete(w, s, combineInvalid)
		return
	}
	unlock355 := e.ArchLv355 == 0 && e.Level >= 354
	unlock370 := !unlock355 && e.ArchLv370 == 0 && e.Level >= 369 && e.Fame > 0
	if !unlock355 && !unlock370 {
		sendCombineComplete(w, s, combineInvalid)
		return
	}
	// Each recipe position must represent a distinct ingredient. A forged
	// packet must not reuse the same sapphire stack for several positions.
	var used [world.MaxCarry]bool
	for _, i := range active {
		if used[sl[i]] {
			sendCombineComplete(w, s, combineInvalid)
			return
		}
		used[sl[i]] = true
	}
	staged := *e
	for _, i := range active {
		staged.Carry[sl[i]] = world.Item{}
	}
	if unlock355 {
		staged.ArchLv355 = 1
		cape := int16(3193)
		switch e.Clan {
		case 7:
			cape = 3191
		case 8:
			cape = 3192
		}
		staged.Equip[reinoCapeSlot] = world.Item{Index: cape}
	} else if unlock370 {
		staged.ArchLv370 = 1
		staged.Fame--
	}
	d.refreshScore(&staged)
	d.saveArchQuest(w, s, e, staged, func(w *world.World, s *world.Session, saved bool) {
		for _, i := range active {
			sendCarrySlot(w, s, e, sl[i])
		}
		if !saved {
			sendCombineComplete(w, s, combineFailed)
			return
		}
		if unlock355 {
			d.sendSlot(w, s, world.ItemPlaceEquip, reinoCapeSlot, e.Equip[reinoCapeSlot])
			d.refreshEquip(w, s, e)
		}
		d.sendEtc(w, s, e)
		sendCombineComplete(w, s, combineSuccess)
		d.sendChatText(w, s, "Liberacao de nivel concluida.")
	})
}

// Ehre is implemented separately below because each recipe has a distinct output.
func (d *Dispatcher) combineItemEhre(w *world.World, s *world.Session, _ protocol.Header, payload []byte) {
	e, it, sl, active, ok := d.variantInputs(w, s, payload)
	if !ok {
		return
	}
	id := combine.MatchEhre(it[:])
	if id == 0 {
		sendCombineComplete(w, s, combineInvalid)
		return
	}
	if id == 5 && (e.Exp < 5_000_000 || e.ClassMaster == classMasterMortal || e.ClassMaster == classMasterArch || e.Level < 39) {
		sendCombineComplete(w, s, combineInvalid)
		return
	}
	if (id == 6 || id == 7) && e.Coin < 1_000_000 {
		sendCombineComplete(w, s, combineInvalid)
		return
	}
	if id == 3 || id == 4 {
		hp := d.itemAbility(it[2], efHpAdd2)
		mp := d.itemAbility(it[2], efMpAdd2)
		crit := d.itemAbility(it[2], efCritical2)
		if hp >= 20 || mp >= 20 || crit >= 100 || (hp >= 10 && mp >= 10) || (hp >= 10 && crit >= 50) || (mp >= 10 && crit >= 50) {
			sendCombineComplete(w, s, combineInvalid)
			return
		}
	}
	consumePositions(w, s, e, sl, active, nil)
	rates := d.compRate.EhreRates()
	rate := rates[id]
	if id == 6 || id == 7 {
		e.Coin -= 1_000_000
		d.sendEtc(w, s, e)
	}
	if id == 5 {
		e.Exp -= 5_000_000
		rate = ehreBlessedRate(e.Level, rate)
		e.Level = level.ForExpTier(e.Exp, e.ClassMaster)
		// CheckGetLevel + SetCircletSubGod (_MSG_CombineItemEhre.cpp:162-165).
		// ForExpTier already lands on the level the exp pays for, so this only
		// levels (and only adds the diadem) if the curve says it should.
		d.applyLevelUps(w, s, e)
		d.refreshScore(e)
		d.sendEtc(w, s, e)
		d.sendScore(w, s, e)
	}
	if _, success := combine.Roll(w.Rand(), rate); !success {
		if id == 5 {
			e.Carry[sl[2]] = it[2]
			sendCarrySlot(w, s, e, sl[2])
		}
		sendCombineComplete(w, s, combineFailed)
		return
	}
	if id == 8 {
		e.Soul = ehreSoulSwap(e.Soul, it[0].Index, it[1].Index, it[2].Index)
		sendCombineComplete(w, s, combineSuccess)
		w.SaveCharacterAsync(s)
		return
	}
	out := sl[2]
	if id == 6 || id == 7 {
		out = sl[0]
	}
	var result world.Item
	switch id {
	case 1:
		result = world.Item{Index: 412, Effects: [3]world.Effect{{Effect: 61, Value: 10}}}
	case 2:
		result = world.Item{Index: 4148, Effects: [3]world.Effect{{Effect: 61, Value: 10}}}
	case 3, 4:
		result = it[2]
		for i := 0; i < 2; i++ {
			switch it[i].Index {
			case 661:
				ehreAddEffect(&result, efMpAdd2, 2, 20)
			case 662:
				ehreAddEffect(&result, efHpAdd2, 2, 20)
			case 663:
				ehreAddEffect(&result, efCritical2, 10, 100)
			}
		}
		refine.Set(&result, 7, 0)
	case 5:
		result = it[2]
		result.Effects[0].Effect = 43
		refine.Set(&result, refine.Level(result)+1, 0)
	case 6:
		result = it[0]
		result.Effects[2].Value = uint8(11 + (int(it[1].Index) - 4190))
	case 7:
		result = it[0]
		result.Effects[2].Value = 0
	}
	e.Carry[out] = result
	sendCombineComplete(w, s, combineSuccess)
	sendCarrySlot(w, s, e, out)
}

func ehreAddEffect(it *world.Item, eff uint8, add, maxValue int) {
	for i := 1; i < 3; i++ {
		if it.Effects[i].Effect == eff {
			v := int(it.Effects[i].Value) + add
			if v > maxValue {
				v = maxValue
			}
			it.Effects[i].Value = uint8(v)
			return
		}
	}
	for i := 1; i < 3; i++ {
		if it.Effects[i].Effect == 0 {
			it.Effects[i] = world.Effect{Effect: eff, Value: uint8(add)}
			return
		}
	}
}

// ehreBlessedRate is recipe 5's level-tiered success rate
// (_MSG_CombineItemEhre.cpp:135-151). The last tier only applies up to
// MAX_CLEVEL; above it the legacy keeps g_pEhreRate[5] (base).
func ehreBlessedRate(lvl int32, base int) int {
	switch {
	case lvl < 150:
		return 30
	case lvl < 160:
		return 35
	case lvl < 170:
		return 40
	case lvl < 180:
		return 50
	case lvl < 190:
		return 70
	case lvl <= level.MaxCLevel:
		return 100
	default:
		return base
	}
}

// ehreSoulSwap applies recipe 8 (troca de alma). The legacy recognizes only ten
// stone orders (_MSG_CombineItemEhre.cpp:321-349); any other order still
// consumes the stones but leaves extra.Soul untouched, so the current soul is
// kept instead of being reset to SOUL_NULL.
func ehreSoulSwap(current uint8, a, b, c int16) uint8 {
	if soul := ehreSoul(a, b, c); soul != 0 {
		return soul
	}
	return current
}

// ehreSoul returns the soul for one of the ten legacy stone orders, or 0
// (SOUL_NULL) when the order is not recognized.
func ehreSoul(a, b, c int16) uint8 {
	switch [3]int16{a, b, c} {
	case [3]int16{2441, 2441, 2441}:
		return 8
	case [3]int16{2442, 2442, 2442}:
		return 11
	case [3]int16{2443, 2443, 2443}:
		return 14
	case [3]int16{2444, 2444, 2444}:
		return 7
	case [3]int16{2441, 2442, 2443}:
		return 10
	case [3]int16{2441, 2443, 2444}:
		return 17
	case [3]int16{2442, 2443, 2444}:
		return 2
	case [3]int16{2442, 2441, 2443}:
		return 3
	case [3]int16{2443, 2442, 2444}:
		return 5
	case [3]int16{2444, 2441, 2443}:
		return 4
	}
	return 0
}

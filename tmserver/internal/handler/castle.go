package handler

import (
	"context"
	"fmt"

	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/content"
	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/protocol"
	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/world"
)

var castleQuestBox = areaBox{2180, 1160, 2296, 1269}

// castleNoticeBox is the SendNoticeArea box of CCastleZakum::MobKilled
// (CCastleZakum.cpp:219), a little wider than castleQuestBox.
var castleNoticeBox = areaBox{2176, 1160, 2300, 1276}

// castleQuestRooms is CastleQuestPosition (CCastleZakum.cpp:46-63). The first
// room keeps the legacy's reversed Y (1270 before 1246), so, like in CheckMove,
// it never matches and the entrance hall behind the main gate stays open to
// everyone; only the eight inner rooms are guarded.
var castleQuestRooms = [...]areaBox{
	{2221, 1270, 2259, 1246},
	{2217, 1212, 2234, 1235}, {2186, 1212, 2205, 1232},
	{2192, 1171, 2212, 1193}, {2221, 1171, 2238, 1198},
	{2245, 1212, 2261, 1234}, {2273, 1210, 2291, 1232},
	{2268, 1171, 2287, 1193}, {2240, 1171, 2258, 1198},
}

// castleGate is one Castle Zakum gate seeded from InitItem.csv, with the legacy
// CItem.Delay of the minute re-lock (ProcessSecMinTimer.cpp:2650-2718).
type castleGate struct {
	id    int
	delay bool
}

// isCastleGateKey reports whether a gate's EF_KEYID routes it through
// CCastleZakum::OpenCastleGate (CCastleZakum.cpp:79): 10 is the main gate, 11..14
// the inner ones.
func isCastleGateKey(key int) bool { return key >= 10 && key <= 14 }

// LockCastleGatesBoot locks the Castle Zakum gates seeded from InitItem.csv, as
// the legacy boot does for every gate whose EF_KEYID is below 15
// (Server.cpp:7961-7979), and registers them for the minute re-lock. Only the
// castle gates are locked here: the other keyed gates (guild entrances, dungeon
// and Orc doors) keep the current open-at-boot behaviour. Run it after
// seedWorldItems and before Serve.
func (d *Dispatcher) LockCastleGatesBoot(w *world.World) {
	d.castleGates = d.castleGates[:0]
	for id := 1; id < world.MaxItem; id++ {
		g := w.GroundItem(id)
		if g == nil || !g.Static || !isCastleGateKey(d.itemAbility(g.Item, efKeyID)) {
			continue
		}
		g.State = world.StateLocked
		d.castleGates = append(d.castleGates, castleGate{id: id})
	}
	if len(d.castleGates) > 0 {
		d.log.Info("castle gates locked", "count", len(d.castleGates))
	}
}

// relockCastleGates is the minute pass of the legacy "Close Gates" region
// (ProcessSecMinTimer.cpp:2650-2718) for the castle gates: an open gate is marked
// on the first pass and locked on the next one, so it stays open one to two
// minutes. The legacy then multicasts a MSG_CreateItem with the new state; the Go
// server does not send gates in CreateItem yet, so only the server state changes.
func (d *Dispatcher) relockCastleGates(w *world.World) {
	for i := range d.castleGates {
		cg := &d.castleGates[i]
		g := w.GroundItem(cg.id)
		if g == nil || g.State != world.StateOpen {
			continue
		}
		if !cg.delay {
			cg.delay = true
			continue
		}
		g.State = world.StateLocked
		cg.delay = false
	}
}

// openCastleGate ports CCastleZakum::OpenCastleGate (CCastleZakum.cpp:72-208),
// which _MSG_UpdateItem runs before anything else and without looking at the
// gate state. The main gate (EF_KEYID 10) takes any Emblema_do_Dragão and starts
// the quest level stamped in its EF_QUEST; an inner gate (11..14) only takes a
// key stamped with the running level. Without a matching key the player gets
// _NN_No_Key. EF_QUEST is read like BASE_GetItemAbility: an unstamped key is 0.
//
// The legacy keeps CastleQuestLevel at its last value after a quest ends, so a
// stale stamped key could still open an inner gate of an idle castle; here the
// level is -1 while idle and the inner gates refuse every key.
func (d *Dispatcher) openCastleGate(w *world.World, s *world.Session, e *world.Entity, g *world.GroundItem, gateKey int, payload []byte) {
	level, _, _ := d.events.castle.State()
	slot, quest := -1, 0
	for i := 0; i < activeCarryLimit(e); i++ {
		it := e.Carry[i]
		if it.Empty() || d.itemAbility(it, efKeyID) != gateKey {
			continue
		}
		q := d.itemAbility(it, efQuest)
		if gateKey != 10 && q != level {
			continue
		}
		slot, quest = i, q
		break
	}
	if slot < 0 {
		if g.Item.Index != 773 {
			d.sendClientMessage(w, s, noKey)
		}
		return
	}
	if gateKey == 10 {
		if quest < 0 || quest >= len(d.castleQuests) {
			return
		}
		if level >= 0 {
			// Someone is already inside: name the leader and the party size, and
			// keep the key (CCastleZakum.cpp:111-127).
			count := 0
			for _, member := range d.castleParty[:world.MaxParty] {
				if member > 0 && member < world.MaxUser {
					count++
				}
			}
			d.sendClientMessage(w, s, fmt.Sprintf(zakumQuestBy, d.castleState.LeaderName, count))
			return
		}
		d.openCastleQuest(w, s, e, quest)
	}
	e.Carry[slot] = world.Item{} // consume the key
	d.sendSlot(w, s, world.ItemPlaceCarry, slot, e.Carry[slot])
	d.openGate(w, s, g, payload)
}

func (d *Dispatcher) openCastleQuest(w *world.World, _ *world.Session, entrant *world.Entity, level int) {
	if level < 0 || level >= len(d.castleQuests) {
		return
	}
	// State reports the level of the running quest, or -1 when idle: a castle
	// already in progress refuses a second entrance.
	activeLevel, _, _ := d.events.castle.State()
	if activeLevel >= 0 {
		return
	}
	q := d.castleQuests[level]
	leader := entrant
	if entrant.Leader > 0 && entrant.Leader < world.MaxUser {
		if partyLeader := w.Entity(entrant.Leader); partyLeader != nil {
			leader = partyLeader
		}
	}
	d.cleanupCastle(w)
	skipped := 0
	for gen := q.MobInitial; gen <= q.MobEnd; gen++ {
		if !castleGeneratorInside(w, gen) {
			skipped++
			continue
		}
		for range 2 {
			if id := w.SpawnGeneratorLeader(gen); id >= 0 {
				d.revealSpawned(w, []int{id})
			}
		}
	}
	// The boss generator may sit outside [MobInitial, MobEnd]: level 0 names the
	// Zakum_Lord (generator 4) as Boss1/Boss2 while its mobs are 1562..1607. The
	// cleanup above despawns everything in the castle and the Zakum_Lord never
	// regenerates (MinuteGenerate -1), so without this the boss would never exist
	// and the quest could only end on the timer. The legacy GenerateMob loop only
	// covers the range (CCastleZakum.cpp:146-153): this is a deliberate divergence.
	for i, gen := range q.Boss {
		if gen >= q.MobInitial && gen <= q.MobEnd || i == 1 && gen == q.Boss[0] {
			continue
		}
		if !castleGeneratorInside(w, gen) {
			skipped++
			continue
		}
		for range 2 {
			if id := w.SpawnGeneratorLeader(gen); id >= 0 {
				d.revealSpawned(w, []int{id})
			}
		}
	}
	if skipped > 0 {
		d.log.Warn("castle quest generators outside the castle skipped",
			"level", level, "mob_initial", q.MobInitial, "mob_end", q.MobEnd, "skipped", skipped)
	}
	d.events.castle.Open(level, q.QuestTime)
	d.castleParty = [world.MaxParty + 1]int{}
	d.castleParty[world.MaxParty] = leader.ID
	copy(d.castleParty[:], leader.PartyList[:])
	body := protocol.EncodeStandardParm(q.QuestTime)
	for _, conn := range d.castleParty {
		if s := w.Session(conn); s != nil && s.Mode == world.UserPlay {
			w.SendTo(s, protocol.Header{Type: protocol.MsgStartTime, ID: protocol.IDScene}, body)
		}
	}
	d.persistCastle(w, int32(level), q.QuestTime-1, false, leader.Name)
}

// castleGeneratorInside reports whether generator gen exists and spawns inside
// castleQuestBox (the same first waypoint SpawnGeneratorLeader uses). The legacy
// GenerateMob spawns whatever the CastleQuest.txt range names. The level 0 once
// pointed at the city merchants of NPCGener.txt (6058..6098) and at generators
// that do not exist (6099..6105); it now names the castle blocks 1562..1607.
// cleanupCastle only clears castleQuestBox, so a generator outside it would
// leave duplicate NPCs in the cities until a restart (issue #557).
func castleGeneratorInside(w *world.World, gen int) bool {
	g := w.GeneratorAt(gen)
	if g == nil || g.LeaderTmpl == nil {
		return false
	}
	for i := range g.SegX {
		if g.SegX[i] != 0 {
			return castleQuestBox.contains(g.SegX[i], g.SegY[i])
		}
	}
	return false
}

func (d *Dispatcher) tickCastle(w *world.World) {
	if d.events.castle.TickSecond() {
		d.cleanupCastle(w)
		d.persistCastle(w, -1, -1, false, "")
	}
	if d.tickCount%weatherTickPeriod == 0 {
		d.relockCastleGates(w)
		if d.events.castle.TickMinute() {
			d.cleanupCastle(w)
			d.persistCastle(w, -1, -1, false, "")
		}
	}
}

// castleMoveAllowed ports CCastleZakum::CheckMove (CCastleZakum.cpp:377-394,
// called from _MSG_Action.cpp:238): only the last registered castle party may
// step into a castle room. It does not look at whether a quest is running, so
// with the castle free the rooms stay closed to everyone but the last group to
// enter, and to everyone before the first quest (issue #558).
func (d *Dispatcher) castleMoveAllowed(conn int, x, y int16) bool {
	for _, member := range d.castleParty {
		if member != 0 && member == conn {
			return true
		}
	}
	for _, room := range castleQuestRooms {
		if room.contains(x, y) {
			return false
		}
	}
	return true
}

func (d *Dispatcher) cleanupCastle(w *world.World) {
	d.clearArea(w, castleQuestBox)
	var ids []int
	w.ForEachMob(func(id int, e *world.Entity) {
		if castleQuestBox.contains(e.X, e.Y) {
			ids = append(ids, id)
		}
	})
	for _, id := range ids {
		w.DespawnMob(id, 3)
	}
}

func (d *Dispatcher) castleBossKilled(w *world.World, reward, mob *world.Entity) {
	level, _, _ := d.events.castle.State()
	if level < 0 || level >= len(d.castleQuests) {
		return
	}
	q := d.castleQuests[level]
	if mob.GenIndex != int16(q.Boss[0]) && mob.GenIndex != int16(q.Boss[1]) {
		return
	}
	// SendNoticeArea is a SendClientMessage (a panel) to every player whose
	// position is in the box (SendFunc.cpp:247-257).
	msg := fmt.Sprintf(castleQuestKilled, reward.Name)
	w.ForEachPlaying(-1, func(s *world.Session, e *world.Entity) {
		if castleNoticeBox.contains(e.X, e.Y) {
			d.sendClientMessage(w, s, msg)
		}
	})
	d.events.castle.MarkClear()
	d.rewardCastlePlayer(w, reward, q)
	if q.PartyPrize {
		for i := 0; i < world.MaxParty; i++ {
			id := d.castleParty[i]
			if id == 0 || id == reward.ID {
				continue
			}
			if e := w.Entity(id); e != nil {
				d.rewardCastlePlayer(w, e, q)
			}
		}
	}
	d.persistCastle(w, int32(level), 0, true, reward.Name)
}

func (d *Dispatcher) castleKeyDrop(w *world.World, reward *world.Entity, it world.Item) bool {
	level, _, _ := d.events.castle.State()
	key := d.itemAbility(it, efKeyID)
	if level < 0 || key < 11 || key > 14 {
		return false
	}
	slot := firstFreeTradeSlot(reward)
	if slot < 0 {
		return false
	}
	// The legacy overwrites effect slot 0 with EF_QUEST. EF_KEYID remains
	// discoverable from the item's catalog base effects through itemAbility.
	it.Effects[0] = world.Effect{Effect: efQuest, Value: uint8(level)}
	reward.Carry[slot] = it
	if s := w.Session(reward.ID); s != nil {
		d.sendSlot(w, s, world.ItemPlaceCarry, slot, it)
	}
	return true
}

func (d *Dispatcher) rewardCastlePlayer(w *world.World, e *world.Entity, q content.CastleQuest) {
	s := w.Session(e.ID)
	for _, prize := range q.Prize {
		if prize.Index == 0 {
			continue
		}
		slot := firstFreeTradeSlot(e)
		if slot < 0 {
			break
		}
		it := world.Item{Index: prize.Index}
		for i, effect := range prize.Effects {
			it.Effects[i] = world.Effect{Effect: effect[0], Value: effect[1]}
		}
		e.Carry[slot] = it
		if s != nil {
			d.sendSlot(w, s, world.ItemPlaceCarry, slot, it)
		}
	}
	if idx := int(e.ClassMaster); idx < len(q.ExpPrize) && q.ExpPrize[idx] != 0 {
		if !archExpLocked(e) {
			e.Exp += q.ExpPrize[idx]
		}
		if s != nil {
			d.sendClientMessage(w, s, fmt.Sprintf(getExp, q.ExpPrize[idx]))
		}
	}
	// Like CCastleZakum.cpp:244-255: past the 2G cap the gold is not paid at all.
	if q.CoinPrize != 0 {
		if int64(e.Coin)+int64(q.CoinPrize) <= coinCap {
			e.Coin += q.CoinPrize
			if s != nil {
				d.sendClientMessage(w, s, fmt.Sprintf(receiveGold, q.CoinPrize))
			}
		} else if s != nil {
			d.sendClientMessage(w, s, cantGetMoreThan2G)
		}
	}
	if s != nil {
		d.sendScore(w, s, e)
		d.sendEtc(w, s, e)
	}
}

func (d *Dispatcher) persistCastle(w *world.World, level int32, timeLeft int32, cleared bool, leader string) {
	state := world.CastleQuestState{Level: level, TimeLeft: timeLeft, Clear: cleared, LeaderName: leader}
	d.castleState = state
	p := w.Persistence()
	if p == nil {
		return
	}
	w.GoDetached(func() func(*world.World) {
		if err := p.SaveCastleQuestState(context.Background(), state); err != nil {
			return func(*world.World) { d.log.Warn("castle quest persistence failed", "err", err) }
		}
		return nil
	})
}

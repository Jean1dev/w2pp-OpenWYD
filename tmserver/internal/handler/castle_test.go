package handler

import (
	"context"
	"io"
	"log/slog"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/content"
	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/protocol"
	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/world"
)

func TestCastleOpenSpawnAndBossReward(t *testing.T) {
	d, _, leader := mobKilledWorld(t)
	// The generator has to spawn inside castleQuestBox (issue #557), so this
	// world is full size.
	w := world.New(world.Config{GridDim: 4096}, slog.New(slog.DiscardHandler), nil, d.Handle)
	d.castleQuests = []content.CastleQuest{{
		MobInitial: 0, MobEnd: 0, Boss: [2]int{0, 0}, QuestTime: 2,
		Prize: []content.CastlePrize{{Index: 5338}}, CoinPrize: 50,
		ExpPrize: [6]int64{0, 100},
	}}
	w.RegisterGenerators([]*world.Generator{{
		MinGroup: 0, MaxGroup: 0, MaxNumMob: 2,
		SegX: [5]int16{2239}, SegY: [5]int16{1186}, LeaderTmpl: expMobTemplate(10, 0, 0),
	}})
	leader.ID, leader.ClassMaster = 1, 1
	d.openCastleQuest(w, nil, leader, 0)
	level, left, _ := d.events.castle.State()
	if level != 0 || left != 1 {
		t.Fatalf("castle state = level %d left %d, want 0/1", level, left)
	}
	var bosses []*world.Entity
	w.ForEachMob(func(_ int, e *world.Entity) { bosses = append(bosses, e) })
	if len(bosses) != 2 {
		t.Fatalf("spawned mobs = %d, want two", len(bosses))
	}
	d.castleBossKilled(w, leader, bosses[0])
	if leader.Carry[0].Index != 5338 || leader.Coin != 50 || leader.Exp != 100 {
		t.Fatalf("reward = item %d coin %d exp %d", leader.Carry[0].Index, leader.Coin, leader.Exp)
	}
}

func TestCarryCastleKeyRequiresQuestStamp(t *testing.T) {
	d := New(Config{})
	e := &world.Entity{}
	e.Carry[0] = world.Item{Index: 1, Effects: [3]world.Effect{{Effect: efKeyID, Value: 11}, {Effect: efQuest, Value: 2}}}
	if got := d.carryKeySlot(e, 11, 2); got != 0 {
		t.Fatalf("matching key slot = %d, want 0", got)
	}
	if got := d.carryKeySlot(e, 11, 3); got != -1 {
		t.Fatalf("wrong-quest key slot = %d, want -1", got)
	}
}

// TestCastleMoveGuardsRoomsWhileIdle: CheckMove does not look at the quest
// state, so the rooms are closed with the castle free too: to everyone before the
// first quest, and to everyone but the last registered party after one (ZK-05).
// The first room keeps the legacy's reversed Y and never matches.
func TestCastleMoveGuardsRoomsWhileIdle(t *testing.T) {
	d := New(Config{})
	room := castleQuestRooms[1]
	if d.castleMoveAllowed(8, room.x1, room.y1) {
		t.Fatal("castle room open before any quest")
	}
	if !d.castleMoveAllowed(8, 2240, 1260) {
		t.Fatal("entrance hall (first room, reversed Y in the legacy) was guarded")
	}
	if !d.castleMoveAllowed(8, 2226, 1240) {
		t.Fatal("cell outside every room was guarded")
	}
	d.castleParty[world.MaxParty] = 7 // the last quest's leader; the quest is over
	if d.castleMoveAllowed(8, room.x1, room.y1) {
		t.Fatal("outsider entered a room of the idle castle")
	}
	if !d.castleMoveAllowed(7, room.x1, room.y1) {
		t.Fatal("last registered party member was kept out of the idle castle")
	}
}

func TestCastleMoveRejectsIntruder(t *testing.T) {
	d := New(Config{})
	d.events.castle.Open(0, 10)
	d.castleParty[world.MaxParty] = 7
	room := castleQuestRooms[1]
	if d.castleMoveAllowed(8, room.x1, room.y1) {
		t.Fatal("intruder was allowed into active castle room")
	}
	if !d.castleMoveAllowed(7, room.x1, room.y1) {
		t.Fatal("quest member was rejected from active castle room")
	}
}

// TestCastleQuestSkipsGeneratorsOutsideCastle: the shipped CastleQuest.txt level
// 0 names generators 6058..6105, which in NPCGener.txt are city merchants or do
// not exist. Spawning them would leave copies in the cities, since cleanupCastle
// only clears the castle box (issue #557).
func TestCastleQuestSkipsGeneratorsOutsideCastle(t *testing.T) {
	d, w, leader := mobKilledWorld(t)
	d.castleQuests = []content.CastleQuest{{MobInitial: 0, MobEnd: 2, Boss: [2]int{2, 2}, QuestTime: 300}}
	w.RegisterGenerators([]*world.Generator{{
		MaxNumMob: 1, SegX: [5]int16{10}, SegY: [5]int16{10}, LeaderTmpl: expMobTemplate(10, 0, 0),
	}})
	leader.ID = 1
	d.openCastleQuest(w, nil, leader, 0)
	n := 0
	w.ForEachMob(func(int, *world.Entity) { n++ })
	if n != 0 {
		t.Fatalf("spawned %d mobs from generators outside the castle, want 0", n)
	}
	if level, _, _ := d.events.castle.State(); level != 0 {
		t.Fatalf("castle level = %d, want the quest open at level 0", level)
	}
}

// castleGateCatalog mirrors ItemList.csv: the gates and the emblems carry
// EF_KEYID in their base effects.
func castleGateCatalog() map[int][]content.BaseEffect {
	return map[int][]content.BaseEffect{
		471: {{Eff: efKeyID, Val: 9}},  // Entrada_de_Guilda
		751: {{Eff: efKeyID, Val: 10}}, // Emblema_do_Dragão
		752: {{Eff: efKeyID, Val: 11}}, // Emblema_da_Fênix_LV1
		757: {{Eff: efKeyID, Val: 10}}, // Portão_dos_2_Castelos
		758: {{Eff: efKeyID, Val: 11}}, // Porta_do_Primeiro_Teste
	}
}

func questKey(index int16, quest uint8) world.Item {
	return world.Item{Index: index, Effects: [3]world.Effect{{Effect: efQuest, Value: quest}}}
}

// startCastleGateServer seeds one gate at the tester's spawn (5,5) and runs setup
// on the dispatcher before the loop starts, returning the gate's wire ItemID.
func startCastleGateServer(t *testing.T, persist world.Persistence, gate int16, state int16, setup func(*Dispatcher)) (string, func(), int32) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	d := New(Config{
		Log: log, ItemEffects: castleGateCatalog(),
		CastleQuests: []content.CastleQuest{{MobInitial: 1, MobEnd: 0, QuestTime: 300}},
	})
	w := world.New(world.Config{GridDim: 16}, log, persist, d.Handle)
	id := w.SeedWorldItem(world.Item{Index: gate}, 5, 5, state)
	if setup != nil {
		setup(d)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { _ = w.Serve(ctx, ln); close(done) }()
	stop := func() {
		cancel()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Error("server did not stop")
		}
	}
	return ln.Addr().String(), stop, int32(world.GroundItemIDOffset + id)
}

func openGateRequest(t *testing.T, c net.Conn, itemID int32) {
	t.Helper()
	send(t, c, protocol.MsgUpdateItem, (&protocol.MsgUpdateItemBody{ItemID: itemID, State: world.StateOpen}).Encode())
}

// TestCastleMainGateStartsQuestWhateverItsState: CCastleZakum::OpenCastleGate runs
// before the gate state is read (_MSG_UpdateItem.cpp:47), so even an open main
// gate takes the Emblema_do_Dragão, starts the quest and sends StartTime (ZK-01).
func TestCastleMainGateStartsQuestWhateverItsState(t *testing.T) {
	for _, state := range []int16{world.StateOpen, world.StateLocked} {
		addr, stop, itemID := startCastleGateServer(t, carryDB(questKey(751, 0)), 757, state, nil)
		c := enterWorld(t, addr)
		openGateRequest(t, c, itemID)
		if got := int32(le(expect(t, c, protocol.MsgStartTime))); got != 300 {
			t.Errorf("state %d: StartTime = %d, want 300", state, got)
		}
		if _, slot, index, _ := sendItemSlotAmount(expect(t, c, protocol.MsgSendItem)); slot != 0 || index != 0 {
			t.Errorf("state %d: key SendItem slot=%d index=%d, want slot 0 cleared", state, slot, index)
		}
		if state == world.StateLocked {
			expect(t, c, protocol.MsgUpdateItem) // the locked gate opens: echo
		}
		c.Close()
		stop()
	}
}

// TestCastleGateWithoutKeySendsNoKeyText: without the emblem the legacy answers
// with the _NN_No_Key text panel and the gate stays as it was (ZK-03).
func TestCastleGateWithoutKeySendsNoKeyText(t *testing.T) {
	addr, stop, itemID := startCastleGateServer(t, carryDB(), 757, world.StateOpen, nil)
	defer stop()
	c := enterWorld(t, addr)
	defer c.Close()

	openGateRequest(t, c, itemID)
	if got := cstr(expect(t, c, protocol.MsgMessagePanel)); got != noKey {
		t.Fatalf("panel = %q, want %q", got, noKey)
	}
}

// TestCastleInnerGateRefusesKeyOfAnotherLevel: an inner key whose EF_QUEST is not
// the running level is not a key at all (CCastleZakum.cpp:91-103): no-key text,
// the emblem stays and the gate stays locked (ZK-04).
func TestCastleInnerGateRefusesKeyOfAnotherLevel(t *testing.T) {
	addr, stop, itemID := startCastleGateServer(t, carryDB(questKey(752, 3)), 758, world.StateLocked, nil)
	defer stop()
	c := enterWorld(t, addr)
	defer c.Close()

	openGateRequest(t, c, itemID)
	for {
		ty, payload, ok := readMaybe(t, c)
		if !ok {
			t.Fatal("no _NN_No_Key panel")
		}
		switch ty {
		case protocol.MsgSendItem, protocol.MsgUpdateItem:
			t.Fatalf("inner gate took the wrong-level key (%#x)", ty)
		case protocol.MsgMessagePanel:
			if got := cstr(payload); got != noKey {
				t.Fatalf("panel = %q, want %q", got, noKey)
			}
			return
		}
	}
}

// TestCastleMainGateBusyNamesTheLeader: with a quest running, the main gate keeps
// the emblem and names who is inside (_SD_Zakum_Quest_by_S_N, CCastleZakum.cpp:111-127).
func TestCastleMainGateBusyNamesTheLeader(t *testing.T) {
	db := carryDB(questKey(751, 0))
	// The running quest comes back from persistence like after a restart; the
	// boot load is what fills castleState.LeaderName.
	db.castle = world.CastleQuestState{Level: 0, TimeLeft: 299, LeaderName: "Lider"}
	addr, stop, itemID := startCastleGateServer(t, db, 757, world.StateLocked, func(d *Dispatcher) {
		d.castleParty = [world.MaxParty + 1]int{0: 900, 1: 901, world.MaxParty: 902}
	})
	defer stop()
	c := enterWorld(t, addr)
	defer c.Close()

	openGateRequest(t, c, itemID)
	want := "Agora Lider e 2 est\xe3o progredindo na quest."
	if got := cstr(expect(t, c, protocol.MsgMessagePanel)); got != want {
		t.Fatalf("panel = %q, want %q", got, want)
	}
	if ty, _, ok := readMaybe(t, c); ok && (ty == protocol.MsgSendItem || ty == protocol.MsgStartTime) {
		t.Fatalf("busy castle consumed the key or restarted the quest (%#x)", ty)
	}
}

// TestLockCastleGatesBootAndRelock: the castle gates are locked at boot
// (Server.cpp:7961-7979) and an opened one locks again on the second minute
// pass (ProcessSecMinTimer.cpp:2650-2718). Other keyed gates are left alone.
func TestLockCastleGatesBootAndRelock(t *testing.T) {
	d := New(Config{Log: slog.New(slog.DiscardHandler), ItemEffects: castleGateCatalog()})
	w := world.New(world.Config{GridDim: 16}, slog.New(slog.DiscardHandler), nil, nil)
	guild := w.SeedWorldItem(world.Item{Index: 471}, 1, 1, world.StateOpen)
	mainGate := w.SeedWorldItem(world.Item{Index: 757}, 2, 2, world.StateOpen)
	inner := w.SeedWorldItem(world.Item{Index: 758}, 3, 3, world.StateOpen)

	d.LockCastleGatesBoot(w)
	if got := w.GroundItem(mainGate).State; got != world.StateLocked {
		t.Fatalf("main gate state = %d, want locked", got)
	}
	if got := w.GroundItem(inner).State; got != world.StateLocked {
		t.Fatalf("inner gate state = %d, want locked", got)
	}
	if got := w.GroundItem(guild).State; got != world.StateOpen {
		t.Fatalf("guild entrance state = %d, want it left open", got)
	}

	w.GroundItem(mainGate).State = world.StateOpen
	d.relockCastleGates(w)
	if got := w.GroundItem(mainGate).State; got != world.StateOpen {
		t.Fatalf("after one minute pass state = %d, want still open", got)
	}
	d.relockCastleGates(w)
	if got := w.GroundItem(mainGate).State; got != world.StateLocked {
		t.Fatalf("after two minute passes state = %d, want locked", got)
	}
}

// TestCastleQuestSpawnsBossOutsideRange: level 0 names the Zakum_Lord
// (generator 4) as its boss while the mobs are 1562..1607. The boss outside the
// range is spawned too, once even when Boss1 == Boss2, so the quest can be cleared.
func TestCastleQuestSpawnsBossOutsideRange(t *testing.T) {
	d, _, leader := mobKilledWorld(t)
	w := world.New(world.Config{GridDim: 4096}, slog.New(slog.DiscardHandler), nil, d.Handle)
	d.castleQuests = []content.CastleQuest{{MobInitial: 1, MobEnd: 1, Boss: [2]int{0, 0}, QuestTime: 300}}
	w.RegisterGenerators([]*world.Generator{
		{MaxNumMob: 2, SegX: [5]int16{2239}, SegY: [5]int16{1186}, LeaderTmpl: expMobTemplate(10, 0, 0)}, // boss
		{MaxNumMob: 4, SegX: [5]int16{2254}, SegY: [5]int16{1264}, LeaderTmpl: expMobTemplate(10, 0, 0)}, // range
	})
	leader.ID = 1
	d.openCastleQuest(w, nil, leader, 0)
	byGen := map[int16]int{}
	w.ForEachMob(func(_ int, e *world.Entity) { byGen[e.GenIndex]++ })
	if byGen[0] != 2 || byGen[1] != 2 {
		t.Fatalf("spawned per generator = %v, want 2 bosses (gen 0, once for Boss1 == Boss2) and 2 range mobs (gen 1)", byGen)
	}
}

// TestCastleBossKilledNoticesTheArea: CCastleZakum::MobKilled sends
// _SN_CastleQuest_Killed with the killer's name to every player in
// 2176,1160–2300,1276 (SendNoticeArea, CCastleZakum.cpp:218-219), and the
// leader gets _NS_GETEXP and _DN_receive_D_gold for the level's prizes
// (issue #564).
func TestCastleBossKilledNoticesTheArea(t *testing.T) {
	addr, d, w, _ := startKefraServer(t, newDB())
	inside := enterWorld(t, addr)
	defer inside.Close()
	outside := enterWorld(t, addr)
	defer outside.Close()
	drainTexts(t, inside)
	drainTexts(t, outside)

	runInLoop(t, w, func() {
		var players []*world.Entity
		w.ForEachPlaying(-1, func(_ *world.Session, e *world.Entity) { players = append(players, e) })
		if len(players) != 2 {
			t.Errorf("playing = %d, want 2", len(players))
			return
		}
		leader, far := players[0], players[1]
		if leader.ID > far.ID {
			leader, far = far, leader
		}
		leader.Name, leader.ClassMaster = "Heroi", 1
		leader.X, leader.Y = 2300, 1276 // the box's inclusive corner
		far.X, far.Y = 2301, 1276
		d.castleQuests = []content.CastleQuest{{
			Boss: [2]int{7, 7}, QuestTime: 300, CoinPrize: 50, ExpPrize: [6]int64{0, 100},
		}}
		d.events.castle.Open(0, 300)
		d.castleBossKilled(w, leader, &world.Entity{GenIndex: 7})
	})

	_, got := drainTexts(t, inside)
	want := []string{
		"Heroi derrotou Boss da Quest 2 Castelos..",
		"*** EXP + 100 ***",
		"Voc\xea recebeu 50 Gold.",
	}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("leader panels = %q, want %q", got, want)
	}
	if _, far := drainTexts(t, outside); len(far) != 0 {
		t.Fatalf("player outside the box got %q, want nothing", far)
	}
}

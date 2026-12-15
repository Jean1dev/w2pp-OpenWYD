package handler

import (
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"log/slog"
	"net"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/combine"
	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/content"
	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/protocol"
	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/rng"
	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/world"
)

// startServerCombineState boots a world whose single character is st, with the
// Release/ ItemList and CompRate behind the combine NPCs. odin, when non-nil,
// replaces the Odin catalog (the Composição recipes read only its Extra).
func startServerCombineState(t *testing.T, st world.CharacterState, odin *combine.Catalog) (string, *world.World) {
	t.Helper()
	root := filepath.Join("..", "..", "..", "Release", "Common")
	items, err := content.LoadItemList(filepath.Join(root, "ItemList.csv"))
	if err != nil {
		t.Skipf("ItemList.csv unavailable: %v", err)
	}
	comp, err := content.LoadCompRate(filepath.Join(root, "Settings", "CompRate.txt"))
	if err != nil {
		t.Skipf("CompRate.txt unavailable: %v", err)
	}
	db := newDB()
	db.loadResult = st
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	cat := NewCombineCatalog(items, comp)
	odinCat := cat
	if odin != nil {
		odinCat = *odin
	}
	d := New(Config{Log: log, CombineCatalog: cat, OdinCatalog: odinCat, CompRate: comp})
	w := world.New(world.Config{GridDim: 16}, log, db, d.Handle)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { _ = w.Serve(ctx, ln); close(done) }()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Error("server did not stop")
		}
	})
	return ln.Addr().String(), w
}

// seedFirstDraw returns a seed whose first Intn(n) is want.
func seedFirstDraw(t *testing.T, n, want int) uint32 {
	t.Helper()
	for seed := uint32(1); seed < 1_000_000; seed++ {
		if rng.NewSeeded(seed).Intn(n) == want {
			return seed
		}
	}
	t.Fatalf("no seed draws %d from Intn(%d)", want, n)
	return 0
}

// sendCombineState submits a combine of t with position i = carry slot i for
// every non-empty st.Carry[i] (i < MaxCombine), after reseeding the world RNG.
func sendCombineState(t *testing.T, c net.Conn, w *world.World, ty protocol.Type, st world.CharacterState, seed uint32) {
	t.Helper()
	runInLoop(t, w, func() { *w.Rand() = *rng.NewSeeded(seed) })
	var body protocol.MsgCombineItemBody
	for i := 0; i < protocol.MaxCombine; i++ {
		if st.Carry[i].Empty() {
			continue
		}
		body.Item[i] = wireFromItem(st.Carry[i])
		body.InvenPos[i] = uint8(i)
	}
	send(t, c, ty, body.Encode())
}

// combineTrace reads until silence and returns the panels, CombineComplete
// parms and carry SendItems in arrival order ("panel:…", "cc:N", "item:S:I").
func combineTrace(t *testing.T, c net.Conn) []string {
	t.Helper()
	var out []string
	for {
		h, p, ok := readMaybeHeader(t, c)
		if !ok {
			return out
		}
		switch h.Type {
		case protocol.MsgMessagePanel:
			out = append(out, "panel:"+cstr(p))
		case protocol.MsgCombineComplete:
			out = append(out, fmt.Sprintf("cc:%d", parmOf(t, p)))
		case protocol.MsgSendItem:
			if len(p) == 12 && binary.LittleEndian.Uint16(p[0:]) == protocol.ItemPlaceCarry {
				out = append(out, fmt.Sprintf("item:%d:%d", binary.LittleEndian.Uint16(p[2:]), binary.LittleEndian.Uint16(p[4:])))
			}
		}
	}
}

// textsAndSignals keeps only the panels and CombineComplete entries of a trace.
func textsAndSignals(trace []string) []string {
	var out []string
	for _, e := range trace {
		if strings.HasPrefix(e, "cc:") || strings.HasPrefix(e, "panel:") {
			out = append(out, e)
		}
	}
	return out
}

func sanc9(idx int16) world.Item {
	return world.Item{Index: idx, Effects: [3]world.Effect{{Effect: efSanc, Value: 9}}}
}

// TestCombineRollTexts pins issue #554: once a combine passes validation, the
// Agatha, Ailyn, Tiny and Shany outcomes say the legacy line before the
// signal — _NN_Processing_Complete before CombineComplete 1, _NN_CombineFailed
// before CombineComplete 2 (_MSG_CombineItemAgatha.cpp:105,122-125;
// _MSG_CombineItemAilyn.cpp:128,145-148; _MSG_CombineItemTiny.cpp:113,134;
// _MSG_CombineItemShany.cpp:99,109). The roll is forced through the seed: a
// first Intn(115) of 0 always passes, 114 (folded to 99) always fails.
func TestCombineRollTexts(t *testing.T) {
	ailyn := world.CharacterState{Coin: ailynCost}
	ailyn.Carry[0] = world.Item{Index: aylinTarget, Effects: [3]world.Effect{{Effect: efSanc, Value: 9}, {Effect: efDamage, Value: 11}}}
	ailyn.Carry[1] = world.Item{Index: aylinTarget, Effects: [3]world.Effect{{Effect: efSanc, Value: 9}, {Effect: efDamage, Value: 22}}}
	ailyn.Carry[2] = world.Item{Index: itemPedraDoSabio}
	for i := 3; i < 7; i++ {
		ailyn.Carry[i] = world.Item{Index: anctDiamond}
	}

	agatha := world.CharacterState{}
	agatha.Carry[0], agatha.Carry[1] = sanc9(1221), sanc9(1209) // Arch + mortal, as AGT-01
	for i := 2; i < 6; i++ {
		agatha.Carry[i] = world.Item{Index: 3140}
	}

	tiny := world.CharacterState{Coin: tinyCost}
	tiny.Carry[0], tiny.Carry[1], tiny.Carry[2] = sanc9(2491), sanc9(2451), sanc9(2451)

	shany := world.CharacterState{ClassMaster: classMasterCelestial}
	shany.Carry[0], shany.Carry[1], shany.Carry[2] = sanc9(540), sanc9(540), world.Item{Index: 540}
	for i := 3; i < 7; i++ {
		shany.Carry[i] = world.Item{Index: 413}
	}

	ok := []string{"panel:" + msgProcessingComplete, fmt.Sprintf("cc:%d", combineSuccess)}
	fail := []string{"panel:" + msgCombineFailed, fmt.Sprintf("cc:%d", combineFailed)}
	for _, tc := range []struct {
		name string
		ty   protocol.Type
		st   world.CharacterState
	}{
		{"ailyn", protocol.MsgCombineItemAilyn, ailyn},
		{"agatha", protocol.MsgCombineItemAgatha, agatha},
		{"tiny", protocol.MsgCombineItemTiny, tiny},
		{"shany", protocol.MsgCombineItemShany, shany},
	} {
		for _, out := range []struct {
			name string
			draw int
			want []string
		}{{"success", 0, ok}, {"failure", 114, fail}} {
			t.Run(tc.name+" "+out.name, func(t *testing.T) {
				st := tc.st
				st.Name, st.X, st.Y, st.HP, st.MaxHP, st.Level = "Hero", 5, 5, 1000, 1000, 360
				addr, w := startServerCombineState(t, st, nil)
				c := enterWorld(t, addr)
				defer c.Close()
				drainRaw(t, c)

				sendCombineState(t, c, w, tc.ty, st, seedFirstDraw(t, combine.RollModulo, out.draw))
				if got := textsAndSignals(combineTrace(t, c)); !reflect.DeepEqual(got, out.want) {
					t.Fatalf("texts/signals = %q, want %q", got, out.want)
				}
			})
		}
	}
}

// odinArmasState is the Composição de armas (id 1) input of the Odin fixture:
// a +9 catalyst, a +15 base, the 542 and the four Secreta stones.
func odinArmasState() world.CharacterState {
	st := world.CharacterState{}
	st.Carry[0] = sanc9(3000)
	st.Carry[1] = world.Item{Index: 2000, Effects: [3]world.Effect{{Effect: efSanc, Value: 250}}}
	st.Carry[2] = world.Item{Index: 542}
	for i := 0; i < 4; i++ {
		st.Carry[3+i] = world.Item{Index: int16(5334 + i)}
	}
	return st
}

// odinRun boots st with the given Odin Extra map, forces the seed and returns
// the trace of one Odin combine.
func odinRun(t *testing.T, st world.CharacterState, extra map[int]int, seed uint32) []string {
	t.Helper()
	st.Name, st.X, st.Y, st.HP, st.MaxHP, st.Level = "Hero", 5, 5, 1000, 1000, 100
	addr, w := startServerCombineState(t, st, &combine.Catalog{Extra: extra})
	c := enterWorld(t, addr)
	t.Cleanup(func() { c.Close() })
	drainRaw(t, c)
	sendCombineState(t, c, w, protocol.MsgCombineItemOdin, st, seed)
	return combineTrace(t, c)
}

// odinRollRate replays the Odin draws of a seed: the 199-fold roll, then the
// rand()%5 bonus of the Composição (_MSG_CombineItemOdin.cpp:124-129,137).
func odinRollRate(seed uint32, id int) (roll, rate int) {
	r := rng.NewSeeded(seed)
	roll = combine.RollOdin(r)
	return roll, odinRate[id] + r.Intn(5)
}

// TestOdinComposicaoTexts pins issue #554 for Odin ids 0 and 1: a failure says
// "Falha ao combinar.  roll/rate" after the restored slot and before
// CombineComplete 2 (:229-235); a success broadcasts _SS_Combin_12Succ, then
// CombineComplete 1 and the result slot (:147-155, :180-192), and id 1 adds
// "Sucesso ao combinar.  roll/rate" (:194-195).
func TestOdinComposicaoTexts(t *testing.T) {
	t.Run("armas failure", func(t *testing.T) {
		seed := uint32(1) // roll 41 against 35+2
		roll, rate := odinRollRate(seed, combine.OdinItemCelestial)
		if roll <= rate {
			t.Fatalf("seed %d rolls %d/%d, want a failure", seed, roll, rate)
		}
		got := odinRun(t, odinArmasState(), map[int]int{2000: 3000}, seed)
		want := []string{"item:1:2000", "panel:" + fmt.Sprintf(msgOdinCombineFailed, roll, rate), fmt.Sprintf("cc:%d", combineFailed)}
		if !reflect.DeepEqual(got[len(got)-3:], want) {
			t.Fatalf("trace = %q, want it to end with %q", got, want)
		}
	})
	t.Run("armas success", func(t *testing.T) {
		seed := seedFirstDraw(t, 199, 0)
		roll, rate := odinRollRate(seed, combine.OdinItemCelestial)
		got := odinRun(t, odinArmasState(), map[int]int{2000: 3000, 3000: 4000}, seed)
		want := []string{"panel:" + msgCombin12Succ, fmt.Sprintf("cc:%d", combineSuccess), "item:1:4000", "panel:" + fmt.Sprintf(msgOdinCombineSuccess, roll, rate)}
		if !reflect.DeepEqual(got[len(got)-4:], want) {
			t.Fatalf("trace = %q, want it to end with %q", got, want)
		}
	})
	t.Run("sets success", func(t *testing.T) {
		st := world.CharacterState{}
		st.Carry[0], st.Carry[1] = world.Item{Index: 1902}, world.Item{Index: 800}
		got := odinRun(t, st, map[int]int{1902: 3626}, 1)
		want := []string{"panel:" + msgCombin12Succ, fmt.Sprintf("cc:%d", combineSuccess), "item:1:3626"}
		if !reflect.DeepEqual(got[len(got)-3:], want) {
			t.Fatalf("trace = %q, want it to end with %q", got, want)
		}
	})
}

// TestOdinRecipeTexts pins issue #554 for the other rolled Odin recipes: the
// same _NN_Processing_Complete / _NN_CombineFailed pair as the other NPCs
// (_MSG_CombineItemOdin.cpp:565-580 Pedra da fúria, :504-519 Pista de runas).
func TestOdinRecipeTexts(t *testing.T) {
	t.Run("pista de runas failure", func(t *testing.T) {
		st := world.CharacterState{}
		for i := 0; i < 7; i++ {
			st.Carry[i] = world.Item{Index: 413}
		}
		got := textsAndSignals(odinRun(t, st, nil, 1)) // roll 41 > 40
		want := []string{"panel:" + msgCombineFailed, fmt.Sprintf("cc:%d", combineFailed)}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("texts/signals = %q, want %q", got, want)
		}
	})
	t.Run("pedra da furia success", func(t *testing.T) {
		st := world.CharacterState{}
		for i, idx := range []int16{5125, 5115, 5111, 5112, 5120, 5128, 5119} {
			st.Carry[i] = world.Item{Index: idx}
		}
		got := odinRun(t, st, nil, 1)
		want := []string{"panel:" + msgProcessingComplete, fmt.Sprintf("cc:%d", combineSuccess), fmt.Sprintf("item:0:%d", odinPedraDaFuriaResult)}
		if !reflect.DeepEqual(got[len(got)-3:], want) {
			t.Fatalf("trace = %q, want it to end with %q", got, want)
		}
	})
}

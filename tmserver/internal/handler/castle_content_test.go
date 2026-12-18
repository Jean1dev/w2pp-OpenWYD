package handler

import (
	"log/slog"
	"path/filepath"
	"testing"

	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/content"
	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/world"
)

// TestReleaseCastleGatesLockAtBoot runs the boot path with the REAL ItemList.csv
// and InitItem.csv, the way main.go does (seedWorldItems + LockCastleGatesBoot).
// The other castle tests inject castleGateCatalog(), so they kept passing while
// the catalog parser dropped EF_KEYID and the live server locked no gate and
// never asked for the key (issue #561).
func TestReleaseCastleGatesLockAtBoot(t *testing.T) {
	release := filepath.Join("..", "..", "..", "Release")
	items, err := content.LoadItemList(filepath.Join(release, "Common", "ItemList.csv"))
	if err != nil {
		t.Skipf("ItemList.csv unavailable: %v", err)
	}
	inits, err := content.LoadInitItems(filepath.Join(release, "TMsrv", "run", "InitItem.csv"))
	if err != nil {
		t.Skipf("InitItem.csv unavailable: %v", err)
	}

	d := New(Config{Log: slog.New(slog.DiscardHandler), ItemEffects: items.BaseEffects()})
	w := world.New(world.Config{}, slog.New(slog.DiscardHandler), nil, nil)
	for _, it := range inits {
		w.SeedWorldItem(world.Item{Index: it.Index}, it.PosX, it.PosY, world.StateOpen)
	}
	d.LockCastleGatesBoot(w)

	if len(d.castleGates) == 0 {
		t.Fatal("LockCastleGatesBoot found no castle gate in the real content")
	}
	locked := map[int16]int{}
	for _, cg := range d.castleGates {
		g := w.GroundItem(cg.id)
		if g.State != world.StateLocked {
			t.Errorf("castle gate %d (item %d) state = %d, want locked", cg.id, g.Item.Index, g.State)
		}
		locked[g.Item.Index]++
	}
	for _, idx := range []int16{757, 758} { // Portão_dos_2_Castelos, Porta_do_Primeiro_Teste
		if locked[idx] == 0 {
			t.Errorf("gate %d not locked at boot (locked: %v)", idx, locked)
		}
	}

	// The keys carry EF_KEYID only in the catalog too: openCastleGate must see them.
	for _, tc := range []struct {
		idx  int16
		want int
	}{{751, 10}, {752, 11}} { // Emblema_do_Dragão, Emblema_da_Fênix_LV1
		if got := d.itemAbility(world.Item{Index: tc.idx}, efKeyID); got != tc.want {
			t.Errorf("itemAbility(%d, EF_KEYID) = %d, want %d", tc.idx, got, tc.want)
		}
	}
}

// TestReleaseCastleQuestLevel0InsideCastle pins level 0 of the real
// CastleQuest.txt to the real NPCGener.txt: every generator of the range and the
// boss spawns inside the castle. The shipped 6058..6105 pointed at city
// merchants and at generators that do not exist.
func TestReleaseCastleQuestLevel0InsideCastle(t *testing.T) {
	release := filepath.Join("..", "..", "..", "Release")
	quests, err := content.LoadCastleQuests(filepath.Join(release, "Common", "Settings", "CastleQuest.txt"))
	if err != nil {
		t.Skipf("CastleQuest.txt unavailable: %v", err)
	}
	gens, err := content.LoadNPCGenerators(filepath.Join(release, "TMsrv", "run", "NPCGener.txt"))
	if err != nil {
		t.Skipf("NPCGener.txt unavailable: %v", err)
	}
	if len(quests) == 0 {
		t.Fatal("CastleQuest.txt has no level")
	}
	q := quests[0]
	inside := func(gen int) bool {
		return gen >= 0 && gen < len(gens) && castleQuestBox.contains(gens[gen].SegX[0], gens[gen].SegY[0])
	}
	for gen := q.MobInitial; gen <= q.MobEnd; gen++ {
		if !inside(gen) {
			t.Errorf("level 0 generator %d (%q) spawns outside the castle", gen, gens[gen].Leader)
		}
	}
	if n := q.MobEnd - q.MobInitial + 1; n != 46 {
		t.Errorf("level 0 range %d..%d has %d generators, want the 46 castle blocks", q.MobInitial, q.MobEnd, n)
	}
	for _, boss := range q.Boss {
		if !inside(boss) || gens[boss].Leader != "Zakum_Lord" {
			t.Errorf("level 0 boss generator %d = %q, want the Zakum_Lord inside the castle", boss, gens[boss].Leader)
		}
	}
	if gens[q.MobInitial].Leader != "Zakum" || gens[q.MobEnd].Leader != "Arqueiro_Zakum_" {
		t.Errorf("level 0 range %d..%d = %q..%q, want Zakum..Arqueiro_Zakum_", q.MobInitial, q.MobEnd, gens[q.MobInitial].Leader, gens[q.MobEnd].Leader)
	}
}

package combine

import (
	"testing"

	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/world"
)

// amountItem builds a stack with EF_AMOUNT (61) = n.
func amountItem(index int16, n int) world.Item {
	return world.Item{Index: index, Effects: [3]world.Effect{{Effect: 61, Value: uint8(n)}}}
}

// Item indexes in [world.MaxItem, MAX_ITEMLIST) are valid catalog entries
// (e.g. runes 5110-5133); world.MaxItem is the ground-item count, not the
// item-list bound (wyd-automation-tests#12, case EH-04).
func TestMatchEhreRunesAboveGroundItemCount(t *testing.T) {
	for _, runes := range [][2]int16{{5110, 5111}, {5110, 5133}, {5133, 5133}} {
		items := make([]world.Item, 8)
		items[0] = world.Item{Index: runes[0]}
		items[1] = world.Item{Index: runes[1]}
		items[2] = amountItem(413, 10)
		if got := MatchEhre(items); got != 2 {
			t.Fatalf("runes %v + 413x10: Ehre id=%d, want 2", runes, got)
		}
	}
	items := make([]world.Item, 8)
	items[0], items[1], items[2] = world.Item{Index: 5110}, world.Item{Index: 5111}, amountItem(413, 9)
	if got := MatchEhre(items); got != 0 {
		t.Fatalf("413x9 must not match, got %d", got)
	}
}

func TestItemListBoundRejectsOutOfCatalogIndexes(t *testing.T) {
	items := make([]world.Item, 8)
	items[0], items[1], items[2] = world.Item{Index: 5110}, world.Item{Index: 5111}, amountItem(413, 10)
	items[5] = world.Item{Index: world.MaxItemList}
	if got := MatchEhre(items); got != 0 {
		t.Fatalf("Ehre accepted index MaxItemList, got %d", got)
	}
	alc := make([]world.Item, 8)
	alc[0], alc[1], alc[2] = world.Item{Index: 413}, world.Item{Index: 2441}, world.Item{Index: 2442}
	alc[7] = world.Item{Index: world.MaxItemList}
	if got := MatchAlquimia(alc); got != -1 {
		t.Fatalf("Alquimia accepted index MaxItemList, got %d", got)
	}
}

func TestValidItemsItemListBound(t *testing.T) {
	ok := []world.Item{{Index: 5110}, {Index: 5338}, {Index: world.MaxItemList - 1}}
	if !validItems(ok, 3) {
		t.Fatal("validItems rejected indexes >= world.MaxItem inside the item list")
	}
	bad := []world.Item{{Index: 5110}, {Index: world.MaxItemList}, {Index: 413}}
	if validItems(bad, 3) {
		t.Fatal("validItems accepted index MaxItemList")
	}
}

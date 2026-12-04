//go:build integration

package store

import (
	"sync"
	"testing"

	"github.com/jeanluca/w2pp-openwyd/internal/domain"
)

func TestPurchaseKingdomCapeRevisionIsSingleWinner(t *testing.T) {
	s, ctx := freshStore(t)
	accountID, err := s.SaveAccount(ctx, domain.Account{Name: "cape", PassHash: "hash", Characters: []domain.Character{{Slot: 0, Name: "Hero", Carry: []domain.Item{{Slot: 1, Index: 697}}}}})
	if err != nil {
		t.Fatal(err)
	}
	quote, err := s.QuoteKingdomCape(ctx)
	if err != nil {
		t.Fatal(err)
	}

	var wg sync.WaitGroup
	results := make(chan bool, 2)
	for _, kingdom := range []uint8{kingdomHekalotia, kingdomAkelonia} {
		wg.Add(1)
		go func(kingdom uint8) {
			defer wg.Done()
			cape := int16(545)
			if kingdom == kingdomAkelonia {
				cape = 546
			}
			_, ok, purchaseErr := s.PurchaseKingdomCape(ctx, accountID, quote.Revision, kingdom, domain.KingdomCapeGuild{}, domain.Character{Slot: 0, Clan: kingdom, Equip: []domain.Item{{Slot: 15, Index: cape}}})
			if purchaseErr != nil {
				t.Errorf("purchase: %v", purchaseErr)
			}
			results <- ok
		}(kingdom)
	}
	wg.Wait()
	close(results)
	winners := 0
	for ok := range results {
		if ok {
			winners++
		}
	}
	if winners != 1 {
		t.Fatalf("committed purchases = %d, want 1", winners)
	}
	updated, err := s.QuoteKingdomCape(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if updated.Revision != quote.Revision+1 {
		t.Fatalf("revision = %d, want %d", updated.Revision, quote.Revision+1)
	}
	if updated.HekalotiaCost < minimumCapeCost || updated.HekalotiaCost > maximumCapeCost || updated.AkeloniaCost < minimumCapeCost || updated.AkeloniaCost > maximumCapeCost {
		t.Fatalf("out-of-range quote: %+v", updated)
	}
}

// TestPurchaseKingdomCapeLeaderGuild covers issue #449: a leader's purchase
// writes the kingdom as the guild Clan (and Fame 0 when asked, the Celestial
// branch), while a plain member's request leaves the guild row untouched
// (_MSG_Quest.cpp:954-971,1098-1114).
func TestPurchaseKingdomCapeLeaderGuild(t *testing.T) {
	s, ctx := freshStore(t)
	accountID, err := s.SaveAccount(ctx, domain.Account{Name: "capeguild", PassHash: "hash", Characters: []domain.Character{
		{Slot: 0, Name: "Leader"}, {Slot: 1, Name: "Member"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	guild, err := s.CreateGuild(ctx, accountID, 0, "Leader", "Lobos", kingdomAkelonia, 1, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetGuildMember(ctx, accountID, 1, "Member", guild.ID, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := s.pool.Exec(ctx, `UPDATE guild SET fame = 500 WHERE id = $1`, int32(guild.ID)); err != nil {
		t.Fatal(err)
	}
	guildRow := func() (clan int16, fame int32) {
		t.Helper()
		if err := s.pool.QueryRow(ctx, `SELECT clan, fame FROM guild WHERE id = $1`, int32(guild.ID)).Scan(&clan, &fame); err != nil {
			t.Fatal(err)
		}
		return clan, fame
	}
	buy := func(slot int, g domain.KingdomCapeGuild) {
		t.Helper()
		quote, err := s.QuoteKingdomCape(ctx)
		if err != nil {
			t.Fatal(err)
		}
		_, ok, err := s.PurchaseKingdomCape(ctx, accountID, quote.Revision, kingdomHekalotia, g,
			domain.Character{Slot: slot, Clan: kingdomHekalotia, Equip: []domain.Item{{Slot: 15, Index: 545}}})
		if err != nil || !ok {
			t.Fatalf("purchase slot %d: ok=%v err=%v", slot, ok, err)
		}
	}

	buy(1, domain.KingdomCapeGuild{ID: guild.ID, ResetFame: true})
	if clan, fame := guildRow(); clan != kingdomAkelonia || fame != 500 {
		t.Fatalf("after member purchase guild = clan %d fame %d, want %d/500", clan, fame, kingdomAkelonia)
	}
	buy(0, domain.KingdomCapeGuild{ID: guild.ID})
	if clan, fame := guildRow(); clan != kingdomHekalotia || fame != 500 {
		t.Fatalf("after mortal leader purchase guild = clan %d fame %d, want %d/500", clan, fame, kingdomHekalotia)
	}
	buy(0, domain.KingdomCapeGuild{ID: guild.ID, ResetFame: true})
	if clan, fame := guildRow(); clan != kingdomHekalotia || fame != 0 {
		t.Fatalf("after celestial leader purchase guild = clan %d fame %d, want %d/0", clan, fame, kingdomHekalotia)
	}
}

func TestClampCapeCost(t *testing.T) {
	for _, tc := range []struct{ in, want int32 }{{-1, 4}, {4, 4}, {18, 18}, {32, 32}, {99, 32}} {
		if got := clampCapeCost(tc.in); got != tc.want {
			t.Errorf("clampCapeCost(%d) = %d, want %d", tc.in, got, tc.want)
		}
	}
}

package handler

import (
	"context"
	"log/slog"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/protocol"
	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/world"
)

// kingPurchaseDB commits every kingdom-cape purchase, so the handler's
// post-commit path (slot updates, final entity state) can be observed.
type kingPurchaseDB struct {
	*fakeDB
	quote     world.KingdomCapeQuote
	purchases atomic.Int32

	mu    sync.Mutex
	guild world.KingdomCapeGuild // last purchase's guild side effect
}

func (db *kingPurchaseDB) QuoteKingdomCape(context.Context) (world.KingdomCapeQuote, error) {
	return db.quote, nil
}

func (db *kingPurchaseDB) PurchaseKingdomCape(_ context.Context, _ int64, _ uint8, guild world.KingdomCapeGuild, _ world.CharacterSave) (world.KingdomCapeQuote, bool, error) {
	db.purchases.Add(1)
	db.mu.Lock()
	db.guild = guild
	db.mu.Unlock()
	return db.quote, true, nil
}

func (db *kingPurchaseDB) lastGuild() world.KingdomCapeGuild {
	db.mu.Lock()
	defer db.mu.Unlock()
	return db.guild
}

type kingCapeCase struct {
	name        string
	classMaster uint8
	level       int
	guild       uint16
	guildLevel  uint8
	cape        int16
	emblem      bool
	carry       map[int]int16
	wantGuild   world.KingdomCapeGuild
	wantCape    int16
	wantEmblem  bool
	wantCarry   map[int]int16
	wantBuy     bool
	wantTexts   []string
}

// runKingCapeCase talks to Rei_Harabard (Hekalotia, price 4) with confirm 1
// and returns the save written at logout.
func runKingCapeCase(t *testing.T, tc kingCapeCase) (world.CharacterSave, []string, int32) {
	save, texts, db := runKingCapeCaseDB(t, tc)
	return save, texts, db.purchases.Load()
}

func runKingCapeCaseDB(t *testing.T, tc kingCapeCase) (world.CharacterSave, []string, *kingPurchaseDB) {
	t.Helper()
	st := baseMortalState(tc.level)
	if tc.classMaster != 0 {
		st.ClassMaster = tc.classMaster
	}
	if tc.cape != 0 {
		st.Equip[capeEquipSlot] = world.Item{Index: tc.cape}
	}
	st.GuildID, st.GuildLevel = tc.guild, tc.guildLevel
	if tc.emblem {
		st.Equip[kingdomEmblemEquipSlot] = world.Item{Index: kingdomEmblemItem}
	}
	for slot, idx := range tc.carry {
		st.Carry[slot] = world.Item{Index: idx}
	}
	db := &kingPurchaseDB{
		fakeDB: newDB(),
		quote:  world.KingdomCapeQuote{Revision: 3, HekalotiaCost: 4, AkeloniaCost: 32},
	}
	db.loadResult = st
	tmpl := questNPCTemplate("Rei_Harabard", kingQuestMerchant, 0, 0)
	tmpl[16] = clanHekalotia
	addr, stop, npcID := startServerQuestNPC(t, db, tmpl)
	defer stop()
	player := enterWorld(t, addr)
	defer player.Close()
	drainRaw(t, player)

	send(t, player, protocol.MsgQuest, protocol.EncodeStandardParm2(int32(npcID), 1))
	var texts []string
	for {
		h, body, ok := readMaybeHeader(t, player)
		if !ok {
			break
		}
		if h.Type == protocol.MsgMessageChat {
			n := 0
			for n < len(body) && body[n] != 0 {
				n++
			}
			texts = append(texts, string(body[:n]))
		}
	}
	send(t, player, protocol.MsgCharacterLogout, nil)
	expect(t, player, protocol.MsgCNFCharacterLogout)
	save, n := db.lastSavedChar()
	if n == 0 {
		t.Fatal("no save at logout")
	}
	return save, texts, db
}

func checkKingCapeCase(t *testing.T, tc kingCapeCase, save world.CharacterSave, texts []string, purchases int32) {
	t.Helper()
	if got := purchases != 0; got != tc.wantBuy {
		t.Errorf("purchases = %d, want bought=%v", purchases, tc.wantBuy)
	}
	if tc.wantBuy && save.Clan != clanHekalotia {
		t.Errorf("Clan = %d, want %d derived from the new cape", save.Clan, clanHekalotia)
	}
	cape, _ := savedSlot(save.Equip, capeEquipSlot)
	if cape.Index != tc.wantCape {
		t.Errorf("Equip[15] = %d, want %d", cape.Index, tc.wantCape)
	}
	emblem, _ := savedSlot(save.Equip, kingdomEmblemEquipSlot)
	if got := emblem.Index == kingdomEmblemItem; got != tc.wantEmblem {
		t.Errorf("Equip[13] = %d, want emblem kept=%v", emblem.Index, tc.wantEmblem)
	}
	if len(save.Carry) != len(tc.wantCarry) {
		t.Errorf("carry = %+v, want %v", save.Carry, tc.wantCarry)
	}
	for slot, idx := range tc.wantCarry {
		if it, ok := savedSlot(save.Carry, slot); !ok || it.Index != idx {
			t.Errorf("Carry[%d] = %+v (present=%v), want %d", slot, it, ok, idx)
		}
	}
	if tc.wantTexts != nil {
		if len(texts) != len(tc.wantTexts) {
			t.Fatalf("texts = %q, want %q", texts, tc.wantTexts)
		}
		for i := range texts {
			if texts[i] != tc.wantTexts[i] {
				t.Errorf("text[%d] = %q, want %q", i, texts[i], tc.wantTexts[i])
			}
		}
	}
}

// TestKingCapeEmblem covers issue #399: an equipped Emblema_do_Reino (4081)
// pays for the kingdom cape instead of sapphires and is consumed
// (_MSG_Quest.cpp:997,1016,1038-1080). The Celestial branch has no exemption.
func TestKingCapeEmblem(t *testing.T) {
	tests := []kingCapeCase{
		{
			name: "emblem without sapphires grants 545", level: 219, emblem: true,
			wantCape: 545, wantBuy: true,
		},
		{
			name: "emblem upgrades 545 to 543 at 255", level: 255, cape: 545, emblem: true,
			wantCape: 543, wantBuy: true,
		},
		{
			name: "emblem keeps the sapphires in the bag", level: 219, emblem: true,
			carry:    map[int]int16{0: sapphireUnit1, 1: sapphireUnit1, 2: sapphireUnit1, 3: sapphireUnit1},
			wantCape: 545, wantBuy: true,
			wantCarry: map[int]int16{0: sapphireUnit1, 1: sapphireUnit1, 2: sapphireUnit1, 3: sapphireUnit1},
		},
		{
			name: "emblem below level 219 is refused", level: 218, emblem: true,
			wantEmblem: true,
		},
		{
			name: "celestial cannot pay with the emblem", classMaster: classMasterCelestial, level: 10,
			cape: 3199, emblem: true, wantCape: 3199, wantEmblem: true,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			save, texts, purchases := runKingCapeCase(t, tc)
			checkKingCapeCase(t, tc, save, texts, purchases)
		})
	}
}

// TestKingCapeSapphirePayment covers issue #400: any bag worth at least the
// price pays (697 = 1, 4131 = 10), consumed in bag order with no change, and
// the sale ends with the King's blessing (_MSG_Quest.cpp:977-1090).
func TestKingCapeSapphirePayment(t *testing.T) {
	bless := []string{msgKingBless1}
	tests := []kingCapeCase{
		{
			name: "one 4131 pays a price of 4", level: 219,
			carry:    map[int]int16{0: sapphireUnit10},
			wantCape: 545, wantBuy: true, wantTexts: bless,
		},
		{
			name: "bag order stops once covered", level: 219,
			carry:     map[int]int16{0: sapphireUnit1, 1: sapphireUnit1, 2: sapphireUnit10, 3: sapphireUnit1},
			wantCarry: map[int]int16{3: sapphireUnit1},
			wantCape:  545, wantBuy: true, wantTexts: bless,
		},
		{
			name: "exact singles still pay", level: 255, cape: 545,
			carry:    map[int]int16{0: sapphireUnit1, 1: sapphireUnit1, 2: sapphireUnit1, 3: sapphireUnit1},
			wantCape: 543, wantBuy: true, wantTexts: bless,
		},
		{
			name: "short of the price", level: 219,
			carry:     map[int]int16{0: sapphireUnit1, 1: sapphireUnit1, 2: sapphireUnit1},
			wantCarry: map[int]int16{0: sapphireUnit1, 1: sapphireUnit1, 2: sapphireUnit1},
			wantTexts: []string{"Sao necessarias 4 safiras."},
		},
		{
			name: "level is checked before the sapphires", level: 218,
			carry:     map[int]int16{0: sapphireUnit10},
			wantCarry: map[int]int16{0: sapphireUnit10},
			wantTexts: []string{msgNeedLevel},
		},
		{
			name: "celestial 3199 pays with a 4131", classMaster: classMasterCelestial, level: 10, cape: 3199,
			carry:    map[int]int16{0: sapphireUnit10},
			wantCape: 3197, wantBuy: true, wantTexts: bless,
		},
		{
			name: "finished cape is blessed", level: 255, cape: 543,
			carry:     map[int]int16{0: sapphireUnit10},
			wantCarry: map[int]int16{0: sapphireUnit10},
			wantCape:  543, wantTexts: bless,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			save, texts, purchases := runKingCapeCase(t, tc)
			checkKingCapeCase(t, tc, save, texts, purchases)
		})
	}
}

// TestKingCapeLeaderGuild covers issue #449: a guild leader's purchase also
// sends the guild to dbServer to take the kingdom as its Clan; the Celestial
// branch zeroes its Fame (_MSG_Quest.cpp:954-971), the Mortal branch, paid in
// sapphires or with the Emblema_do_Reino, keeps it (_MSG_Quest.cpp:1098-1114).
// Members and guildless buyers leave every guild untouched.
func TestKingCapeLeaderGuild(t *testing.T) {
	sapphires := map[int]int16{0: sapphireUnit10}
	tests := []kingCapeCase{
		{
			name: "mortal leader paying sapphires", level: 219, guild: 42, guildLevel: guildLeaderLevel,
			carry: sapphires, wantCape: 545, wantBuy: true,
			wantGuild: world.KingdomCapeGuild{ID: 42},
		},
		{
			name: "mortal leader with the emblem", level: 219, guild: 42, guildLevel: guildLeaderLevel, emblem: true,
			wantCape: 545, wantBuy: true,
			wantGuild: world.KingdomCapeGuild{ID: 42},
		},
		{
			name: "celestial leader resets the fame", classMaster: classMasterCelestial, level: 10, cape: 3199,
			guild: 42, guildLevel: guildLeaderLevel, carry: sapphires, wantCape: 3197, wantBuy: true,
			wantGuild: world.KingdomCapeGuild{ID: 42, ResetFame: true},
		},
		{
			name: "plain member leaves the guild", level: 219, guild: 42, guildLevel: 1,
			carry: sapphires, wantCape: 545, wantBuy: true,
		},
		{
			name: "no guild", level: 219, carry: sapphires, wantCape: 545, wantBuy: true,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			save, texts, db := runKingCapeCaseDB(t, tc)
			checkKingCapeCase(t, tc, save, texts, db.purchases.Load())
			if got := db.lastGuild(); got != tc.wantGuild {
				t.Errorf("purchase guild = %+v, want %+v", got, tc.wantGuild)
			}
		})
	}
}

// TestApplyKingCapeGuild covers the world-cache half of issue #449: the
// committed leader guild takes the kingdom as Clan and, on the Celestial
// branch, Fame 0; any other purchase leaves the cache alone.
func TestApplyKingCapeGuild(t *testing.T) {
	tests := []struct {
		name  string
		guild world.KingdomCapeGuild
		want  world.GuildInfo
	}{
		{"celestial leader", world.KingdomCapeGuild{ID: 42, ResetFame: true}, world.GuildInfo{Name: "Lobos", Clan: clanAkelonia}},
		{"mortal leader", world.KingdomCapeGuild{ID: 42}, world.GuildInfo{Name: "Lobos", Clan: clanAkelonia, Fame: 500}},
		{"not a leader", world.KingdomCapeGuild{}, world.GuildInfo{Name: "Lobos", Clan: clanHekalotia, Fame: 500}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			w := world.New(world.Config{GridDim: 16}, slog.New(slog.DiscardHandler), nil, nil)
			w.SetGuildName(42, "Lobos")
			w.SetGuildClan(42, clanHekalotia)
			w.SetGuildFame(42, 500)
			applyKingCapeGuild(w, tc.guild, clanAkelonia)
			if got, _ := w.GuildInfo(42); got != tc.want {
				t.Fatalf("guild 42 = %+v, want %+v", got, tc.want)
			}
		})
	}
}

// TestKingCapeGuildSelection pins the leader rule (Guild != 0 && GuildLevel
// == 9) and the Celestial-only Fame reset.
func TestKingCapeGuildSelection(t *testing.T) {
	tests := []struct {
		name        string
		guild       uint16
		level       uint8
		classMaster uint8
		want        world.KingdomCapeGuild
	}{
		{"mortal leader", 42, guildLeaderLevel, classMasterMortal, world.KingdomCapeGuild{ID: 42}},
		{"celestial leader", 42, guildLeaderLevel, classMasterCelestial, world.KingdomCapeGuild{ID: 42, ResetFame: true}},
		{"sub-celestial leader", 42, guildLeaderLevel, classMasterSCelestial, world.KingdomCapeGuild{ID: 42, ResetFame: true}},
		{"member", 42, 1, classMasterCelestial, world.KingdomCapeGuild{}},
		{"no guild", 0, guildLeaderLevel, classMasterMortal, world.KingdomCapeGuild{}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			e := &world.Entity{Guild: tc.guild, GuildLevel: tc.level, ClassMaster: tc.classMaster}
			if got := kingCapeGuild(e); got != tc.want {
				t.Fatalf("kingCapeGuild = %+v, want %+v", got, tc.want)
			}
		})
	}
}

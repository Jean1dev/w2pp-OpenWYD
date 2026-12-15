// Package handler implements the per-message dispatch for the tmServer
// (handlers/*.md, game-rules.md). Every handler runs inside the world's
// game-loop goroutine, so it may mutate world state directly; blocking dbServer
// calls are issued off the loop via World.Go and their results re-enter the loop
// (domain-model.md §5).
//
// Batch 1 (login → character selection): AccountLogin, CreateCharacter,
// DeleteCharacter, CharacterLogin, CharacterLogout, Restart. These are mostly
// relays to the dbServer guarded by the session state machine (CUser.Mode,
// domain-model.md §3.1).
package handler

import (
	"fmt"
	"log/slog"
	"time"

	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/combine"
	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/content"
	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/level"
	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/npccfg"
	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/protocol"
	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/refine"
	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/rng"
	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/world"
	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/worldcfg"
	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/worldevents"
)

// Config tunes the dispatcher. Zero values get sensible defaults.
type Config struct {
	ClientVersion int32            // required client version (default AppVersion 7640)
	MaxNightmare  int              // Counted admissions per map/cycle; default 3.
	MaxFailLogin  int              // wrong-password lockout threshold (default 3)
	ServerIndex   int              // legacy guild id high bits (server_index * 4096)
	Log           *slog.Logger     // default slog.Default()
	Now           func() time.Time // wall clock for calendar-gated guild ops

	// KefraEntriesPerScroll is how many Hall of Kefra entries one sealed
	// scroll grants at the Sobrevivente; default 100 (the legacy value).
	KefraEntriesPerScroll int

	// AffectDuration tunes how long a CAST buff/debuff lasts (issue #229). The
	// zero value is legacy-faithful; production defaults are set in
	// cmd/tmserver/main.go. Item/cash/Divine affects never pass through it.
	AffectDuration world.AffectDuration

	// CombineFamilies overrides the per-Type combine recipe/rate logic. When nil,
	// UNVERIFIED placeholders are installed (every recipe reports "no match").
	CombineFamilies map[protocol.Type]CombineFamily

	// OdinCatalog is the item metadata combineItemOdin needs (MatchOdin's Extra
	// lookup, Plus12's nPos gate). NewCombineCatalog builds it the same way
	// DefaultCombineFamilies does. When zero, every Odin recipe still matches by
	// sIndex, but Composição de Sets/armas can't resolve a result item.
	OdinCatalog    combine.Catalog
	CombineCatalog combine.Catalog
	CompRate       *content.CompRate
	QuestRates     *content.QuestRates

	// BaseMobs are the per-class STRUCT_MOB templates (class index → raw 816 bytes,
	// content.LoadBaseMobs). Used to render a character on entering the world with
	// its class's starter equipment/stats. When nil, the snapshot is built from the
	// stored relational state (no equipment).
	BaseMobs map[int][]byte

	// SummonMobs are the BM evocation STRUCT_MOB templates indexed by summon id
	// (content.LoadBaseSummons; GenerateSummon's mSummon.Mob). Slots may be nil
	// (optional mount templates); when the slice is nil evocation casts fizzle.
	SummonMobs [][]byte

	// VineMob is the STRUCT_MOB template used by Sephira skill 98 (Muro de
	// Espinhos). The legacy calls CreateMob("Vinha", x, y, "Boss", 3); the shipped
	// Linux content tree may provide this as npc/Vine instead. When nil the cast
	// consumes mana but cannot create the wall.
	VineMob []byte

	// ItemPrices maps item index → base Price (g_pItemList[].Price) for NPC buy/sell.
	ItemPrices map[int]int32

	// ItemEffects maps item index → its static base effects (STRUCT_ITEMLIST.stEffect:
	// weapon damage, armor AC, attribute bonuses). Used to fold equipment into the
	// CurrentScore (content.ItemList.BaseEffects). When nil, gear contributes nothing.
	ItemEffects map[int][]content.BaseEffect

	// ItemReqs maps item index → its equip requirement (level/attributes,
	// content.ItemList.Requirements). When nil, no equip is gated.
	ItemReqs map[int]content.ItemReq

	// ItemVolatiles maps item index → EF_VOLATILE value, classifying consumables on
	// use (64-66 Divine, 58 Vigor; content.ItemList.Volatiles). 0/absent = equippable.
	ItemVolatiles map[int]int

	// ItemPos maps item index → nPos (equip-slot class) for the refine (+9) threshold
	// bonuses. ItemUnique maps index → nUnique (gates EF_DAMAGEADD to jewels).
	// ItemGrades maps index → Grade (grade-7 pieces grant +2 ExpBonus). ItemExtra maps
	// index → Extra (the result-item index for the Anct combine and the Adamantita
	// legendary-upgrade combine, issue #135).
	ItemPos    map[int]int
	ItemUnique map[int]int
	ItemGrades map[int]int
	ItemExtra  map[int]int

	// ItemNames maps item index → Name (g_pItemList[].Name, raw Windows-1252), for
	// NPC lines that quote an item (_SN_BRINGITEM). When nil the name is empty.
	ItemNames map[int]string

	// SancRate is the dust-refine success table (Common/Settings/SancRate.txt over
	// the Basedef.cpp defaults; *content.SancRate satisfies it). When nil the
	// compiled defaults are used, so refine still works without a mounted content
	// tree.
	SancRate refine.RateTable

	// ExpEvents toggles global EXP modifiers (MobKilled.cpp:537-549, Server.cpp defaults).
	ExpEvents level.ExpEvents

	// TrainingFieldExp multiplies the event-free solo reward of kills on the
	// training grounds for mortals below stored level 35 (issue #383,
	// level.TrainingFieldExpReward). Zero disables it: the field then pays the
	// plain SoloExpReward like any other map.
	TrainingFieldExp int64

	// Spells is the SkillData.csv catalog (g_pSpell). When nil, skill casting is
	// rejected and skill learning is refused (no costs are knowable without it).
	Spells *content.SkillData

	// Heights is the walkability grid the mob AI paths over: HeightMap.dat with
	// AttributeMap.dat already baked in (route.Bake, the boot-time
	// BASE_ApplyAttribute). Read-only after boot, so sharing it with the loop is
	// safe. When nil (maps not mounted, or tests) mobs fall back to the blind
	// one-tile Chebyshev step.
	Heights *content.Grid

	// Attrs is the raw AttributeMap.dat (one byte per 4×4 tiles, unbaked). The
	// movement handler reads its 0x80 bit to keep high-level characters off the
	// training grounds (newbieZoneGuard). Read-only after boot; nil disables the
	// guard (maps not mounted, or tests).
	Attrs *content.Grid

	// NpcConfig is the moderator-edited NPC configuration source (npc-editing-plan.md).
	// When set, the dispatcher overlays DB-defined merchant NPCs on boot and polls
	// for changes each tick (hot-reload). When nil, NPCs come only from NPCGener.txt.
	NpcConfig npccfg.Source

	// WorldEvents is the portal-managed global event config source (issue #116).
	// When set, the dispatcher applies EXP/drop event settings at boot and polls
	// for moderator edits. When nil, ExpEvents stays as the boot-time flags.
	WorldEvents worldcfg.Source

	// CastleQuests is the optional CastleQuest.txt table. Empty keeps the
	// best-effort Castle/Zakum port disabled.
	CastleQuests []content.CastleQuest

	// DropItem is the legacy isDropItem gate (_MSG_DropItem.cpp:52-53): when
	// false — the zero value, matching the reference server's "DropItem 0"
	// (Server.cpp:686, :1460) — MSG_DropItem is ignored after its guards and the
	// item stays in the inventory (issue #487). Server-made ground items
	// (GetItem) are unaffected.
	DropItem bool

	// EventRNGSeed seeds the dedicated world-event stream (see Dispatcher.eventRNG).
	// Zero keeps the fixed worldEventRNGSeed, which is what tests want; main.go
	// passes the wall clock so the weather sequence is not replayed identically
	// after every restart.
	EventRNGSeed uint32
}

type handlerFunc func(w *world.World, s *world.Session, h protocol.Header, payload []byte)

// Dispatcher routes decoded client frames to handlers. It is created once and
// installed as the world's Handler. Its mutable state (the per-account
// wrong-password counters) is only touched from the loop goroutine, so it needs
// no locks.
type Dispatcher struct {
	waterRooms      [3][9]waterRoom // loop-owned; central aliases share slot 8
	cfg             Config
	log             *slog.Logger
	routes          map[protocol.Type]handlerFunc
	fails           map[string]int // wrong-password count per account (CheckFailAccount)
	combineFamilies map[protocol.Type]CombineFamily
	odinCatalog     combine.Catalog
	combineCatalog  combine.Catalog
	compRate        *content.CompRate
	questRates      *content.QuestRates
	baseMobs        map[int][]byte               // per-class STRUCT_MOB templates
	summonMobs      [][]byte                     // BM evocation templates (summon id → STRUCT_MOB)
	vineMob         []byte                       // Sephira Muro de Espinhos template
	itemPrices      map[int]int32                // item index → base price (NPC shop)
	itemEffects     map[int][]content.BaseEffect // item index → static base effects (equip score)
	itemReqs        map[int]content.ItemReq      // item index → equip requirement (level/attrs)
	itemVolatiles   map[int]int                  // item index → EF_VOLATILE (consumable class)
	itemPos         map[int]int                  // item index → nPos (refine threshold)
	itemUnique      map[int]int                  // item index → nUnique (EF_DAMAGEADD gate)
	itemGrades      map[int]int                  // item index → Grade (ExpBonus)
	itemExtra       map[int]int                  // item index → Extra (Anct/Adamantita combine result)
	itemNames       map[int]string               // item index → Name (NPC item lines)
	sancRate        refine.RateTable             // dust-refine success table (g_pSancRate)
	expEvents       level.ExpEvents              // global EXP event flags
	fieldExp        int64                        // training-grounds EXP multiplier (0 = off)
	kefra           kefraRuntime                 // loop-owned weekly event I/O tracking
	presence        presenceRuntime              // loop-owned players-online report (wyd-plataforma #40)
	spells          *content.SkillData           // skill catalog (g_pSpell)
	heights         *content.Grid                // baked walkability grid (mob pathfinding)
	attrs           *content.Grid                // raw AttributeMap (training-grounds bit)
	now             func() time.Time             // wall clock for calendar-gated guild ops
	clockOffset     time.Duration                // ajuste do relógio de jogo por GM (/gm hour, issue #465); 0 = hora real
	tickCount       int                          // loop-only tick counter (affect sweep phase)
	affectDur       world.AffectDuration         // cast-affect duration tuning (issue #229)
	serverIndex     int                          // legacy guild id high bits
	guildZones      [5]world.GuildZone           // loop-owned city/guild-zone cache
	taxChangedAt    [5]time.Time                 // day each zone's guildtax last changed (one change/day, lote2-chat.md)
	guildWars       map[uint16]uint16            // directed guild -> current war target
	guildAllies     map[uint16]uint16            // directed guild -> current ally target
	towerState      world.GuildTowerState        // loop-owned GTorre ownership cache
	castleState     world.CastleQuestState       // loop-owned Castle/Zakum state cache
	castleQuests    []content.CastleQuest
	castleParty     [world.MaxParty + 1]int
	castleGates     []castleGate // castle gates (EF_KEYID 10..14) seeded from InitItem.csv
	guildStateLoad  bool         // guild persistence boot snapshot has been applied
	guildStateBusy  bool         // one guild-state load in flight

	// NPC-config overlay (npc-editing-plan.md). All loop-only. baseItemPrices is the
	// immutable content catalog; itemPrices is the effective map (base + global
	// overrides), rebuilt on reload. managedNPCs maps a definition slug → its live
	// entity id. npcVersion is the last applied config version; npcPolling guards a
	// single in-flight version poll; npcPollTick phases the poll cadence.
	npcSource      npccfg.Source
	baseItemPrices map[int]int32
	managedNPCs    map[string]int
	npcVersion     int64
	npcPolling     bool
	npcPollTick    int

	// Portal-managed world events (issue #116). worldEventSource is the dbServer
	// read/progress bridge; the actual event state lives in world.World.
	worldEventSource   worldcfg.Source
	worldEventVersion  int64
	worldEventPolling  bool
	worldEventPollTick int

	// playersX/Y are per-tick scratch snapshots of in-play player positions
	// (mob-AI dormancy gate, mobai.go). Loop-only, reused to avoid allocation.
	playersX, playersY []int16

	// duel is the server-wide active 1v1 duel (issue #118, duel.go). Legacy
	// RankingProgress/Ranking1/Ranking2/RankingTime are process-wide globals, not
	// per-pair — only one duel occupies the arena at a time.
	duel duelArena

	// events is the timer-driven world-event state (issue #116): weather, the
	// tower war window, the kingdom clear-area delay. Like every legacy
	// equivalent in Server.cpp these are process-wide globals, so one instance
	// per server. Loop-only.
	events worldEventState

	// eventRNG is a DEDICATED MSVC stream for world-event rolls. The legacy draws
	// them from the single global rand(), but that stream is the one our
	// drop/refine/critical goldens pin the call order of (refine_test.go,
	// loot_test.go, combat_test.go): a per-minute weather draw on it would
	// invalidate every one of them. Documented parity deviation, issue #116.
	//
	// Typed as the interface (not *rng.MSVC) so tests can substitute a scripted
	// or counting generator; production always holds an MSVC.
	eventRNG worldevents.Rand

	// treasures is g_pTreasure[8] (Server.cpp:580), the Dragão Dourado swap
	// table (golddragon.go). Zero like the shipped gameconfig.txt; loop-only.
	treasures [8]treasureEntry
}

// worldEventRNGSeed is the fallback seed for eventRNG, used when Config leaves
// EventRNGSeed zero (tests). It is NOT a legacy value — the original has no
// srand() at all (rng package doc) — it exists only to keep world-event draws
// off the world's parity stream.
//
// Production overrides it from the wall clock: the legacy weather rolls share
// the global rand(), whose state every player's drops and criticals advance, so
// they never actually repeat across restarts. Our dedicated stream has no such
// churn, and a fixed seed would replay the same weather sequence at the same
// ticks on every boot.
const worldEventRNGSeed uint32 = 116

// worldEventState is the loop-owned runtime state of the timer-driven world
// events. Each field names the legacy global it ports.
type worldEventState struct {
	weather      int32 // CurrentWeather, 0/1/2 (Server.cpp:688)
	forceWeather int32 // ForceWeather; -1 = automatic rolls (Server.cpp:637)
	kingdom1     uint8 // Kingdom1Clear, delayed throne-room wipe state
	kingdom2     uint8 // Kingdom2Clear, delayed throne-room wipe state
	tower        worldevents.Tower
	towerOwner   uint16
	castle       worldevents.Castle
}

// New builds a Dispatcher with the batch-1 routes registered.
func New(cfg Config) *Dispatcher {
	if cfg.ClientVersion == 0 {
		cfg.ClientVersion = protocol.AppVersion
	}
	if cfg.MaxFailLogin <= 0 {
		cfg.MaxFailLogin = 3
	}
	if cfg.KefraEntriesPerScroll <= 0 {
		cfg.KefraEntriesPerScroll = defaultKefraEntriesPerScroll
	}
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.EventRNGSeed == 0 {
		cfg.EventRNGSeed = worldEventRNGSeed
	}
	d := &Dispatcher{
		cfg:              cfg,
		log:              cfg.Log,
		routes:           make(map[protocol.Type]handlerFunc),
		fails:            make(map[string]int),
		combineFamilies:  cfg.CombineFamilies,
		odinCatalog:      cfg.OdinCatalog,
		combineCatalog:   cfg.CombineCatalog,
		compRate:         cfg.CompRate,
		questRates:       cfg.QuestRates,
		baseMobs:         cfg.BaseMobs,
		summonMobs:       cfg.SummonMobs,
		vineMob:          cfg.VineMob,
		itemPrices:       cfg.ItemPrices,
		itemEffects:      cfg.ItemEffects,
		itemReqs:         cfg.ItemReqs,
		itemVolatiles:    cfg.ItemVolatiles,
		itemPos:          cfg.ItemPos,
		itemUnique:       cfg.ItemUnique,
		itemGrades:       cfg.ItemGrades,
		itemExtra:        cfg.ItemExtra,
		itemNames:        cfg.ItemNames,
		sancRate:         cfg.SancRate,
		expEvents:        cfg.ExpEvents,
		fieldExp:         cfg.TrainingFieldExp,
		spells:           cfg.Spells,
		heights:          cfg.Heights,
		attrs:            cfg.Attrs,
		now:              cfg.Now,
		affectDur:        cfg.AffectDuration,
		serverIndex:      cfg.ServerIndex,
		guildWars:        make(map[uint16]uint16),
		guildAllies:      make(map[uint16]uint16),
		npcSource:        cfg.NpcConfig,
		managedNPCs:      make(map[string]int),
		worldEventSource: cfg.WorldEvents,
		castleQuests:     cfg.CastleQuests,
		eventRNG:         rng.NewSeeded(cfg.EventRNGSeed),
		events:           worldEventState{forceWeather: weatherAuto},
	}
	d.events.tower = worldevents.NewTower(towerDefaultHour)
	for i := range d.guildZones {
		d.guildZones[i].Zone = i
	}
	// The effective price map starts as the content catalog and is later overlaid
	// with moderator overrides; keep the base immutable so an override can be
	// cleared. When there is no catalog both stay nil (buy/sell simply find no price).
	d.baseItemPrices = cfg.ItemPrices
	d.itemPrices = cloneInt32Map(cfg.ItemPrices)
	if d.sancRate == nil {
		// No content tree: fall back to the compiled g_pSancRate, like the original
		// server before it reads SancRate.txt over it.
		d.sancRate = content.DefaultSancRate()
	}
	if d.questRates == nil {
		d.questRates = content.DefaultQuestRates()
	}
	if d.combineFamilies == nil {
		d.combineFamilies = make(map[protocol.Type]CombineFamily)
	}
	for _, ty := range combineItemTypes {
		if _, ok := d.combineFamilies[ty]; !ok {
			d.combineFamilies[ty] = defaultCombineFamily(fmt.Sprintf("combine-%#x", uint16(ty)))
		}
	}
	d.routes[protocol.MsgAccountLogin] = d.accountLogin
	d.routes[protocol.MsgCreateCharacter] = d.createCharacter
	d.routes[protocol.MsgDeleteCharacter] = d.deleteCharacter
	d.routes[protocol.MsgCharacterLogin] = d.characterLogin
	d.routes[protocol.MsgCharacterLogout] = d.characterLogout
	d.routes[protocol.MsgRestart] = d.restart
	// Batch 2 — movement & view.
	d.routes[protocol.MsgAction] = d.action
	d.routes[protocol.MsgAction2] = d.action
	d.routes[protocol.MsgAction3] = d.action
	d.routes[protocol.MsgMotion] = d.motion
	d.routes[protocol.MsgChangeCity] = d.changeCity
	d.routes[protocol.MsgReqTeleport] = d.reqTeleport
	d.routes[protocol.MsgNoViewMob] = d.noViewMob
	d.routes[protocol.MsgPKMode] = d.pkMode
	// Batch 3 — combat.
	d.routes[protocol.MsgAttack] = d.attack
	d.routes[protocol.MsgAttackOne] = d.attack
	d.routes[protocol.MsgAttackTwo] = d.attack
	// Batch 4 — items.
	d.routes[protocol.MsgDropItem] = d.dropItem
	d.routes[protocol.MsgGetItem] = d.getItem
	d.routes[protocol.MsgUseItem] = d.useItem
	d.routes[protocol.MsgDeleteItem] = d.deleteItem
	d.routes[protocol.MsgSplitItem] = d.splitItem
	d.routes[protocol.MsgUpdateItem] = d.updateItem
	// NPC shop.
	d.routes[protocol.MsgREQShopList] = d.reqShopList
	d.routes[protocol.MsgBuy] = d.buy
	d.routes[protocol.MsgSell] = d.sell
	// Cargo (account warehouse) — gold deposit/withdraw; item moves go via useItem.
	d.routes[protocol.MsgDeposit] = d.deposit
	d.routes[protocol.MsgWithdraw] = d.withdraw
	// Batch 5 — P2P trade.
	d.routes[protocol.MsgTradingItem] = d.tradingItem
	d.routes[protocol.MsgTrade] = d.trade
	d.routes[protocol.MsgQuitTrade] = d.quitTrade

	// Personal shop / autotrade (issue #115). Closing a shop is RemoveTrade
	// (movement / QuitTrade / item ops all route through removeTrade), so there is
	// no dedicated close route — _MSG_Deprivate is a guild op, left unrouted.
	d.routes[protocol.MsgSendAutoTrade] = d.sendAutoTrade
	d.routes[protocol.MsgReqTradeList] = d.reqTradeList
	d.routes[protocol.MsgReqBuy] = d.reqBuy
	// Batch 6 — combine/refine (one engine, all Item[]-based variants).
	for _, ty := range combineItemTypes {
		d.routes[ty] = d.combineItem
	}
	d.routes[protocol.MsgCombineItemExtracao] = d.combineExtracao
	d.routes[protocol.MsgCombineItemOdin] = d.combineItemOdin
	d.routes[protocol.MsgCombineItemAilyn] = d.combineItemAilyn
	d.routes[protocol.MsgCombineItemTiny] = d.combineItemTiny
	d.routes[protocol.MsgCombineItemShany] = d.combineItemShany
	d.routes[protocol.MsgCombineItemAgatha] = d.combineItemAgatha
	d.routes[protocol.MsgCombineItemLindy] = d.combineItemLindy
	d.routes[protocol.MsgCombineItemAlquimia] = d.combineItemAlquimia
	d.routes[protocol.MsgCombineItemEhre] = d.combineItemEhre
	// Batch 7 — party & guild.
	d.routes[protocol.MsgSendReqParty] = d.sendReqParty
	d.routes[protocol.MsgAcceptParty] = d.acceptParty
	d.routes[protocol.MsgRemoveParty] = d.removeParty
	d.routes[protocol.MsgInviteGuild] = d.inviteGuild
	d.routes[protocol.MsgGuildAlly] = d.guildAlly
	d.routes[protocol.MsgWar] = d.war
	d.routes[protocol.MsgChallange] = d.challange
	d.routes[protocol.MsgChallangeConfirm] = d.challangeConfirm
	// Batch 8 — chat, bonus, quest/cash (stubs).
	d.routes[protocol.MsgMessageChat] = d.messageChat
	d.routes[protocol.MsgMessageWhisper] = d.messageWhisper
	d.routes[protocol.MsgApplyBonus] = d.applyBonus
	d.routes[protocol.MsgSetShortSkill] = d.setShortSkill
	d.routes[protocol.MsgAccountSecure] = d.accountSecure
	d.routes[protocol.MsgQuest] = d.quest
	d.routes[protocol.MsgMasterGriff] = d.masterGriff
	d.routes[protocol.MsgReqRanking] = d.reqRanking
	d.routes[protocol.MsgCapsuleInfo] = d.capsuleInfo
	d.routes[protocol.MsgPutoutSeal] = d.putoutSeal
	return d
}

// Handle is the world.Handler. It runs in the loop goroutine.
func (d *Dispatcher) Handle(w *world.World, s *world.Session, h protocol.Header, payload []byte) {
	d.ensureGuildStateLoaded(w)
	fn, ok := d.routes[h.Type]
	// DIAGNOSTIC: log every received Type (hex) so client packets can be mapped.
	d.log.Info("recv packet", "conn", s.Conn, "type", formatType(h.Type), "len", len(payload), "routed", ok)
	if !ok {
		return
	}
	fn(w, s, h, payload)
}

func formatType(t protocol.Type) string {
	const hexdigits = "0123456789abcdef"
	v := uint16(t)
	return "0x" + string([]byte{hexdigits[v>>12&0xf], hexdigits[v>>8&0xf], hexdigits[v>>4&0xf], hexdigits[v&0xf]})
}

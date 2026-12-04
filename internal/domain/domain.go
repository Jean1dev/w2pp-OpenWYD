// Package domain holds the relational target model for migrated accounts
// (data-formats.md §4). It is the compiler-independent representation the
// converter produces from the raw save structs (savefmt) and that the
// persistence layer writes to PostgreSQL. Fixed-size arrays of the C structs are
// normalized into slices; empty item slots (sIndex==0) are dropped.
package domain

import "time"

// Account is one migrated account with its characters and shared cargo.
//
// Secrets are stored ONLY as hashes: PassHash, PinHash and BlockPassHash are
// argon2id (the original plaintext is discarded on import — data-formats.md §1.3,
// migration-plan.md §5). Name is the canonical lowercase login.
type Account struct {
	Name          string
	PassHash      string
	PinHash       string
	BlockPassHash string
	RealName      string
	Email         string
	Telephone     string
	Address       string
	SSN1          int32
	SSN2          int32
	DonateBalance int32
	CargoCoin     int32
	IsBlocked     bool
	Year          int32 // legacy "once per day" controls, kept raw
	YearDay       int32
	Characters    []Character
	Cargo         []Item // owner_kind = account_cargo
}

// Character is one of an account's up to four characters.
type Character struct {
	Slot         int
	Name         string
	Class        uint8
	Clan         uint8
	GuildID      uint16
	GuildLevel   uint8
	Level        int32
	Exp          int64
	Coin         int32
	Str          int16
	Int          int16
	Dex          int16
	Con          int16
	ScoreBonus   uint16
	SpecialBonus uint16
	SkillBonus   uint16
	Special      [4]int16 // BaseScore.Special[4]: allocated mastery points
	// Base is the equipment-free BaseScore (attributes and HP/MP maxima). Str..Con
	// and MaxHp/MaxMp above are the CurrentScore; the base used to be rebuilt at
	// login by subtracting the equipment bonus of that moment, which drifted for
	// good whenever the bonus rules changed between a save and a login.
	// HasBase is false for a row saved before migration 0027.
	HasBase            bool
	BaseStr            int16
	BaseInt            int16
	BaseDex            int16
	BaseCon            int16
	BaseMaxHp          int32
	BaseMaxMp          int32
	MaxHp              int32
	MaxMp              int32
	Hp                 int32
	Mp                 int32
	Critical           uint8
	RegenHP            uint16
	RegenMP            uint16
	ResistFire         int8
	ResistIce          int8
	ResistThunder      int8
	ResistMagic        int8
	LearnedSkill       int32
	SecLearnedSkill    int32
	Magic              uint32
	SaveX              int16
	SaveY              int16
	LastCity           int16  // last city (0..3); login spawn = that city's default area
	Citizen            uint8  // MobExtra.Citizen
	ClassMaster        uint8  // MobExtra.ClassMaster
	CelLv40            uint8  // MobExtra.QuestInfo.Celestial.Lv40 (celestial level-40 gate)
	CelLv90            uint8  // MobExtra.QuestInfo.Celestial.Lv90 (celestial level-90 gate)
	CelCircle          uint8  // MobExtra.QuestInfo.Circle (Cythera Arcana quest done)
	CelReset           uint8  // MobExtra.QuestInfo.Celestial.Reset (Pedra da Furia resets 0..3, issue #408)
	CelAdd120          uint8  // MobExtra.QuestInfo.Celestial.Add120 (Sub-Celestial diadem add at 120 granted, issue #409)
	CelAdd150          uint8  // MobExtra.QuestInfo.Celestial.Add150 (Sub-Celestial diadem add at 150 granted, issue #409)
	CelAdd180          uint8  // MobExtra.QuestInfo.Celestial.Add180 (Sub-Celestial diadem add at 180 granted, issue #409)
	CelAdd200          uint8  // MobExtra.QuestInfo.Celestial.Add200 (Sub-Celestial diadem add at stored 199 granted, issue #409)
	CelestialLevel     int16  // MobExtra.QuestInfo.Celestial.CelestialLevel (parked Celestial's level, issue #410)
	SubCelestialLevel  int16  // MobExtra.QuestInfo.Celestial.SubCelestialLevel (parked Sub-Celestial's level, issue #410)
	SaveCelestial      []byte // MobExtra.SaveCelestial[2], opaque to the dbServer (tmserver world.MarshalCelestialSheets, issue #410)
	TerraMistica       uint8  // MobExtra.QuestInfo.Mortal.TerraMistica (AMU_MISTICO, issue #139)
	NewbieQuest        uint8  // MobExtra.QuestInfo.Mortal.Newbie (Campo de Treino step 0..4, issue #395)
	MolarGargula       uint8  // MobExtra.QuestInfo.Mortal.MolarGargula (Molar de Gargula used, issue #398)
	PilulaOrc          uint8  // MobExtra.QuestInfo.Mortal.PilulaOrc (Pilula do Poder Magico used, issue #404)
	ArchLv355          uint8  // MobExtra.QuestInfo.Arch.Level355
	ArchLv370          uint8  // MobExtra.QuestInfo.Arch.Level370
	MortalLevel        uint16 // MobExtra.QuestInfo.Arch.MortalLevel
	CelestialArchLevel uint8  // MobExtra.QuestInfo.Celestial.ArchLevel
	ArchCrystalStage   uint8  // QuestInfo.Arch.Cristal (0..4)
	Soul               uint8  // MobExtra.Soul
	Fame               int32  // MobExtra.Fame
	KefraTicket        int32  // Remaining Hall of Kefra entries, per character.
	NightmareEntries   int32  // Remaining Arcane Nightmare entries.
	LastNightmareUse   int64  // Unix time of the last Nightmare deed use.
	PKPoint            uint8  // GetFunc.cpp KILL_MARK slot: chaos/karma counter, 75 = neutral (issue #210)
	Guilty             uint8  // KILL_MARK slot: PvP "red nick" decay counter
	CurKill            uint8  // current PvP kill streak (MobName[13])
	TotKill            uint16 // lifetime PvP kills (MobName[14..15])
	SkillBar           [4]uint8
	ShortSkill         [16]uint8
	Equip              []Item // owner_kind = char_equip
	Carry              []Item // owner_kind = char_carry
	Affects            []Affect
}

// KingdomCapeQuote is the persisted, versioned sapphire price snapshot.
type KingdomCapeQuote struct {
	Revision      int64
	HekalotiaCost int32
	AkeloniaCost  int32
}

// KingdomCapeGuild is the guild side effect of a kingdom-cape purchase: when
// the buyer leads a guild, that guild takes the kingdom as its Clan and, on
// the Celestial branch only, loses its Fame (_MSG_Quest.cpp:954-971,1098-1114).
// A zero ID means the buyer is not a guild leader.
type KingdomCapeGuild struct {
	ID        uint16
	ResetFame bool
}

// RankingEntry is a web-facing character ranking projection. Rank is assigned
// by the caller after pagination; the store returns entries in ranking order.
type RankingEntry struct {
	Rank        int32
	Name        string
	Class       uint8
	Clan        uint8
	GuildID     uint16
	Level       int32
	Exp         int64
	ClassMaster uint8
}

// DuelRankingEntry is a web-facing PvP win/loss leaderboard projection (issue
// #118, character_pvp_stats). Rank is assigned by the caller after pagination,
// same as RankingEntry.
type DuelRankingEntry struct {
	Rank    int32
	Name    string
	Class   uint8
	Clan    uint8
	GuildID uint16
	Wins    int32
	Losses  int32
}

// Guild is the durable guild registry entry. ID is the legacy ushort value
// written into STRUCT_MOB.Guild and shown by the 7662 client.
type Guild struct {
	ID      uint16
	Name    string
	Clan    uint8
	Fame    int32
	Citizen uint8
}

// GuildRelationKind identifies one directed guild relation row.
type GuildRelationKind uint8

// Guild relation kinds.
const (
	GuildRelationNone GuildRelationKind = iota
	GuildRelationAlly
	GuildRelationWar
)

// GuildRelation is one directed ally/war relation between guilds.
type GuildRelation struct {
	GuildID       uint16
	TargetGuildID uint16
	Kind          GuildRelationKind
}

// GuildZone is the persisted STRUCT_GUILDZONE subset used by city ownership,
// challenge bids, city tax and castle ownership.
type GuildZone struct {
	Zone           int
	ChargeGuild    uint16
	ChallengeGuild uint16
	Clan           uint8
	Victory        uint8
	CityTax        uint8
	ChallengeMoney int64
	TaxVault       int64
}

// GuildTowerState stores the current GTorre owner.
type GuildTowerState struct {
	OwnerGuild    uint16
	UpdatedAtUnix int64
}

// CastleQuestState stores the single active Castle/Zakum quest state.
type CastleQuestState struct {
	Level      int32
	TimeLeft   int32
	Clear      bool
	LeaderName string
}

// Item is a normalized inventory/equip/cargo entry. Slot preserves the array
// index (positional meaning); empty slots are not represented.
type Item struct {
	Slot  int
	Index int16
	Eff1  uint8
	EffV1 uint8
	Eff2  uint8
	EffV2 uint8
	Eff3  uint8
	EffV3 uint8
	// ExpiresAt is the Unix-seconds expiry for timed items (0 = permanent).
	ExpiresAt int64
}

// Affect is a persisted buff/debuff (affect[char][32]).
type Affect struct {
	Type  uint8
	Value uint8
	Level uint16
	Time  uint32
}

// NPCDefinition is a moderator-editable NPC/spawn block (npc-editing-plan.md).
// It is cold configuration owned by Postgres, materialized into a live entity by
// tmServer's single-owner loop — never the reverse. Slug is the stable id;
// TemplateName points at the 816-byte STRUCT_MOB in Release/TMsrv/run/npc/.
type NPCDefinition struct {
	ID                            int64
	Slug                          string
	TemplateName                  string
	DisplayName                   string
	Enabled                       bool
	MapID                         int32
	PosX                          int32
	PosY                          int32
	RouteType                     int16
	Merchant                      int16
	Origin                        string
	GeneratorIndex                int32
	FollowerTemplate              string
	MinuteGenerate                int32
	MinGroup, MaxGroup, MaxNumMob int32
	Formation                     int16
	SegX, SegY, SegRange, SegWait [5]int32
	FightAction, DieAction        [4]string
	Shop                          []NPCShopItem // merchant stock; overlays the template Carry[]
}

// NPCShopItem is one shop slot of a merchant NPC. Prices are NOT stored here —
// the moderator edits the global catalog price (ItemPriceOverride).
type NPCShopItem struct {
	Slot      int16
	ItemIndex int32
	Quantity  int16 // stack amount; 1 means a single item
	Eff1      uint8
	EffV1     uint8
	Eff2      uint8
	EffV2     uint8
	Eff3      uint8
	EffV3     uint8
}

// ItemPriceOverride is a global per-item price set by a moderator. It overlays
// the content catalog price for every NPC that sells the item.
type ItemPriceOverride struct {
	ItemIndex int32
	Price     int64
}

// WorldEventConfig is the moderator-managed global event state (issue #116).
// It is cold configuration owned by Postgres and materialized into the tmServer
// loop through dbServer polling. CurrentIndex is live event progress: tmServer
// advances it after a successful indexed/global event drop and persists it back
// without treating that progress write as a moderator config change.
type WorldEventConfig struct {
	Enabled            bool
	ItemIndex          int32
	Rate               int32
	StartIndex         int32
	CurrentIndex       int32
	EndIndex           int32
	Indexed            bool
	NoticeEnabled      bool
	DoubleExpEnabled   bool
	NewbieEventEnabled bool
}

// MobTemplateStat is a moderator-editable stat override for a raw STRUCT_MOB
// mob/NPC template file (Release/TMsrv/run/npc/<TemplateName>) —
// mob-template-editing-plan.md, the equivalent-tool successor to the legacy
// EDITAPPMOB. It covers every field EDITAPPMOB edits except Carry[] (already
// npc_shop_item) and DB-managed spawn position (already NPCDefinition).
// BaseScore and CurrentScore are not modeled separately: tmServer mirrors the
// same values into both, matching EDITAPPMOB's own `CurrentScore = BaseScore`
// on save. Absence of a row means the raw template bytes are used unchanged.
type MobTemplateStat struct {
	TemplateName string
	DisplayName  string // "" keeps the template file's own name
	Clan         uint8
	Merchant     uint8 // STRUCT_MOB top-level Merchant — distinct from NPCDefinition.Merchant
	Class        uint8
	Coin         int32
	Exp          int64
	SPX, SPY     int32
	Level        int32
	AC           int32
	Damage       int32
	ChaosRate    uint8
	AttackRun    uint8
	Direction    uint8
	Str          int16
	Int          int16
	Dex          int16
	Con          int16
	Special      [4]int16
	MaxHp        int32
	Hp           int32
	MaxMp        int32
	Mp           int32
	LearnedSkill int32
	ScoreBonus   uint16
	SkillBar     [4]uint8
	RegenHP      uint16
	RegenMP      uint16
	Resist       [4]int8
	Equip        []MobTemplateEquipItem
}

// MobTemplateEquipItem is one Equip[] slot override for a mob template
// (0..15), same shape as NPCShopItem minus Quantity (equip slots don't stack).
type MobTemplateEquipItem struct {
	Slot      int16
	ItemIndex int32
	Eff1      uint8
	EffV1     uint8
	Eff2      uint8
	EffV2     uint8
	Eff3      uint8
	EffV3     uint8
}

// DonateShopItem is one moderator-managed offer in the donate web shop (issue
// #34): an item (index + up to three effect/value pairs) sold for Price units of
// the account's donate balance. It is cold config owned by Postgres — the
// tmServer never reads it; only the web-api serves the vitrine and processes
// purchases. ExpiresDays > 0 makes the delivered item timed.
type DonateShopItem struct {
	ID          int64
	ItemIndex   int32
	Eff1        uint8
	EffV1       uint8
	Eff2        uint8
	EffV2       uint8
	Eff3        uint8
	EffV3       uint8
	Price       int32
	Title       string
	Description string
	Enabled     bool
	ExpiresDays int32
}

// Delivery is one pending item grant the tmServer drains from delivery_queue
// into the account cargo (web-platform-plan.md §mailbox). ExpiresAt on the Item
// is absolute Unix-seconds (0 = permanent).
type Delivery struct {
	ID   int64
	Item Item
}

// DailyRewardItem is one moderator-managed offer in the daily reward catalog
// (issue #35): an item (index + up to three effect/value pairs) claimable once
// per account per UTC calendar day, free of charge. Cold config owned by
// Postgres — the tmServer never reads it; only the web-api serves the vitrine
// and processes claims. ExpiresDays > 0 makes the delivered item timed.
type DailyRewardItem struct {
	ID          int64
	ItemIndex   int32
	Eff1        uint8
	EffV1       uint8
	Eff2        uint8
	EffV2       uint8
	Eff3        uint8
	EffV3       uint8
	Title       string
	Description string
	Enabled     bool
	ExpiresDays int32
}

// TopupOrder is one payment-method-agnostic donate top-up order (web-api). The
// portal owns no database, so the order and the idempotency of its credit live
// in Postgres. ExternalReference (the portal's UUID) is the idempotency anchor;
// PaymentMethod/Status are the wire enums' integer values (1=PIX/2=CREDIT_CARD;
// 1=PENDING/2=PAID). AmountCents is money in integer cents — never a float.
type TopupOrder struct {
	ID                int64
	ExternalReference string
	AccountID         int64
	Credits           int32
	AmountCents       int64
	PaymentMethod     int16
	Status            int16
}

// --- painel de faturamento read models (web.v1.DonateRevenueAdminService) ---
//
// These are READ projections only. TopupOrder above stays the write-path input
// for CreateTopupOrder: created_at/confirmed_at are set by Postgres and provider
// is written by nothing, so carrying them there would be three fields that lie.
//
// Two units appear below and they NEVER mix. *Cents is real money in integer BRL
// cents (never a float). Credits/*Credits is the in-game donate wallet unit,
// whose exchange rate is a property of each individual order.
//
// Revenue is recognized on ConfirmedAt, not CreatedAt: an order is only money
// once the gateway settled it and ConfirmTopupOrder flipped it to PAID.

// TopupOrderRow is one donate_topup_order joined with its buyer's account and
// payer profile — the moderation table's row. PayerCPF holds the raw 11 digits
// as stored; the service masks it before it reaches the wire.
type TopupOrderRow struct {
	ID                int64
	ExternalReference string
	AccountID         int64
	AccountName       string
	AccountEmail      string
	PayerName         string
	PayerCPF          string
	Credits           int32
	AmountCents       int64
	PaymentMethod     int16
	Provider          string // always "" today: CreateTopupOrder never writes it
	Status            int16
	CreatedAt         time.Time
	ConfirmedAt       *time.Time // nil while PENDING
}

// RevenueTotals is the money KPI header. Paid* are recognized on confirmed_at;
// Created/Pending* are scoped by created_at instead, because they measure funnel
// volume rather than revenue. PendingCents is NOT revenue and must never be
// added to GrossCents.
type RevenueTotals struct {
	PaidOrders     int64
	GrossCents     int64
	CreditsSold    int64
	DistinctBuyers int64
	CreatedOrders  int64
	PendingOrders  int64
	PendingCents   int64
}

// RevenueByMethod is recognized revenue split by payment gateway.
type RevenueByMethod struct {
	PaymentMethod int16
	PaidOrders    int64
	GrossCents    int64
}

// RevenuePoint is one bucket of the revenue time series. BucketStart is the
// instant the bucket opens; empty buckets are present with zeroed counters, so
// callers never do date math to fill gaps.
type RevenuePoint struct {
	BucketStart    time.Time
	PaidOrders     int64
	GrossCents     int64
	CreditsSold    int64
	DistinctBuyers int64
}

// TopBuyer ranks one account by revenue inside a window alongside its all-time
// aggregate. The Lifetime* fields ignore the window on purpose — that is what
// makes them an LTV.
type TopBuyer struct {
	AccountID          int64
	AccountName        string
	AccountEmail       string
	WindowPaidOrders   int64
	WindowGrossCents   int64
	LifetimePaidOrders int64
	LifetimeGrossCents int64
	LifetimeCredits    int64
	FirstPaidAt        time.Time
	LastPaidAt         time.Time
	DonateBalance      int32 // current wallet: point-in-time, not a window value
}

// DonateLedgerEntry is one donate wallet movement read from donate_shop_audit.
// Subject is whose balance moved; Actor is who caused it. They differ only for
// 'credit_balance', where the actor is the granting moderator and the subject
// lives in the audit JSON (internal/store/donate.go:207). CreditsDelta is
// SIGNED — negative on a purchase, positive on a credit — so the column sums to
// a meaningful net.
type DonateLedgerEntry struct {
	ID                 int64
	Action             string // "purchase" | "credit_balance"
	CreatedAt          time.Time
	SubjectAccountID   int64
	SubjectAccountName string
	ActorAccountID     int64
	ActorAccountName   string
	CreditsDelta       int64
	BalanceAfter       int64
	ShopItemID         int64  // 0 for credit_balance
	ShopItemTitle      string // "" when the offer was deleted since the purchase
	Reason             string // credit_balance only: the moderator's note
}

// DonateLedgerTotals aggregates the wallet movements in a window, in credits.
type DonateLedgerTotals struct {
	ShopPurchases  int64
	CreditsSpent   int64
	ManualCredits  int64
	CreditsGranted int64
}

// AccountSummary is the identity projection the panel's account picker needs to
// turn a typed login into an account_id filter. It exposes no credentials.
type AccountSummary struct {
	ID            int64
	Name          string
	Email         string
	DonateBalance int32
	Role          string
	IsBlocked     bool
}

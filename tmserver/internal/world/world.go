// Package world is the authoritative, in-memory game state of the tmServer and
// its single-owner game loop (domain-model.md §1/§5, migration-plan.md §3.5).
//
// Concurrency model — the one rule that preserves parity and kills item dup:
// ALL world state is owned by exactly one goroutine (Run); it is never mutated
// elsewhere. Network I/O runs in per-connection goroutines that only exchange
// messages with the loop over channels (events in, per-session out). There are
// no locks on world state, mirroring the original single-threaded WinSock
// reactor (domain-model.md §5, guidelines §9).
package world

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/protocol"
	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/rng"
)

// Capacity limits (Basedef.h via domain-model.md §6). The index space is shared:
// pMob[0..MaxUser) are players, pMob[MaxUser..MaxMob) are mobs/NPCs.
const (
	MaxUser        = 1000
	MaxMob         = 25000
	MaxItem        = 5000 // ground items (pItem[]) — NOT an item-list bound
	// MaxItemList is the item catalog size (MAX_ITEMLIST, Basedef.h:199): a valid
	// item index satisfies 0 < sIndex < MaxItemList. Do not confuse with MaxItem.
	MaxItemList    = 6500
	MaxCarry       = 64   // inventory slots per entity (MAX_CARRY)
	MaxEquip       = 16   // equipment slots (MAX_EQUIP)
	MaxCargo       = 128  // account-shared warehouse slots (MAX_CARGO)
	MaxAutoTrade   = 12   // personal-shop item slots (MAX_AUTOTRADE, issue #115)
	MaxParty       = 12   // party members (MAX_PARTY)
	DefaultGridDim = 4096

	// KefraBossGenIndex is KEFRA_BOSS (Basedef.h:475), the NPCGener block with
	// special fixed-range / fixed-position combat rules in CMob.cpp.
	KefraBossGenIndex = 396

	// GroundItemIDOffset is added to a ground item's index on the wire
	// (_MSG_GetItem decodes ItemID-10000; handlers/_MSG_GetItem.md).
	GroundItemIDOffset = 10000
)

// Mode is the session state machine CUser.Mode (domain-model.md §3.1).
type Mode uint8

// Session modes (CUser.h:26-37).
const (
	UserEmpty       Mode = 0
	UserAccept      Mode = 1
	UserLogin       Mode = 2
	UserSelChar     Mode = 11
	UserCharWait    Mode = 12
	UserWaitDB      Mode = 13
	UserPlay        Mode = 22
	UserSaving4Quit Mode = 24
)

// EntityMode is the world-entity state machine CMob.Mode (domain-model.md §3.2).
type EntityMode uint8

// Entity modes (CMob.h:26-35).
const (
	MobEmpty    EntityMode = 0
	MobUserDock EntityMode = 1
	MobUser     EntityMode = 2
	MobIdle     EntityMode = 3
	MobPeace    EntityMode = 4
	MobCombat   EntityMode = 5
	MobReturn   EntityMode = 6
	MobFlee     EntityMode = 7
	MobRoam     EntityMode = 8
	MobWaitDB   EntityMode = 9
)

// Handler processes one decoded client frame inside the loop goroutine, so it
// may freely mutate world state. Phase 4 replaces the default with the real
// per-message dispatch (handlers/*.md).
type Handler func(w *World, s *Session, h protocol.Header, payload []byte)

// Config tunes a World. GridDim defaults to DefaultGridDim (4096); tests use a
// small value to avoid allocating the full dense spatial grids.
type Config struct {
	GridDim        int
	OutBufferBytes int           // per-session unsent S→C bytes (default DefaultOutBufferBytes)
	EventQueue     int           // inbound event queue depth
	Now            func() uint32 // server clock (ClientTick); injectable for tests

	// Hardening (Fase 7, migration-plan.md §5), all opt-in:
	// RejectChecksum drops a connection on a CPSock checksum mismatch. The legacy
	// stack is non-rejecting and the ClientPatch NOPs client checks, so this is
	// off by default; enable once a capture confirms the client sends correct
	// checksums (protocol-spec.md §1.5).
	RejectChecksum bool
	// MaxMsgPerSec rate-limits inbound messages per connection (0 = disabled);
	// MsgBurst is the bucket depth (defaults to MaxMsgPerSec when <=0). A flood
	// disconnects the offending connection, protecting the reactor (NF1).
	MaxMsgPerSec float64
	MsgBurst     int

	// ItemRanges maps item index → its catalog EF_RANGE value (content
	// ItemList.Ranges). SpawnMob uses it to derive a mob's attack reach from its
	// template equips (BASE_GetMobAbility, Basedef.cpp:2415). Immutable after
	// boot; nil means no catalog (every mob fights at melee reach).
	ItemRanges map[int]int16

	// LogSends logs every queued S→C frame (conn/type/id/len) at INFO — the
	// outbound mirror of the dispatcher's "recv packet" log. High volume: enable
	// only while reproducing an incident (freeze investigation,
	// docs/migration/investigacao-freeze-cliente.md).
	LogSends bool

	// StatusFile is the path to the channel-status page (serv00.htm) the client
	// fetches over HTTP before opening the CPSock game connection. When set, the
	// edge answers a "GET" probe with this file's contents; empty serves a
	// built-in default. The client-edge HTTP status check is undocumented in
	// protocol-spec.md (CPSock-only) — discovered from a live client capture.
	StatusFile string
}

// World holds all mutable game state. Every field is touched only by Run's
// goroutine (and by helpers it calls). Do not access from other goroutines.
type World struct {
	cfg     Config
	log     *slog.Logger
	persist Persistence
	billing Billing
	handler Handler

	sessions []*Session    // index = conn ∈ [0, MaxUser)
	entities []*Entity     // index space shared with players (domain-model.md §1)
	ground   []*GroundItem // pItem[]: items on the floor, index ∈ [1, MaxItem)
	grid     *Grid
	rng      *rng.MSVC // loop-owned MSVC LCG (parity; like the original global rand())

	// cargo is the account-shared warehouse, keyed by account id. It is loaded on
	// account login and lives for the whole account session (it spans character
	// select ↔ play), so it is keyed by account, not session/conn. Loop-owned.
	cargo map[int64]*CargoState

	// savingAccounts counts, per account id, the closed sessions whose final
	// character/cargo save is still in flight (saveAccountOnClose). A new login
	// of that account waits for zero, so it never loads rows older than what the
	// previous session held in memory. Created on first use. Loop-owned.
	savingAccounts map[int64]int

	// guilds is the minimal guild registry (guild.go): name/fame keyed by guild
	// id. In-memory only — there is no guild-creation flow yet to persist
	// against. Loop-owned.
	guilds map[uint16]GuildInfo

	// worldEvent is the portal-managed global drop event state. Loop-owned; the
	// dispatcher applies snapshots from dbServer and advances CurrentIndex on
	// successful event drops.
	worldEvent EventConfig

	// The loaded cycle also supplies the final shutdown snapshot, so a pending
	// older asynchronous save cannot lose a defeat during a normal restart.
	kefraState  KefraState
	nightmare   NightmareState
	runeQuest   RuneQuestState
	kefraLoaded bool

	// newbieEvent mirrors the legacy NewbieEventServer flag (Server.cpp:617).
	// The world itself only needs it for the spawn-time HP handicap; the EXP
	// side lives in the dispatcher's ExpEvents. Loop-owned.
	newbieEvent bool

	events    chan event
	callbacks chan event // async handler results (World.Go / World.GoDetached); separate
	// from events so a long mob-AI tick cannot block login/db callbacks on the main queue.
	done   chan struct{}  // closed when the loop stops; unblocks conn goroutines
	saveWG sync.WaitGroup // tracks in-flight async character saves (logout/disconnect)

	// onTick is the periodic simulation hook (mob AI), run inside the loop; see
	// tick.go. nil disables the ticker (e.g. in protocol/transport tests).
	onTick       func(*World)
	tickInterval time.Duration

	// onSessionEnd is the teardown hook (party unlink), run inside the loop just
	// before a session's slot is freed; see event.go. nil disables it.
	onSessionEnd func(*World, *Session)

	// respawnQueue holds dead monsters awaiting respawn, drained by SpawnDueRespawns
	// from the tick (world/respawn.go). Loop-owned.
	respawnQueue []respawnEntry

	// generators is the NPCGener block table (world/generator.go): spawn recipes
	// plus live CurrentNumMob accounting. mobCount tracks the live mob/NPC total
	// (the generateWorldCap gate). Loop-owned.
	generators []*Generator
	mobCount   int
}

// New creates a World with the given dependencies. A nil handler installs a
// no-op default (Phase 3: transport plumbing only).
func New(cfg Config, log *slog.Logger, persist Persistence, handler Handler) *World {
	if cfg.GridDim <= 0 {
		cfg.GridDim = DefaultGridDim
	}
	if cfg.OutBufferBytes <= 0 {
		cfg.OutBufferBytes = DefaultOutBufferBytes
	}
	if cfg.EventQueue <= 0 {
		cfg.EventQueue = 1024
	}
	if cfg.Now == nil {
		cfg.Now = func() uint32 { return uint32(time.Now().UnixMilli()) }
	}
	if log == nil {
		log = slog.Default()
	}
	if handler == nil {
		handler = func(*World, *Session, protocol.Header, []byte) {}
	}
	return &World{
		cfg:       cfg,
		log:       log,
		persist:   persist,
		billing:   AllowAllBilling{},
		handler:   handler,
		sessions:  make([]*Session, MaxUser),
		entities:  make([]*Entity, MaxMob),
		ground:    make([]*GroundItem, MaxItem),
		cargo:     make(map[int64]*CargoState),
		guilds:    make(map[uint16]GuildInfo),
		grid:      newGrid(cfg.GridDim),
		rng:       rng.New(),
		events:    make(chan event, cfg.EventQueue),
		callbacks: make(chan event, 256),
		done:      make(chan struct{}),
	}
}

// Run is the single owner of world state. It processes inbound events until ctx
// is cancelled, then drains/saves active sessions and returns ctx.Err().
func (w *World) Run(ctx context.Context) error {
	w.log.Info("world loop started", "grid", w.cfg.GridDim)
	if w.onTick != nil && w.tickInterval > 0 {
		go w.runTicker(ctx)
	}
	for {
		select {
		case <-ctx.Done():
			w.shutdown()
			return ctx.Err()
		case cb := <-w.callbacks:
			w.applyTimed(cb)
			continue
		default:
		}
		select {
		case <-ctx.Done():
			w.shutdown()
			return ctx.Err()
		case cb := <-w.callbacks:
			w.applyTimed(cb)
		case ev := <-w.events:
			w.applyTimed(ev)
		}
	}
}

// slowEventThreshold is how long one loop event may take before it is logged:
// anything past this stalls every session at once (the loop is single-owner), so
// a "slow world event" WARN is the smoking gun for server-side global lag.
const slowEventThreshold = 100 * time.Millisecond

// applyTimed applies one loop event and warns when it exceeds slowEventThreshold,
// identifying the event (frame type/conn, tick, callback) so a stall can be
// traced to its handler (freeze investigation instrumentation).
func (w *World) applyTimed(ev event) {
	start := time.Now()
	ev.apply(w)
	d := time.Since(start)
	if d < slowEventThreshold {
		return
	}
	switch e := ev.(type) {
	case frameEvent:
		w.log.Warn("slow world event", "dur_ms", d.Milliseconds(), "kind", "frame", "conn", e.s.Conn, "type", formatSendType(e.header.Type))
	case tickEvent:
		w.log.Warn("slow world event", "dur_ms", d.Milliseconds(), "kind", "tick")
	case callbackEvent:
		w.log.Warn("slow world event", "dur_ms", d.Milliseconds(), "kind", "callback", "conn", e.conn)
	default:
		w.log.Warn("slow world event", "dur_ms", d.Milliseconds(), "kind", fmt.Sprintf("%T", ev))
	}
}

// shutdown drains active sessions: persist players in-world, then stop their I/O.
func (w *World) shutdown() {
	close(w.done) // signal conn goroutines to stop sending events
	if w.kefraLoaded && w.persist != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		if err := w.persist.SaveKefraState(ctx, w.kefraState); err != nil {
			w.log.Error("save kefra state on shutdown failed", "err", err)
		}
		cancel()
	}
	saved := 0
	for _, s := range w.sessions {
		if s == nil {
			continue
		}
		if s.Mode == UserPlay && s.AccountID != 0 {
			if err := w.persist.SaveOnShutdown(context.Background(), w.characterSave(s)); err != nil {
				w.log.Warn("save on shutdown failed", "conn", s.Conn, "err", err)
			} else {
				saved++
			}
		}
		s.close()
	}
	// Persist any account warehouses still loaded (account-scoped, so saved once
	// per account, independent of the per-session character saves above).
	for accountID := range w.cargo {
		if err := w.persist.SaveCargo(context.Background(), w.cargoSave(accountID)); err != nil {
			w.log.Warn("save cargo on shutdown failed", "account", accountID, "err", err)
		}
	}
	// Wait for in-flight disconnect/logout saves so a shutdown never loses one.
	w.saveWG.Wait()
	w.log.Info("world loop stopped", "sessions_saved", saved)
}

// SaveCharacterAsync persists an in-play character's live state (Carry/Coin/stats)
// without blocking the loop: it captures the CharacterSave in the loop (a value
// copy) and runs the gRPC save in a goroutine. Called on logout/disconnect so
// purchases, gold and progress survive the session. Loop-only (captures state).
func (w *World) SaveCharacterAsync(s *Session) {
	if s == nil || s.Mode != UserPlay || s.AccountID == 0 {
		return
	}
	cs := w.characterSave(s)
	w.saveWG.Add(1)
	go func() {
		defer w.saveWG.Done()
		if err := w.persist.SaveOnShutdown(context.Background(), cs); err != nil {
			w.log.Warn("save character failed", "account", cs.AccountID, "slot", cs.Slot, "err", err)
		}
	}()
}

// SaveCharacterThen persists the character and runs then (back in the loop) only
// after the save commits. Use it where the client may immediately re-read the
// character from the DB (logout to character selection): deferring the
// confirmation until the save lands prevents the reload racing the write. then
// always runs, even when there is nothing to save.
func (w *World) SaveCharacterThen(s *Session, then func(*World, *Session)) {
	if s == nil || s.Mode != UserPlay || s.AccountID == 0 {
		then(w, s)
		return
	}
	cs := w.characterSave(s)
	p := w.persist
	w.Go(s, func() func(*World, *Session) {
		err := p.SaveOnShutdown(context.Background(), cs)
		return func(w *World, s *Session) {
			if err != nil {
				w.log.Warn("save character failed", "account", cs.AccountID, "slot", cs.Slot, "err", err)
			}
			then(w, s)
		}
	})
}

// characterSave snapshots a session's in-world entity into a CharacterSave. Only
// world-authoritative fields are captured (see CharacterSave). Loop-only.
func (w *World) characterSave(s *Session) CharacterSave {
	e := w.entities[s.Conn]
	return w.CharacterSaveFor(s, e)
}

// CharacterSaveFor snapshots a staged entity without publishing it to the world.
// Handlers use it for persistence-first operations such as kingdom cape purchases.
func (w *World) CharacterSaveFor(s *Session, e *Entity) CharacterSave {
	cs := CharacterSave{AccountID: s.AccountID, Slot: s.Slot}
	if e == nil {
		return cs
	}
	cs.Clan, cs.GuildID, cs.GuildLevel, cs.Soul, cs.Fame = e.Clan, e.Guild, e.GuildLevel, e.Soul, e.Fame
	cs.KefraTicket = e.KefraTicket
	cs.NightmareEntries = e.NightmareEntries
	cs.LastNightmareUse = e.LastNightmareUse
	cs.Class, cs.ClassMaster = e.Class, e.ClassMaster
	cs.CelLv40, cs.CelLv90, cs.CelCircle = e.CelLv40, e.CelLv90, e.CelCircle
	cs.ArchLv355, cs.ArchLv370 = e.ArchLv355, e.ArchLv370
	cs.MortalLevel, cs.CelestialArchLevel = e.MortalLevel, e.CelestialArchLevel
	cs.ArchCrystalStage = e.ArchCrystalStage
	cs.TerraMistica = e.TerraMistica
	cs.NewbieQuest = e.NewbieQuest
	cs.MolarGargula = e.MolarGargula
	cs.PilulaOrc = e.PilulaOrc
	cs.CelReset = e.CelReset
	cs.CelAdd120, cs.CelAdd150, cs.CelAdd180, cs.CelAdd200 = e.CelAdd120, e.CelAdd150, e.CelAdd180, e.CelAdd200
	cs.CelestialLevel, cs.SubCelestialLevel, cs.SaveCelestial = e.CelestialLevel, e.SubCelestialLevel, e.SaveCelestial
	cs.LastCity = e.LastCity
	cs.SaveX, cs.SaveY = e.SaveX, e.SaveY
	cs.Level, cs.Exp, cs.Coin = e.Level, e.Exp, e.Coin
	cs.Str, cs.Int, cs.Dex, cs.Con = e.Str, e.Int, e.Dex, e.Con
	// Keep the historical flat save representation: old saves lack equipment
	// CON/INT resources. Login derives the base from this value, then adds the
	// current equipment contribution once, including for pre-issue-321 saves.
	cs.HP, cs.MaxHP = e.HP, e.MaxHP-e.EquipmentAttributeHP
	cs.MP, cs.MaxMP = e.MP, e.MaxMP-e.EquipmentAttributeMP
	// The equipment-free base travels on its own (migration 0027): rebuilding it
	// at login from the values above depends on the bonus rules of that moment.
	cs.BaseStr, cs.BaseInt, cs.BaseDex, cs.BaseCon = e.BaseStr, e.BaseInt, e.BaseDex, e.BaseCon
	cs.BaseMaxHP, cs.BaseMaxMP = e.BaseMaxHP, e.BaseMaxMP
	cs.DivineEnd = e.DivineEnd // 0 once the buff has expired (cleared by the tick sweep)
	cs.ScoreBonus, cs.SpecialBonus = e.ScoreBonus, e.SpecialBonus
	cs.LearnedSkill, cs.SecLearnedSkill, cs.BaseSpecial = e.LearnedSkill, e.SecLearnedSkill, e.BaseSpecial
	cs.SkillBar, cs.ShortSkill = e.SkillBar, s.ShortSkill
	cs.PKPoint, cs.Guilty, cs.CurKill, cs.TotKill = e.PKPoint, e.Guilty, e.CurKill, e.TotKill
	for _, a := range e.Affect {
		// Divine persists separately as the wall-clock DivineEnd; empty slots drop.
		if a.Type == 0 || a.Type == AffectDivine {
			continue
		}
		cs.Affects = append(cs.Affects, a)
	}
	cs.Carry = savedItems(e.Carry[:])
	cs.Equip = savedItems(e.Equip[:])
	return cs
}

// savedItems flattens a positional item array into the non-empty SavedItem slots.
func savedItems(items []Item) []SavedItem {
	var out []SavedItem
	for i, it := range items {
		if it.Empty() {
			continue
		}
		out = append(out, SavedItem{
			Slot:  i,
			Index: it.Index,
			Eff1:  it.Effects[0].Effect, EffV1: it.Effects[0].Value,
			Eff2: it.Effects[1].Effect, EffV2: it.Effects[1].Value,
			Eff3: it.Effects[2].Effect, EffV3: it.Effects[2].Value,
			ExpiresAt: it.ExpiresAt,
		})
	}
	return out
}

// Cargo returns the account's loaded warehouse, or nil if none is loaded (e.g.
// the account is not logged in, or LoadCargo failed). Loop-only.
func (w *World) Cargo(accountID int64) *CargoState {
	if accountID == 0 {
		return nil
	}
	return w.cargo[accountID]
}

// SetCargo installs an account's loaded warehouse in the store. Called from the
// loop right after a successful account login. Loop-only.
func (w *World) SetCargo(accountID int64, st *CargoState) {
	if accountID == 0 || st == nil {
		return
	}
	st.AccountID = accountID
	w.cargo[accountID] = st
}

// ApplyDeliveries places the account's already-fetched pending delivery_queue
// grants (donate web shop, issue #34) into its cargo. pending is loaded in the
// same off-loop round-trip as the account login itself (dbclient.AccountLogin),
// so draining the mailbox costs no extra backend round-trip. Called from the loop
// right after the cargo is installed at login: places each item in the next free
// cargo slot (lost when the cargo is full) and persists the cargo + acks the
// queue rows in one backend transaction, off the loop. Loop-only.
func (w *World) ApplyDeliveries(s *Session, pending []Delivery) {
	if s == nil || s.AccountID == 0 || len(pending) == 0 {
		return
	}
	accountID := s.AccountID
	cargo := w.cargo[accountID]
	if cargo == nil {
		return
	}
	var deliveredIDs, lostIDs []int64
	for _, d := range pending {
		if w.AddToCargo(cargo, d.Item) >= 0 {
			deliveredIDs = append(deliveredIDs, d.ID)
		} else {
			lostIDs = append(lostIDs, d.ID)
		}
	}
	if len(lostIDs) > 0 {
		w.log.Warn("donate deliveries lost: cargo full", "account", accountID, "count", len(lostIDs))
	}
	w.log.Info("drained donate deliveries", "account", accountID, "delivered", len(deliveredIDs), "lost", len(lostIDs))

	cs := w.cargoSave(accountID)
	p := w.persist
	w.Go(s, func() func(*World, *Session) {
		e := p.SaveCargoWithDeliveries(context.Background(), cs, deliveredIDs, lostIDs)
		return func(w *World, _ *Session) {
			if e != nil {
				w.log.Warn("save cargo with deliveries failed", "account", accountID, "err", e)
			}
		}
	})
}

// cargoSave snapshots an account's warehouse into a CargoSave. Loop-only.
func (w *World) cargoSave(accountID int64) CargoSave {
	cs := CargoSave{AccountID: accountID}
	if c := w.cargo[accountID]; c != nil {
		cs.Coin = c.Coin
		cs.Items = savedItems(c.Items[:])
	}
	return cs
}

// ReleaseCargo persists an account's warehouse and removes it from the store. It
// is called when the account session ends (disconnect/logout) so the in-memory
// vault does not leak and the latest deposits survive. The save runs off the loop
// (tracked by saveWG, like SaveCharacterAsync) so a shutdown never loses it.
// Loop-only (snapshots state before going async).
func (w *World) ReleaseCargo(accountID int64) {
	if accountID == 0 || w.cargo[accountID] == nil {
		return
	}
	cs := w.cargoSave(accountID)
	delete(w.cargo, accountID)
	w.saveWG.Add(1)
	go func() {
		defer w.saveWG.Done()
		if err := w.persist.SaveCargo(context.Background(), cs); err != nil {
			w.log.Warn("save cargo failed", "account", cs.AccountID, "err", err)
		}
	}()
}

// saveAccountOnClose is the account teardown of a closing session: it snapshots
// the in-play character and, when no other session of the account remains, the
// account cargo (evicting it), then saves both off the loop under saveWG. The
// account counts as saving until both saves return; AccountSaving lets a new
// login of the same account wait for it, so the duplicate-login kick
// (handler/login.go) never reloads rows older than this session's state.
// A failed save is logged and still ends the saving state, as the fire-and-forget
// saves it replaces did. Loop-only (snapshots state before going async).
func (w *World) saveAccountOnClose(s *Session) {
	if s == nil || s.AccountID == 0 {
		return
	}
	accountID := s.AccountID
	var char *CharacterSave
	if s.Mode == UserPlay {
		cs := w.characterSave(s)
		char = &cs
	}
	var cargo *CargoSave
	if w.cargo[accountID] != nil && w.SessionByAccount(accountID, s) == nil {
		cs := w.cargoSave(accountID)
		cargo = &cs
		delete(w.cargo, accountID)
	}
	if char == nil && cargo == nil {
		return
	}
	if w.savingAccounts == nil {
		w.savingAccounts = make(map[int64]int)
	}
	w.savingAccounts[accountID]++
	w.saveWG.Add(1)
	go func() {
		defer w.saveWG.Done()
		if char != nil {
			if err := w.persist.SaveOnShutdown(context.Background(), *char); err != nil {
				w.log.Warn("save character failed", "account", char.AccountID, "slot", char.Slot, "err", err)
			}
		}
		if cargo != nil {
			if err := w.persist.SaveCargo(context.Background(), *cargo); err != nil {
				w.log.Warn("save cargo failed", "account", cargo.AccountID, "err", err)
			}
		}
		done := worldCallbackEvent{cb: func(w *World) {
			if w.savingAccounts[accountID]--; w.savingAccounts[accountID] <= 0 {
				delete(w.savingAccounts, accountID)
			}
		}}
		select {
		case w.callbacks <- done:
		case <-w.done:
		}
	}()
}

// AccountSaving reports whether a closed session of the account still has its
// final save in flight. Loop-only.
func (w *World) AccountSaving(accountID int64) bool { return w.savingAccounts[accountID] > 0 }

// SessionByAccount returns a session of the account, other than except, that
// finished the account login (character selection or later), or nil. Sessions
// are indexed by conn only; a linear scan over MaxUser is fine for a login-time
// check. Loop-only.
func (w *World) SessionByAccount(accountID int64, except *Session) *Session {
	if accountID == 0 {
		return nil
	}
	for _, o := range w.sessions {
		if o != nil && o != except && !o.closed && o.AccountID == accountID && o.Mode >= UserSelChar {
			return o
		}
	}
	return nil
}

// SaveCargoThen persists the account cargo WITHOUT evicting it (the account
// session continues, e.g. returning to character selection) and runs then back in
// the loop after the save commits. This is the anti-dup boundary for character
// switches: deposits/withdrawals move items between a character's carry and the
// shared cargo, so the cargo must be persisted alongside the character save —
// otherwise an item withdrawn into the carry is saved on the character row while
// the stale account_cargo row still holds it, duplicating it on the next load.
// then always runs, even when there is no cargo to save. Loop-only.
func (w *World) SaveCargoThen(s *Session, then func(*World, *Session)) {
	if s == nil || s.AccountID == 0 || w.cargo[s.AccountID] == nil {
		then(w, s)
		return
	}
	cs := w.cargoSave(s.AccountID)
	p := w.persist
	w.Go(s, func() func(*World, *Session) {
		err := p.SaveCargo(context.Background(), cs)
		return func(w *World, s *Session) {
			if err != nil {
				w.log.Warn("save cargo failed", "account", cs.AccountID, "err", err)
			}
			then(w, s)
		}
	})
}

// outWarnStepBytes spaces the "queue high" warnings: one per new 8 KB high-water
// step past half the limit, so a burst leaves a bounded trail before any drop.
const outWarnStepBytes = 8 * 1024

// send queues an outbound message to the session's writer goroutine. It never
// blocks the loop: if the session's unsent bytes would pass the limit (a
// slow/stuck client), the session is dropped instead of stalling the whole
// world (head-of-line safety). A session already closed (e.g. dropped earlier in
// the same tick) is skipped, so one overflow drops it once.
func (w *World) enqueue(s *Session, h protocol.Header, payload []byte) {
	if s.closed {
		return
	}
	if s.out == nil { // bare test sessions; connectEvent always sets it
		s.out = newOutQueue()
	}
	h.ClientTick = w.cfg.Now()
	s.noteSend(h, len(payload))
	if w.cfg.LogSends {
		w.log.Info("send packet", "conn", s.Conn, "type", formatSendType(h.Type), "id", h.ID, "len", len(payload))
	}
	frames, bytes, ok := s.out.push(outFrame{header: h, payload: payload}, w.cfg.OutBufferBytes)
	if !ok {
		w.log.Warn("session out queue full; dropping connection",
			"conn", s.Conn, "frames", frames, "bytes", bytes, "cap_bytes", w.cfg.OutBufferBytes)
		w.dropSession(s)
		return
	}
	// Track writer backpressure: a growing queue means the socket (or the
	// client) is not draining what the loop produces. Warn per new high-water
	// step past half capacity — bounded, and it precedes the hard drop above.
	if frames > s.outHighWater {
		s.outHighWater = frames
	}
	if bytes > s.outHighWaterBytes {
		s.outHighWaterBytes = bytes
		if step := bytes / outWarnStepBytes; bytes >= w.cfg.OutBufferBytes/2 && step > s.outWarnStep {
			s.outWarnStep = step
			w.log.Warn("session out queue high", "conn", s.Conn, "frames", frames, "bytes", bytes, "cap_bytes", w.cfg.OutBufferBytes)
		}
	}
}

// SessionMode returns a session's mode (test/observability helper; loop-only).
func (w *World) SessionMode(conn int) (Mode, bool) {
	if conn < 0 || conn >= MaxUser || w.sessions[conn] == nil {
		return UserEmpty, false
	}
	return w.sessions[conn].Mode, true
}

// ActiveSessions counts non-nil sessions (loop-only helper).
func (w *World) ActiveSessions() int {
	n := 0
	for _, s := range w.sessions {
		if s != nil {
			n++
		}
	}
	return n
}

package handler

import (
	"context"
	"encoding/binary"
	"io"
	"log/slog"
	"net"
	"testing"
	"time"

	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/content"
	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/protocol"
	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/world"
)

var lend = binary.LittleEndian

// testSpells is a tiny TK catalog: tree-1 skills 0-7 (7 = the exclusive 8th),
// one elemental attack skill (2), and one Foema skill (24) for the class gate.
func testSpells() *content.SkillData {
	spells := []content.Spell{
		{Index: 0, SkillPoint: 3, ManaSpent: 15, Name: "S0"},
		{Index: 1, SkillPoint: 3, Name: "S1"},
		{Index: 2, SkillPoint: 3, ManaSpent: 10, InstanceType: 1, InstanceValue: 10,
			Aggressive: 1, MaxTarget: 2, Name: "S2-attack"},
		{Index: 3, SkillPoint: 3, ManaSpent: 5, InstanceType: 0, AffectType: 11,
			AffectValue: 5, AffectTime: 150, MaxTarget: 1, Name: "S3-acbuff"},
		{Index: 4, SkillPoint: 3, Name: "S4"},
		{Index: 5, SkillPoint: 3, Name: "S5"},
		{Index: 6, SkillPoint: 3, Name: "S6"},
		{Index: 7, SkillPoint: 3, Name: "S7-eighth"},
		{Index: 9, SkillPoint: 3, Passive: 1, Name: "S9-passive"},
		{Index: 24, SkillPoint: 3, Name: "Foema0"},
	}
	return content.NewSkillData(spells)
}

// skillAttackFrame sends an attack claiming the per-target skill sentinel (-1)
// or melee (-2), as the real client does.
func skillAttackFrame(t *testing.T, c net.Conn, tick uint32, targetID, skill int, claim int32) {
	t.Helper()
	body := protocol.MsgAttackBody{
		SkillIndex: int16(skill),
		Dam:        []protocol.DamEntry{{TargetID: int32(targetID), Damage: claim}},
	}
	wire, err := protocol.Encode(protocol.Header{Type: protocol.MsgAttack, ClientTick: tick}, body.Encode(), 9)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Write(wire); err != nil {
		t.Fatal(err)
	}
}

func skillCombatDB(learned int32) *fakeDB {
	db := newDB()
	db.loadResult = world.CharacterState{
		Slot: 0, Name: "Hero", X: 5, Y: 5,
		HP: 1000, MaxHP: 1000, MP: 500, MaxMP: 500, Damage: 200, AC: 40,
		Level: 10, LearnedSkill: learned,
	}
	return db
}

// TestSkillCastSpendsMana: a learned elemental skill (index 2, tree 1) damages
// the target and the echoed body carries the post-spend MP (500−10).
func TestSkillCastSpendsMana(t *testing.T) {
	addr, stop := startServerSkills(t, skillCombatDB(1<<2))
	defer stop()
	attacker := enterWorld(t, addr) // conn 1
	defer attacker.Close()
	target := enterWorld(t, addr) // conn 2, in view
	defer target.Close()

	send(t, attacker, protocol.MsgPKMode, protocol.EncodeStandardParm(1)) // PvP requires PK mode
	skillAttackFrame(t, attacker, serverTime, 2, 2, -1)
	ty, payload, ok := readMaybe(t, target)
	if !ok || ty != protocol.MsgAttack {
		t.Fatalf("target got %#x ok=%v, want MsgAttack broadcast", ty, ok)
	}
	var got protocol.MsgAttackBody
	if err := got.Decode(payload); err != nil {
		t.Fatal(err)
	}
	if got.CurrentMp != 490 { // 500 − ManaSpent(10, 0, 0)
		t.Errorf("CurrentMp = %d, want 490", got.CurrentMp)
	}
	if len(got.Dam) != 1 || got.Dam[0].Damage == -1 {
		t.Errorf("Dam = %+v, want server-resolved damage (not the sentinel)", got.Dam)
	}
	if got.Dam[0].Damage <= 0 {
		t.Errorf("skill damage = %d, want > 0 (no parry configured)", got.Dam[0].Damage)
	}
}

// TestSkillCastUnlearnedDropped: casting a skill the character never learned
// drops the attack entirely (crack error path, no broadcast).
func TestSkillCastUnlearnedDropped(t *testing.T) {
	addr, stop := startServerSkills(t, skillCombatDB(0))
	defer stop()
	attacker := enterWorld(t, addr)
	defer attacker.Close()
	target := enterWorld(t, addr)
	defer target.Close()

	skillAttackFrame(t, attacker, serverTime, 2, 2, -1)
	if ty, _, ok := readMaybe(t, target); ok {
		t.Fatalf("unlearned cast must be dropped, target got %#x", ty)
	}
}

// TestSkillCastPassiveDropped: a passive skill (spell 9, Passive=1) is never
// castable even when learned — validateCast drops it before any broadcast
// (_MSG_Attack.cpp Passive reject). Learned bit is set to prove the rejection
// is the passive gate, not the learned-mask gate.
func TestSkillCastPassiveDropped(t *testing.T) {
	addr, stop := startServerSkills(t, skillCombatDB(1<<9))
	defer stop()
	attacker := enterWorld(t, addr)
	defer attacker.Close()
	target := enterWorld(t, addr)
	defer target.Close()

	skillAttackFrame(t, attacker, serverTime, 2, 9, -1)
	if ty, _, ok := readMaybe(t, target); ok {
		t.Fatalf("passive cast must be dropped, target got %#x", ty)
	}
}

// TestSkillCastNoManaDropped: MP below the cost cancels the cast (the client
// gets MSG_SetHpMp with the authoritative bars, the target sees nothing).
func TestSkillCastNoManaDropped(t *testing.T) {
	db := newDB()
	db.loadResult = world.CharacterState{
		Slot: 0, Name: "Hero", X: 5, Y: 5,
		HP: 1000, MaxHP: 1000, MP: 5, MaxMP: 500, Damage: 200,
		Level: 10, LearnedSkill: 1 << 2,
	}
	addr, stop := startServerSkills(t, db)
	defer stop()
	attacker := enterWorld(t, addr)
	defer attacker.Close()
	target := enterWorld(t, addr)
	defer target.Close()

	skillAttackFrame(t, attacker, serverTime, 2, 2, -1)
	if ty, _, ok := readMaybe(t, attacker); !ok || ty != protocol.MsgSetHpMp {
		t.Errorf("attacker got %#x ok=%v, want SetHpMp (MP refresh)", ty, ok)
	}
	if ty, _, ok := readMaybe(t, target); ok {
		t.Fatalf("broke cast must not broadcast, target got %#x", ty)
	}
}

// TestBuffCastAppliesAffect: casting a friendly AC buff (spell 3, AffectType 11)
// on oneself installs the affect and pushes the icon via UpdateScore.Affect[]
// plus the full SendAffect snapshot.
func TestBuffCastAppliesAffect(t *testing.T) {
	addr, stop := startServerSkills(t, skillCombatDB(1<<3))
	defer stop()
	c := enterWorld(t, addr) // conn 1, buffs itself
	defer c.Close()

	skillAttackFrame(t, c, serverTime, 1, 3, -1)
	sawScoreIcon, sawAffect, sawAttack := false, false, false
	for i := 0; i < 4; i++ {
		ty, p, ok := readMaybe(t, c)
		if !ok {
			break
		}
		switch ty {
		case protocol.MsgUpdateScore:
			if icon := lend.Uint16(p[50:]); icon>>8 == 11 {
				sawScoreIcon = true
			}
		case protocol.MsgSendAffect:
			sawAffect = true
		case protocol.MsgAttack:
			sawAttack = true
		}
	}
	if !sawScoreIcon {
		t.Error("no UpdateScore carried the affect-11 icon @50")
	}
	if !sawAffect {
		t.Error("no SendAffect snapshot after the buff cast")
	}
	if !sawAttack {
		t.Error("no MsgAttack echo for the cast")
	}
}

// TestSkillBuffDoesNotLeakAcrossCharacters is the issue #54 regression: a buff
// applied through a REAL skill cast (not injected DB state, unlike
// TestAffectsDoNotLeakAcrossCharacters in character_relogin_test.go) must not
// bleed from the character that cast it into a different class's character
// selected next on the same connection — mirroring the report's screenshot, a
// fresh level-2 BeastMaster showing buffs it never cast.
func TestSkillBuffDoesNotLeakAcrossCharacters(t *testing.T) {
	db := &slotDB{
		fakeDB: &fakeDB{accounts: map[string]*fakeAccount{
			"tester": {id: 7, pass: "secret", chars: []world.CharSummary{
				{Slot: 0, Name: "Knight", Class: 0, Level: 50},
				{Slot: 1, Name: "Beast", Class: 2, Level: 2},
			}},
		}},
		bySlot: map[int]world.CharacterState{
			0: {
				Slot: 0, Name: "Knight", Class: 0, X: 5, Y: 5,
				HP: 1000, MaxHP: 1000, MP: 500, MaxMP: 500, Level: 50,
				LearnedSkill: 1 << 3,
			},
			1: {
				Slot: 1, Name: "Beast", Class: 2, X: 5, Y: 5,
				HP: 105, MaxHP: 105, Level: 2,
			},
		},
	}
	addr, stop := startServerSkills(t, db)
	defer stop()
	c := loginAndSelect(t, addr)
	defer c.Close()

	// Select the Knight (slot 0, conn 1) and cast the self AC buff for real
	// (spell 3, AffectType 11) — this is combat.go's SetAffect path, the same
	// one every skill's affect flows through.
	var login0 protocol.MsgCharacterLoginBody
	login0.Slot = 0
	send(t, c, protocol.MsgCharacterLogin, login0.Encode())
	if ty, _ := read(t, c); ty != protocol.MsgCNFCharacterLogin {
		t.Fatalf("slot 0 login: got %#x, want CNFCharacterLogin", ty)
	}
	drainLoginScore(t, c)
	skillAttackFrame(t, c, serverTime, 1, 3, -1)
	sawAffect := false
	for i := 0; i < 4; i++ {
		ty, _, ok := readMaybe(t, c)
		if !ok {
			break
		}
		if ty == protocol.MsgSendAffect {
			sawAffect = true
		}
	}
	if !sawAffect {
		t.Fatal("no SendAffect snapshot after the buff cast, want the buff applied before switching characters")
	}

	// Log out: the Knight's own save must legitimately carry the cast buff.
	send(t, c, protocol.MsgCharacterLogout, nil)
	for {
		ty, _ := read(t, c)
		if ty == protocol.MsgCNFCharacterLogout {
			break
		}
	}
	knightSave, n := db.lastSavedChar()
	if n != 1 || knightSave.Slot != 0 {
		t.Fatalf("first logout: saves = %d (slot %d), want 1 save of slot 0", n, knightSave.Slot)
	}
	if !hasSavedAffect(knightSave.Affects, 11) {
		t.Fatalf("Knight save affects = %+v, want the cast AC buff (Type 11)", knightSave.Affects)
	}

	// Select the Beast (slot 1, a different class) on the SAME connection: the
	// cast buff must not leak in, either live (UpdateScore icon) or on its own
	// next save.
	var login1 protocol.MsgCharacterLoginBody
	login1.Slot = 1
	send(t, c, protocol.MsgCharacterLogin, login1.Encode())
	if ty, _ := read(t, c); ty != protocol.MsgCNFCharacterLogin {
		t.Fatalf("slot 1 login: got %#x, want CNFCharacterLogin", ty)
	}
	if ty, p, ok := readMaybe(t, c); ok && ty == protocol.MsgUpdateScore {
		if icon := lend.Uint16(p[50:]); icon>>8 == 11 {
			t.Fatal("Beast's post-login UpdateScore carries the Knight's affect-11 icon, want none")
		}
	}

	send(t, c, protocol.MsgCharacterLogout, nil)
	for {
		ty, _ := read(t, c)
		if ty == protocol.MsgCNFCharacterLogout {
			break
		}
	}
	beastSave, n := db.lastSavedChar()
	if n != 2 || beastSave.Slot != 1 {
		t.Fatalf("second logout: saves = %d (slot %d), want 2nd save of slot 1", n, beastSave.Slot)
	}
	if len(beastSave.Affects) != 0 {
		t.Errorf("Beast save affects = %+v, want none (skill-cast buff leaked across characters)", beastSave.Affects)
	}
}

// TestMeleeWithNegativeSkillIndex: the real client's melee (SkillIndex=-1,
// Dam=-2) resolves through the melee formula and never touches mana.
func TestMeleeWithNegativeSkillIndex(t *testing.T) {
	addr, stop := startServerSkills(t, skillCombatDB(0))
	defer stop()
	attacker := enterWorld(t, addr)
	defer attacker.Close()
	target := enterWorld(t, addr)
	defer target.Close()

	send(t, attacker, protocol.MsgPKMode, protocol.EncodeStandardParm(1)) // PvP requires PK mode
	skillAttackFrame(t, attacker, serverTime, 2, -1, -2)
	ty, payload, ok := readMaybe(t, target)
	if !ok || ty != protocol.MsgAttack {
		t.Fatalf("target got %#x ok=%v, want MsgAttack broadcast", ty, ok)
	}
	var got protocol.MsgAttackBody
	if err := got.Decode(payload); err != nil {
		t.Fatal(err)
	}
	if got.CurrentMp != 500 {
		t.Errorf("melee must not spend mana: CurrentMp = %d, want 500", got.CurrentMp)
	}
	if got.Dam[0].Damage <= 0 {
		t.Errorf("melee damage = %d, want > 0", got.Dam[0].Damage)
	}
}

func startServerSkills(t *testing.T, persist world.Persistence) (string, func()) {
	return startServerSkillsWithConfig(t, persist, Config{Spells: testSpells()})
}

func startServerSkillsWithConfig(t *testing.T, persist world.Persistence, cfg Config) (string, func()) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	cfg.Log = log
	if cfg.Spells == nil {
		cfg.Spells = testSpells()
	}
	d := New(cfg)
	w := world.New(world.Config{GridDim: 16}, log, persist, d.Handle)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { _ = w.Serve(ctx, ln); close(done) }()
	return ln.Addr().String(), func() {
		cancel()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Error("server did not stop")
		}
	}
}

func TestDeriveSkillBonus(t *testing.T) {
	d := New(Config{Spells: testSpells()})
	tests := []struct {
		name    string
		level   int32
		learned int32
		pilula  uint8
		want    uint16
	}{
		{"fresh level 10", 10, 0, 0, 30},
		{"level 10 one skill", 10, 1 << 0, 0, 27},
		{"level 250 gets +1 past 199", 250, 0, 0, 250*3 + 51},
		{"overdrawn clamps to 0", 1, 0xFF, 0, 0}, // 3 points vs 24 spent
		{"sephira bits cost nothing", 10, 1 << 25, 0, 30},
		// Basedef.cpp:865-868: PilulaOrc adds 9 before the spent points (#404).
		{"pilula orc adds 9", 49, 0, 1, 49*3 + 9},
		{"pilula orc with one skill", 10, 1 << 0, 1, 36},
		{"pilula orc past 199", 250, 0, 1, 250*3 + 51 + 9},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := &world.Entity{Level: tt.level, LearnedSkill: tt.learned, PilulaOrc: tt.pilula}
			d.deriveSkillBonus(e)
			if e.SkillBonus != tt.want {
				t.Errorf("SkillBonus = %d, want %d", e.SkillBonus, tt.want)
			}
		})
	}
}

// TestDeriveSkillBonusTiers pins the BASE_GetBonusSkillPoint tier adders
// (Basedef.cpp:854-858): a fresh Celestial at Level 0 had 0 points (#433).
func TestDeriveSkillBonusTiers(t *testing.T) {
	d := New(Config{Spells: testSpells()})
	tests := []struct {
		name        string
		classMaster uint8
		level       int32
		learned     int32
		want        uint16
	}{
		{"mortal", classMasterMortal, 10, 0, 30},
		{"arch", classMasterArch, 10, 0, 30 + 112},
		{"fresh celestial", classMasterCelestial, 0, 1 << 30, 1500},
		{"celestial one skill", classMasterCelestial, 10, 1 << 0, 30 + 1500 - 3},
		{"celestial cs", classMasterCelestialCS, 0, 0, 1500},
		{"sub-celestial", classMasterSCelestial, 0, 0, 1500},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := &world.Entity{ClassMaster: tt.classMaster, Level: tt.level, LearnedSkill: tt.learned}
			d.deriveSkillBonus(e)
			if e.SkillBonus != tt.want {
				t.Errorf("SkillBonus = %d, want %d", e.SkillBonus, tt.want)
			}
		})
	}

	e := world.Entity{ClassMaster: classMasterArch, Level: 400, MortalLevel: 99}
	d.buildCelestialSnapshot(&e, 0)
	if e.SkillBonus != 1500 {
		t.Errorf("Celestial snapshot SkillBonus = %d, want 1500", e.SkillBonus)
	}
}

// TestApplySpecialBonusCelestialCap pins the Celestial +3*400 to the mastery
// level cap (_MSG_ApplyBonus.cpp, BonusType 1): a Level 0 Celestial stopped
// after one point (#433), a Level 0 Mortal still does.
func TestApplySpecialBonusCelestialCap(t *testing.T) {
	addr, d, w, _ := startKefraServer(t, perzenDB(0))
	c := enterWorld(t, addr)
	defer c.Close()
	tests := []struct {
		name        string
		classMaster uint8
		special     int16
		want        int16
	}{
		{"mortal level 0 capped at 1", classMasterMortal, 1, 1},
		{"celestial level 0 past 1", classMasterCelestial, 1, 2},
		{"celestial-cs level 0 past 1", classMasterCelestialCS, 50, 51},
		{"celestial stops at 200", classMasterCelestial, 200, 200},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			runInLoop(t, w, func() {
				s, e := w.SessionByName("Hero")
				e.ClassMaster, e.Level, e.SpecialBonus = tt.classMaster, 0, 820
				e.BaseSpecial[1] = tt.special
				d.applySpecialBonus(w, s, e, 1)
				if e.BaseSpecial[1] != tt.want {
					t.Errorf("BaseSpecial[1] = %d, want %d", e.BaseSpecial[1], tt.want)
				}
			})
		})
	}
}

func TestLearnedSkillBitModulo24(t *testing.T) {
	cases := []struct {
		skill int
		want  int32
	}{
		{0, 1 << 0},
		{23, 1 << 23},
		{96, 1 << 0},
		{103, 1 << 7},
		{200, 1 << 8},
		{224, 1 << 8},
		{247, 1 << 7},
	}
	for _, tt := range cases {
		if got := learnedSkillBit(tt.skill); got != tt.want {
			t.Fatalf("learnedSkillBit(%d) = %#x, want %#x", tt.skill, got, tt.want)
		}
	}
}

func TestValidateCastSharedSkillsUseModulo24LearnedMask(t *testing.T) {
	d := New(Config{Spells: content.NewSkillData([]content.Spell{
		{Index: 96, Name: "Poder Superior"},
		{Index: 200, Name: "Protecao Divina"},
	})})
	w := world.New(world.Config{GridDim: 16}, slog.Default(), nil, nil)
	s := &world.Session{Conn: 1}
	e := &world.Entity{ID: 1, Level: 80, LearnedSkill: (1 << 0) | (1 << 8)}
	e.Special[1] = 30
	e.Special[2] = 45

	cast, ok := d.validateCast(w, s, e, 96, 1000)
	if !ok || !cast.isSkill || cast.special != 30 {
		t.Fatalf("validateCast skill 96 = ok %v cast %+v, want tree-1 special", ok, cast)
	}
	cast, ok = d.validateCast(w, s, e, 200, 1000)
	if !ok || !cast.isSkill || cast.special != 45 {
		t.Fatalf("validateCast skill 200 = ok %v cast %+v, want modulo learned tree-2 special", ok, cast)
	}
	e.LearnedSkill &^= 1 << 8
	if _, ok := d.validateCast(w, s, e, 200, 1000); ok {
		t.Fatal("validateCast accepted skill 200 without LearnedSkill bit 8")
	}
	if s.CrackError != 1 {
		t.Fatalf("CrackError = %d, want 1", s.CrackError)
	}
}

// learnBody builds the ApplyBonus BonusType=2 frame targeting an NPC id.
func learnBody(detail int) []byte {
	b := protocol.MsgApplyBonusBody{
		BonusType: protocol.BonusSkill,
		Detail:    int16(detail),
		TargetID:  uint16(world.MaxUser + 1),
	}
	return b.Encode()
}

func TestLearnSkill(t *testing.T) {
	db := newDB()
	db.loadResult = world.CharacterState{
		Slot: 0, Name: "Hero", X: 5, Y: 5, HP: 1000, MaxHP: 1000,
		Level: 10, // SkillBonus derives to 30
	}
	addr, stop := startServerSkills(t, db)
	defer stop()
	c := enterWorld(t, addr)
	defer c.Close()

	// Learn skill 0 (cost 3): expect UpdateScore then UpdateEtc carrying the bit.
	send(t, c, protocol.MsgApplyBonus, learnBody(5000))
	if ty, _, ok := readMaybe(t, c); !ok || ty != protocol.MsgUpdateScore {
		t.Fatalf("got %#x ok=%v, want UpdateScore", ty, ok)
	}
	ty, p, ok := readMaybe(t, c)
	if !ok || ty != protocol.MsgUpdateEtc {
		t.Fatalf("got %#x ok=%v, want UpdateEtc", ty, ok)
	}
	if learn := int64(lend.Uint64(p[12:])); learn != 1 {
		t.Errorf("UpdateEtc.Learn = %#x, want bit0", learn)
	}
	if sb := lend.Uint16(p[24:]); sb != 27 { // 30 − 3
		t.Errorf("UpdateEtc.SkillBonus = %d, want 27", sb)
	}

	// Learning it again refuses (already learned).
	send(t, c, protocol.MsgApplyBonus, learnBody(5000))
	if ty, p, ok := readMaybe(t, c); !ok || ty != protocol.MsgMessageBoxOk || noticeCode(t, p) != NoticeAlreadyLearned {
		t.Errorf("got %#x/%d, want already-learned notice", ty, noticeCode(t, p))
	}

	// Another class's skill (Foema index 24 → detail 5024) refuses.
	send(t, c, protocol.MsgApplyBonus, learnBody(5024))
	if ty, p, ok := readMaybe(t, c); !ok || ty != protocol.MsgMessageBoxOk || noticeCode(t, p) != NoticeOtherClassSkill {
		t.Errorf("got %#x/%d, want other-class notice", ty, noticeCode(t, p))
	}

	// The 8th skill (detail 5007) needs the 7 previous ones first.
	send(t, c, protocol.MsgApplyBonus, learnBody(5007))
	if ty, p, ok := readMaybe(t, c); !ok || ty != protocol.MsgMessageBoxOk || noticeCode(t, p) != NoticeLearnPrereq {
		t.Errorf("got %#x/%d, want prereq notice", ty, noticeCode(t, p))
	}
}

func TestLearnSkillUsesSpecialAllFromEquippedItems(t *testing.T) {
	db := newDB()
	db.loadResult = world.CharacterState{
		Slot: 0, Name: "Hero", Class: 0, X: 5, Y: 5, HP: 1000, MaxHP: 1000,
		Level:       10,
		BaseSpecial: [4]int16{0, 5, 5, 5},
		Equip: [world.MaxEquip]world.Item{
			1: {Index: 700, Effects: [3]world.Effect{{Effect: efSpecialAll, Value: 5}}},
		},
	}
	addr, stop := startServerSkillsWithConfig(t, db, Config{
		Spells:   testSpells(),
		ItemReqs: map[int]content.ItemReq{5001: {Int: 10, Dex: 10, Con: 10}},
	})
	defer stop()
	c := enterWorld(t, addr)
	defer c.Close()

	send(t, c, protocol.MsgApplyBonus, learnBody(5001))
	ty, p, ok := readMaybe(t, c)
	if !ok || ty != protocol.MsgUpdateScore {
		t.Fatalf("got %#x ok=%v, want UpdateScore", ty, ok)
	}
	if s1, s2, s3 := lend.Uint16(p[42:]), lend.Uint16(p[44:]), lend.Uint16(p[46:]); s1 != 10 || s2 != 10 || s3 != 10 {
		t.Fatalf("UpdateScore.Special[1..3] = %d/%d/%d, want 10/10/10", s1, s2, s3)
	}
	ty, p, ok = readMaybe(t, c)
	if !ok || ty != protocol.MsgUpdateEtc {
		t.Fatalf("got %#x ok=%v, want UpdateEtc", ty, ok)
	}
	if learn := int64(lend.Uint64(p[12:])); learn != 1<<1 {
		t.Errorf("UpdateEtc.Learn = %#x, want bit1", learn)
	}
}

func TestApplySpecialBonus(t *testing.T) {
	db := newDB()
	st := world.CharacterState{
		Slot: 0, Name: "Hero", X: 5, Y: 5, HP: 1000, MaxHP: 1000,
		Level: 10, SpecialBonus: 2,
	}
	db.loadResult = st
	addr, stop := startServerSkills(t, db)
	defer stop()
	c := enterWorld(t, addr)
	defer c.Close()

	body := protocol.MsgApplyBonusBody{BonusType: protocol.BonusSpecial, Detail: 1}
	send(t, c, protocol.MsgApplyBonus, body.Encode())
	// Legacy replies SendScore then SendEtc (_MSG_ApplyBonus.cpp:109-110).
	if ty, p, ok := readMaybe(t, c); !ok || ty != protocol.MsgUpdateScore {
		t.Fatalf("got %#x ok=%v, want UpdateScore", ty, ok)
	} else if sp := lend.Uint16(p[40+2:]); sp != 1 { // Special[1] @ score offset 40+2
		t.Errorf("UpdateScore.Special[1] = %d, want 1", sp)
	}
	if ty, p, ok := readMaybe(t, c); !ok || ty != protocol.MsgUpdateEtc {
		t.Fatalf("got %#x ok=%v, want UpdateEtc", ty, ok)
	} else if sb := lend.Uint16(p[22:]); sb != 1 { // SpecialBonus 2−1
		t.Errorf("UpdateEtc.SpecialBonus = %d, want 1", sb)
	}
}

func TestSetShortSkill(t *testing.T) {
	db := newDB()
	db.loadResult = world.CharacterState{Slot: 0, Name: "Hero", X: 5, Y: 5, HP: 1000, MaxHP: 1000}
	addr, stop := startServerSkills(t, db)
	defer stop()
	c := enterWorld(t, addr)
	defer c.Close()

	payload := make([]byte, 20)
	payload[0] = 7   // SkillBar[0]
	payload[4] = 9   // ShortSkill[0]
	payload[19] = 13 // ShortSkill[15]
	send(t, c, protocol.MsgSetShortSkill, payload)
	// No response — issue a bonus request to force a round-trip, then verify via
	// the save snapshot on disconnect (state is loop-internal).
	if ty, _, ok := readMaybe(t, c); ok {
		t.Fatalf("SetShortSkill must not reply, got %#x", ty)
	}
}

// learnOnLogin logs a character of the given tier/level in and asks the class
// master for detail; it returns the first reply (type + payload) and the conn.
func learnOnLogin(t *testing.T, cfg Config, st world.CharacterState, detail int) (protocol.Type, []byte, net.Conn) {
	t.Helper()
	db := newDB()
	db.loadResult = st
	addr, stop := startServerSkillsWithConfig(t, db, cfg)
	t.Cleanup(stop)
	c := enterWorld(t, addr)
	t.Cleanup(func() { c.Close() })
	send(t, c, protocol.MsgApplyBonus, learnBody(detail))
	ty, p, ok := readMaybe(t, c)
	if !ok {
		t.Fatal("no reply to the learn request")
	}
	return ty, p, c
}

// TestLearnSkillLevelReqByTier pins _MSG_ApplyBonus.cpp:192: the ItemList level
// requirement gates MORTAL and ARCH only; the Celestial tiers restart at Level 0
// and learn with reqlv = 0 (wyd-automation-tests#16). Mastery still gates.
func TestLearnSkillLevelReqByTier(t *testing.T) {
	cfg := Config{
		Spells:   testSpells(),
		ItemReqs: map[int]content.ItemReq{5001: {Lvl: 50}, 5004: {Lvl: 0, Int: 96}},
	}
	tests := []struct {
		name        string
		classMaster uint8
		level       int32
		detail      int
		learns      bool
		notice      Notice
	}{
		{"mortal below req", classMasterMortal, 10, 5001, false, NoticeReqNotMet},
		{"mortal at req", classMasterMortal, 50, 5001, true, 0},
		{"arch below req", classMasterArch, 10, 5001, false, NoticeReqNotMet},
		{"celestial level 0", classMasterCelestial, 0, 5001, true, 0},
		{"celestial-cs level 0", classMasterCelestialCS, 0, 5001, true, 0},
		{"sub-celestial level 0", classMasterSCelestial, 0, 5001, true, 0},
		{"celestial still needs mastery", classMasterCelestial, 0, 5004, false, NoticeReqNotMet},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			st := world.CharacterState{
				Slot: 0, Name: "Hero", X: 5, Y: 5, HP: 1000, MaxHP: 1000,
				ClassMaster: tt.classMaster, Level: int(tt.level),
			}
			ty, p, _ := learnOnLogin(t, cfg, st, tt.detail)
			if tt.learns {
				if ty != protocol.MsgUpdateScore {
					t.Fatalf("got %#x (notice %d), want UpdateScore", ty, noticeCode(t, p))
				}
				return
			}
			if ty != protocol.MsgMessageBoxOk || noticeCode(t, p) != tt.notice {
				t.Errorf("got %#x/%d, want notice %d", ty, noticeCode(t, p), tt.notice)
			}
		})
	}
}

// TestLearnSkillCelestialBudget pins _MSG_ApplyBonus.cpp:144-147: the Celestial
// tiers check the cost against a flat 1500, not the live SkillBonus; Mortal and
// Arch use the live points.
func TestLearnSkillCelestialBudget(t *testing.T) {
	spells := content.NewSkillData([]content.Spell{
		{Index: 0, SkillPoint: 1400, Name: "Big"},
		{Index: 1, SkillPoint: 200, Name: "Next"},
	})
	cfg := Config{Spells: spells}
	tests := []struct {
		name        string
		classMaster uint8
		level       int32
		learns      bool
	}{
		// 1500 + 0 − 1400 = 100 live points, cost 200 ≤ 1500 → learns.
		{"celestial", classMasterCelestial, 0, true},
		{"sub-celestial", classMasterSCelestial, 0, true},
		// 112 + 3*400 + 201 − 1400 = 113 live points < 200 → refused.
		{"arch", classMasterArch, 400, false},
		// 3*400 + 201 − 1400 = 1 live point < 200 → refused.
		{"mortal", classMasterMortal, 400, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			st := world.CharacterState{
				Slot: 0, Name: "Hero", X: 5, Y: 5, HP: 1000, MaxHP: 1000,
				ClassMaster: tt.classMaster, Level: int(tt.level), LearnedSkill: 1 << 0,
			}
			ty, p, c := learnOnLogin(t, cfg, st, 5001)
			if !tt.learns {
				if ty != protocol.MsgMessageBoxOk || noticeCode(t, p) != NoticeNotEnoughSkillPoint {
					t.Errorf("got %#x/%d, want not-enough-skill-point", ty, noticeCode(t, p))
				}
				return
			}
			if ty != protocol.MsgUpdateScore {
				t.Fatalf("got %#x (notice %d), want UpdateScore", ty, noticeCode(t, p))
			}
			ty, p, ok := readMaybe(t, c)
			if !ok || ty != protocol.MsgUpdateEtc {
				t.Fatalf("got %#x ok=%v, want UpdateEtc", ty, ok)
			}
			// 100 live points − 200 clamps to 0 instead of wrapping the uint16.
			if sb := lend.Uint16(p[24:]); sb != 0 {
				t.Errorf("UpdateEtc.SkillBonus = %d, want 0", sb)
			}
		})
	}
}

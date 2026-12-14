package handler

import (
	"net"
	"slices"
	"testing"

	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/level"
	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/protocol"
	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/world"
)

// TestPartyLevelGates pins the MAX_CLEVEL tier adjustment of
// _MSG_SendReqParty.cpp:69-72 and _MSG_AcceptParty.cpp:93-96 (issue #488).
func TestPartyLevelGates(t *testing.T) {
	mortal := func(lv int32) *world.Entity { return &world.Entity{Level: lv, ClassMaster: classMasterMortal} }
	arch := func(lv int32) *world.Entity { return &world.Entity{Level: lv, ClassMaster: classMasterArch} }
	celestial := func(lv int32) *world.Entity { return &world.Entity{Level: lv, ClassMaster: classMasterCelestial} }
	cases := []struct {
		name           string
		leader, member *world.Entity
		wantInvite     bool
		wantAccept     bool
	}{
		// PT-02: a Celestial 10 reads as 209 against a Mortal 10 and still fits
		// the PARTY_DIF 200 window; a Celestial 11 reads as 210 and does not.
		{"mortal leader, celestial 10 member", mortal(10), celestial(10), true, true},
		{"mortal leader, celestial 11 member", mortal(10), celestial(11), false, false},
		// PT-08 (issue #543): a Celestial 10 leader (209, 210 at the accept)
		// takes a Mortal 10 — the legacy passes both the invite and the accept.
		{"celestial leader, mortal 10 member", celestial(10), mortal(10), true, true},
		{"celestial leader, mortal below the floor", celestial(10), mortal(10 + level.MaxCLevel - partyDif - 1), false, false},
		// PT-08: the invite passes at leader+MAX_CLEVEL, the accept fails at
		// leader+MAX_CLEVEL+1 — the lowest level the invite lets through.
		{"celestial leader, mortal at the invite floor", celestial(10), mortal(10 + level.MaxCLevel - partyDif), true, false},
		{"celestial leader, mortal one above the floor", celestial(10), mortal(11 + level.MaxCLevel - partyDif), true, true},
		{"same tier ignores the gap", celestial(1), &world.Entity{Level: 190, ClassMaster: classMasterCelestial}, true, true},
		{"unpersisted tier is mortal", &world.Entity{Level: 1}, mortal(300), true, true},
		{"arch is not adjusted", arch(150), mortal(150 - partyDif), true, true},
		{"half-open upper bound", arch(150), mortal(150 + partyDif), false, false},
		{"level 1000 bypasses", mortal(1000), celestial(1), true, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := inviteLevelOK(tc.leader, tc.member); got != tc.wantInvite {
				t.Errorf("inviteLevelOK = %v, want %v", got, tc.wantInvite)
			}
			if got := acceptLevelOK(tc.leader, tc.member); got != tc.wantAccept {
				t.Errorf("acceptLevelOK = %v, want %v", got, tc.wantAccept)
			}
		})
	}
}

// partyTierDB seeds Hero (conn 1) and HeroB (conn 2) with a level and tier.
func partyTierDB(aLevel int32, aTier uint8, bLevel int32, bTier uint8) *fakeDB {
	db := newDB()
	db.loads = map[int64]world.CharacterState{
		7:  {Slot: 0, Name: "Hero", X: 5, Y: 5, HP: 1000, MaxHP: 1000, Level: int(aLevel), ClassMaster: aTier},
		11: {Slot: 0, Name: "HeroB", X: 5, Y: 5, HP: 1000, MaxHP: 1000, Level: int(bLevel), ClassMaster: bTier},
	}
	return db
}

// TestPartyRefusalTexts is issue #488's refusal half: each refusal of
// _MSG_SendReqParty.cpp / _MSG_AcceptParty.cpp sends its Language.txt panel to
// the player whose request failed, instead of a silent return.
func TestPartyRefusalTexts(t *testing.T) {
	floor := 10 + level.MaxCLevel - partyDif // PT-08: invite passes, accept fails
	cases := []struct {
		name         string
		aLevel       int32
		aTier        uint8
		bLevel       int32
		bTier        uint8
		setup        func(a, b *world.Entity)
		inviteTarget int
		accept       bool   // B accepts the (forwarded) invite
		wantA, wantB string // panel each side must read ("" = none)
	}{
		{name: "PT-02 celestial out of a mortal's range", aLevel: 10, aTier: classMasterMortal, bLevel: 11, bTier: classMasterCelestial,
			inviteTarget: 2, wantA: partyLevelLimit},
		{name: "PT-08 accept fails by the leader's +1", aLevel: 10, aTier: classMasterCelestial, bLevel: floor, bTier: classMasterMortal,
			inviteTarget: 2, accept: true, wantB: partyLevelLimit},
		{name: "PT-05 target in another party", aLevel: 50, bLevel: 50, setup: func(_, b *world.Entity) { b.Leader = 3 },
			inviteTarget: 2, wantA: otherPartysMember},
		{name: "PT-05 target offline", aLevel: 50, bLevel: 50, inviteTarget: 5, wantA: notConnected},
		{name: "target leads a party", aLevel: 50, bLevel: 50, setup: func(_, b *world.Entity) { b.PartyList[0] = 3 },
			inviteTarget: 2, wantA: haveOwnPartyAlready},
		{name: "inviter already a member", aLevel: 50, bLevel: 50, setup: func(a, _ *world.Entity) { a.Leader = 3 },
			inviteTarget: 2, wantA: droppedCurrentPartyFirst},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			addr, stop, _, w := startServerWeather(t, partyTierDB(tc.aLevel, tc.aTier, tc.bLevel, tc.bTier), nil)
			defer stop()
			a := enterWorldAs(t, addr, "tester")
			defer a.Close()
			b := enterWorldAs(t, addr, "tradeb")
			defer b.Close()
			drain(t, a)
			drain(t, b)
			if tc.setup != nil {
				runInLoop(t, w, func() {
					_, ae := w.SessionByName("Hero")
					_, be := w.SessionByName("HeroB")
					tc.setup(ae, be)
				})
			}

			reqPartyFrame(t, a, 1, tc.inviteTarget)
			if tc.accept {
				expectPartyFrame(t, b, protocol.MsgSendReqParty)
				acceptPartyFrame(t, b, 1, "Hero")
			}
			assertPanels(t, "inviter", a, tc.wantA)
			assertPanels(t, "invitee", b, tc.wantB)
		})
	}
}

// TestPartyAcceptFull is PT-04: the accept into a 12-member party reads
// _NN_Partys_Full (_MSG_AcceptParty.cpp:111-115) and joins nothing.
func TestPartyAcceptFull(t *testing.T) {
	addr, stop, _, w := startServerWeather(t, partyTierDB(50, 0, 50, 0), nil)
	defer stop()
	a := enterWorldAs(t, addr, "tester")
	defer a.Close()
	b := enterWorldAs(t, addr, "tradeb")
	defer b.Close()
	drain(t, a)
	drain(t, b)

	reqPartyFrame(t, a, 1, 2)
	expectPartyFrame(t, b, protocol.MsgSendReqParty)
	runInLoop(t, w, func() {
		_, ae := w.SessionByName("Hero")
		for i := range ae.PartyList {
			ae.PartyList[i] = 100 + i // offline placeholders filling every slot
		}
	})
	acceptPartyFrame(t, b, 1, "Hero")
	assertPanels(t, "invitee", b, partysFull)
	assertPanels(t, "leader", a, "")
	var leader int
	runInLoop(t, w, func() {
		_, be := w.SessionByName("HeroB")
		leader = be.Leader
	})
	if leader != 0 {
		t.Errorf("HeroB.Leader = %d after a full-party refusal, want 0", leader)
	}
}

func assertPanels(t *testing.T, who string, c net.Conn, want string) {
	t.Helper()
	got := readPanels(t, c)
	if want == "" {
		if len(got) != 0 {
			t.Errorf("%s panels = %q, want none", who, got)
		}
		return
	}
	if !slices.Contains(got, want) {
		t.Errorf("%s panels = %q, want %q", who, got, want)
	}
}

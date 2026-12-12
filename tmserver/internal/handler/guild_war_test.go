package handler

import (
	"context"
	"encoding/binary"
	"io"
	"log/slog"
	"net"
	"testing"
	"time"

	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/protocol"
	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/world"
)

// Three leaders of distinct named guilds, all in view of each other: Alfa (21,
// account tester), Beta (22, tradeb) and Gama (23, tradec).
const (
	guildAlfa = 21
	guildBeta = 22
	guildGama = 23
)

func guildWarDB() *fakeDB {
	db := newDB()
	db.accounts["tradec"] = &fakeAccount{id: 12, pass: "secret", chars: []world.CharSummary{{Slot: 0, Name: "HeroC", Class: 1, Level: 50}}}
	cape := [world.MaxEquip]world.Item{reinoCapeSlot: {Index: 4006}}
	db.loads = map[int64]world.CharacterState{
		7:  {Slot: 0, Name: "Hero", X: 5, Y: 5, HP: 1000, MaxHP: 1000, GuildID: guildAlfa, GuildLevel: guildLeaderLevel, Equip: cape},
		11: {Slot: 0, Name: "HeroB", X: 5, Y: 5, HP: 1000, MaxHP: 1000, GuildID: guildBeta, GuildLevel: guildLeaderLevel, Equip: cape},
		12: {Slot: 0, Name: "HeroC", X: 5, Y: 5, HP: 1000, MaxHP: 1000, GuildID: guildGama, GuildLevel: guildLeaderLevel, Equip: cape},
	}
	db.guilds = []world.GuildRecord{{ID: guildAlfa, Name: "Alfa"}, {ID: guildBeta, Name: "Beta"}, {ID: guildGama, Name: "Gama"}}
	return db
}

// startGuildWarServer boots a world whose guild registry is loaded before it
// serves (ApplyGuildStateBoot, as main.go does), so notices carry the names.
func startGuildWarServer(t *testing.T, db *fakeDB) (string, func()) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	d := New(Config{Log: log})
	w := world.New(world.Config{GridDim: 16}, log, db, d.Handle)
	d.ApplyGuildStateBoot(w)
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

// guildFrames collects what a client got after an action: the panel texts and
// the SendWarInfo (war, clan, ally) triples, in order.
type guildFrames struct {
	panels   []string
	warInfos [][3]int32
}

func readGuildFrames(t *testing.T, c net.Conn) guildFrames {
	t.Helper()
	var out guildFrames
	for {
		h, p, ok := readMaybeHeader(t, c)
		if !ok {
			return out
		}
		switch h.Type {
		case protocol.MsgMessagePanel:
			out.panels = append(out.panels, cstr(p))
		case protocol.MsgSendWarInfo:
			out.warInfos = append(out.warInfos, [3]int32{
				int32(binary.LittleEndian.Uint32(p[0:4])),
				int32(binary.LittleEndian.Uint32(p[4:8])),
				int32(binary.LittleEndian.Uint32(p[8:12])),
			})
		default:
			t.Fatalf("unexpected frame %#x", h.Type)
		}
	}
}

func (g guildFrames) want(t *testing.T, who string, panels []string, warInfos [][3]int32) {
	t.Helper()
	if len(g.panels) != len(panels) || len(g.warInfos) != len(warInfos) {
		t.Fatalf("%s got panels %q warInfos %v, want %q %v", who, g.panels, g.warInfos, panels, warInfos)
	}
	for i := range panels {
		if g.panels[i] != panels[i] {
			t.Errorf("%s panel[%d] = %q, want %q", who, i, g.panels[i], panels[i])
		}
	}
	for i := range warInfos {
		if g.warInfos[i] != warInfos[i] {
			t.Errorf("%s warInfo[%d] = %v, want %v", who, i, g.warInfos[i], warInfos[i])
		}
	}
}

func sendRelation(t *testing.T, c net.Conn, ty protocol.Type, guild, target int32) {
	t.Helper()
	var b [8]byte
	binary.LittleEndian.PutUint32(b[0:4], uint32(guild))
	binary.LittleEndian.PutUint32(b[4:8], uint32(target))
	send(t, c, ty, b[:])
}

func enterGuildLeaders(t *testing.T, addr string) (a, b, c net.Conn) {
	t.Helper()
	a = enterWorldAs(t, addr, "tester")
	b = enterWorldAs(t, addr, "tradeb")
	c = enterWorldAs(t, addr, "tradec")
	for _, conn := range []net.Conn{a, b, c} {
		drainRaw(t, conn)
	}
	return a, b, c
}

// TestGuildWarDoWar ports DoWar (Server.cpp:8543-8600, issue #539): a
// one-sided declaration warns both guilds and sends no WarInfo (GW-01); the
// answer starts the war with a global notice and the mutual WarInfo; a guild
// already at war cannot declare on a third one (GW-08, issue #540).
func TestGuildWarDoWar(t *testing.T) {
	addr, stop := startGuildWarServer(t, guildWarDB())
	defer stop()
	a, b, c := enterGuildLeaders(t, addr)
	defer a.Close()
	defer b.Close()
	defer c.Close()

	sendRelation(t, a, protocol.MsgWar, guildAlfa, guildBeta)
	declared := []string{"Guilda Alfa declarou guerra para a Guilda Beta."}
	readGuildFrames(t, a).want(t, "A (declared)", declared, nil)
	readGuildFrames(t, b).want(t, "B (declared)", declared, nil)
	readGuildFrames(t, c).want(t, "C (declared)", nil, nil)

	sendRelation(t, b, protocol.MsgWar, guildBeta, guildAlfa)
	started := []string{"Guilda Beta aceitou o desafio da Guilda Alfa."}
	readGuildFrames(t, a).want(t, "A (started)", started, [][3]int32{{guildBeta, 0, 0}})
	readGuildFrames(t, b).want(t, "B (started)", started, [][3]int32{{guildAlfa, 0, 0}})
	readGuildFrames(t, c).want(t, "C (started)", started, nil)

	sendRelation(t, a, protocol.MsgWar, guildAlfa, guildGama) // GW-08: dropped
	readGuildFrames(t, a).want(t, "A (GW-08)", nil, nil)
	readGuildFrames(t, c).want(t, "C (GW-08)", nil, nil)

	// A target of 0 from the client is refused
	// (Exec_MSG_War rejects Enemy <= 0); cancelling is /fimguerra's job.
	sendRelation(t, a, protocol.MsgWar, guildAlfa, 0)
	readGuildFrames(t, a).want(t, "A (target 0)", nil, nil)
}

// TestGuildAllyDoAlly ports DoAlly (Server.cpp:8636-8690, issue #540): the
// first alliance is announced to everyone; a second _MSG_GuildAlly from an
// allied guild only ends the current alliance and does not ally with the new
// target (AL-02). Only the declaring guild gets WarInfo.
func TestGuildAllyDoAlly(t *testing.T) {
	addr, stop := startGuildWarServer(t, guildWarDB())
	defer stop()
	a, b, c := enterGuildLeaders(t, addr)
	defer a.Close()
	defer b.Close()
	defer c.Close()

	sendRelation(t, a, protocol.MsgGuildAlly, guildAlfa, guildBeta)
	declared := []string{"Guilda Alfa solicitou alian\xe7a com Guilda Beta."}
	readGuildFrames(t, a).want(t, "A (declared)", declared, [][3]int32{{0, 0, guildBeta}})
	readGuildFrames(t, b).want(t, "B (declared)", declared, nil)
	readGuildFrames(t, c).want(t, "C (declared)", declared, nil)

	sendRelation(t, a, protocol.MsgGuildAlly, guildAlfa, guildGama) // AL-02
	canceled := []string{"Guilda Alfa finalizou alian\xe7a com Guilda Beta."}
	readGuildFrames(t, a).want(t, "A (AL-02)", canceled, [][3]int32{{0, 0, 0}})
	readGuildFrames(t, c).want(t, "C (AL-02)", canceled, nil)

	sendRelation(t, a, protocol.MsgGuildAlly, guildAlfa, guildGama)
	readGuildFrames(t, a).want(t, "A (re-declared)",
		[]string{"Guilda Alfa solicitou alian\xe7a com Guilda Gama."}, [][3]int32{{0, 0, guildGama}})
}

// TestGuildEndCommands pins issue #537: /fimguerra and /fimirma cancel through
// DoWar/DoAlly with target 0 (_MSG_MessageWhisper.cpp:1216-1330).
func TestGuildEndCommands(t *testing.T) {
	t.Run("mutual war canceled on both sides", func(t *testing.T) {
		addr, stop := startGuildWarServer(t, guildWarDB())
		defer stop()
		a, b, c := enterGuildLeaders(t, addr)
		defer a.Close()
		defer b.Close()
		defer c.Close()
		sendRelation(t, a, protocol.MsgWar, guildAlfa, guildBeta)
		sendRelation(t, b, protocol.MsgWar, guildBeta, guildAlfa)
		for _, conn := range []net.Conn{a, b, c} {
			readGuildFrames(t, conn)
		}

		whisperFrame(t, b, "fimguerra", "")
		text := []string{"Guilda Beta solicitou o cancelamento da guerra com Guilda Alfa."}
		readGuildFrames(t, a).want(t, "A", text, [][3]int32{{0, 0, 0}})
		readGuildFrames(t, b).want(t, "B", text, [][3]int32{{0, 0, 0}})
		readGuildFrames(t, c).want(t, "C", nil, nil)

		// Both sides are clear: a new declaration is one-sided again.
		sendRelation(t, a, protocol.MsgWar, guildAlfa, guildGama)
		readGuildFrames(t, a).want(t, "A (new war)", []string{"Guilda Alfa declarou guerra para a Guilda Gama."}, nil)
	})

	t.Run("pending declaration canceled", func(t *testing.T) {
		addr, stop := startGuildWarServer(t, guildWarDB())
		defer stop()
		a, b, c := enterGuildLeaders(t, addr)
		defer a.Close()
		defer b.Close()
		defer c.Close()
		sendRelation(t, a, protocol.MsgWar, guildAlfa, guildBeta)
		readGuildFrames(t, a)
		readGuildFrames(t, b)

		whisperFrame(t, a, "fimguerra", "")
		text := []string{"Guilda Alfa cancelou a declara\xe7\xe3o de guerra \xe0 Guilda Beta."}
		readGuildFrames(t, a).want(t, "A", text, nil)
		readGuildFrames(t, b).want(t, "B", text, nil)
		readGuildFrames(t, c).want(t, "C", nil, nil)
	})

	t.Run("fimirma ends the alliance", func(t *testing.T) {
		addr, stop := startGuildWarServer(t, guildWarDB())
		defer stop()
		a, b, c := enterGuildLeaders(t, addr)
		defer a.Close()
		defer b.Close()
		defer c.Close()
		sendRelation(t, a, protocol.MsgGuildAlly, guildAlfa, guildBeta)
		for _, conn := range []net.Conn{a, b, c} {
			readGuildFrames(t, conn)
		}

		whisperFrame(t, a, "fimirma", "")
		text := []string{"Guilda Alfa finalizou alian\xe7a com Guilda Beta."}
		readGuildFrames(t, a).want(t, "A", text, [][3]int32{{0, 0, 0}})
		readGuildFrames(t, b).want(t, "B", text, nil)
	})

	t.Run("no war is a handled no-op", func(t *testing.T) {
		addr, stop := startGuildWarServer(t, guildWarDB())
		defer stop()
		a, b, c := enterGuildLeaders(t, addr)
		defer a.Close()
		defer b.Close()
		defer c.Close()
		whisperFrame(t, a, "fimguerra", "")
		readGuildFrames(t, a).want(t, "A", nil, nil) // no NoticeNotConnected either
	})
}

// TestGuildEndCommandGates pins GW-09 and GW-10: without Equip[15] or a guild
// rank the command is silently ignored; a guild without a registered name gets
// _NN_Only_Named_Guild. A plain member (GuildLevel 1) may cancel.
func TestGuildEndCommandGates(t *testing.T) {
	cape := [world.MaxEquip]world.Item{reinoCapeSlot: {Index: 4006}}
	tests := []struct {
		name  string
		state world.CharacterState
		want  []string
	}{
		{"no cape (GW-09)", world.CharacterState{GuildID: guildAlfa, GuildLevel: guildLeaderLevel}, nil},
		{"no rank", world.CharacterState{GuildID: guildAlfa, Equip: cape}, nil},
		{"no guild", world.CharacterState{Equip: cape}, nil},
		{"unnamed guild (GW-10)", world.CharacterState{GuildID: 99, GuildLevel: guildLeaderLevel, Equip: cape}, []string{msgOnlyNamedGuild}},
		{"member of a guild without war", world.CharacterState{GuildID: guildAlfa, GuildLevel: 1, Equip: cape}, nil},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			db := guildWarDB()
			st := tc.state
			st.Slot, st.Name, st.X, st.Y, st.HP, st.MaxHP = 0, "Hero", 5, 5, 1000, 1000
			db.loads[7] = st
			addr, stop := startGuildWarServer(t, db)
			defer stop()
			a := enterWorldAs(t, addr, "tester")
			defer a.Close()
			drainRaw(t, a)

			whisperFrame(t, a, "fimguerra", "")
			readGuildFrames(t, a).want(t, "caller", tc.want, nil)
		})
	}
}

// TestGuildEndCommandMemberCancels: the legacy does not demand the leader for
// /fimguerra, only a guild rank (GuildLevel != 0).
func TestGuildEndCommandMemberCancels(t *testing.T) {
	db := guildWarDB()
	db.guildRelations = []world.GuildRelation{{GuildID: guildAlfa, TargetGuildID: guildBeta, Kind: world.GuildRelationWar}}
	st := db.loads[7]
	st.GuildLevel = 1
	db.loads[7] = st
	addr, stop := startGuildWarServer(t, db)
	defer stop()
	a := enterWorldAs(t, addr, "tester")
	defer a.Close()
	drainRaw(t, a)

	whisperFrame(t, a, "fimguerra", "")
	readGuildFrames(t, a).want(t, "member", []string{"Guilda Alfa cancelou a declara\xe7\xe3o de guerra \xe0 Guilda Beta."}, nil)
}

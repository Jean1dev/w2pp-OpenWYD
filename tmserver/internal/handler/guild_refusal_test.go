package handler

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net"
	"testing"
	"time"

	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/protocol"
	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/world"
)

// guildSunday is a Sunday on the game clock (the GD-02 reteste of issue #546).
var guildSunday = time.Date(2026, time.December, 13, 20, 17, 0, 0, time.UTC)

// startServerAt is startServerClock with the dispatcher's wall clock pinned to
// now, so calendar-gated guild ops see a chosen weekday.
func startServerAt(t *testing.T, persist world.Persistence, now time.Time) (string, func()) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	d := New(Config{Log: log, Now: func() time.Time { return now }})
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

// TestGuildCreateRefusalTexts is issue #546: each /create refusal of
// _MSG_MessageWhisper.cpp:189-222 tells the player why, in the legacy order,
// and no guild is created.
func TestGuildCreateRefusalTexts(t *testing.T) {
	weekday := guildSunday.AddDate(0, 0, 1) // Monday
	cases := []struct {
		name string
		st   world.CharacterState
		now  time.Time
		want string
	}{
		{"not enough gold", world.CharacterState{Clan: 7, Citizen: 1, Coin: guildCreateCost - 1}, weekday,
			fmt.Sprintf(msgDCost, guildCreateCost)},
		{"no kingdom", world.CharacterState{Clan: 1, Citizen: 1, Coin: guildCreateCost}, weekday, guildCreateClan},
		{"no citizenship", world.CharacterState{Clan: 8, Coin: guildCreateCost}, weekday, noTownspeople},
		{"sunday", world.CharacterState{Clan: 7, Citizen: 1, Coin: guildCreateCost}, guildSunday, guildCreateWeek},
		// The gold check comes first, so a broke non-citizen hears about the gold.
		{"gold before kingdom", world.CharacterState{Clan: 1, Coin: 1}, guildSunday, fmt.Sprintf(msgDCost, guildCreateCost)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			st := tc.st
			st.Name, st.X, st.Y, st.HP, st.MaxHP = "Hero", 5, 5, 1000, 1000
			db := newDB()
			db.loads = map[int64]world.CharacterState{7: st}
			addr, stop := startServerAt(t, db, tc.now)
			defer stop()
			a := enterWorldAs(t, addr, "tester")
			defer a.Close()
			drainRaw(t, a)

			whisperFrame(t, a, "create", "Knights")
			expectPanel(t, a, tc.want)
			expectSilence(t, a)
			db.mu.Lock()
			defer db.mu.Unlock()
			if len(db.createdGuilds) != 0 {
				t.Fatalf("created guilds = %+v, want none", db.createdGuilds)
			}
		})
	}
}

// TestGuildInviteSundayText is issue #546: the Sunday refusal of
// _MSG_InviteGuild.cpp:57-61 sends _NN_NotEquip_Saturday to the inviter and
// leaves the recruit untouched.
func TestGuildInviteSundayText(t *testing.T) {
	addr, stop := startServerAt(t, guildDB(), guildSunday)
	defer stop()
	a := enterWorldAs(t, addr, "tester") // conn 1 (guild leader)
	defer a.Close()
	b := enterWorldAs(t, addr, "tradeb") // conn 2 (recruit, same clan, no guild)
	defer b.Close()
	drainRaw(t, a)
	drainRaw(t, b)

	send(t, a, protocol.MsgInviteGuild, protocol.EncodeStandardParm2(2, 0))
	expectPanel(t, a, kingdomExitWeekend)
	expectSilence(t, a)
	expectSilence(t, b)
}

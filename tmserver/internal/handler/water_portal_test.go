package handler

import (
	"fmt"
	"testing"

	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/protocol"
	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/world"
)

// TestReqTeleportWaterScrollEntrance covers _MSG_ReqTeleport.cpp:25-29: the
// Elemental Zone entrance square (X/4 == 491, Y/4 == 443) answers
// _NN_Only_By_Water_Scroll on a MessagePanel with HEADER.ID 0 and never
// teleports, draws RNG or touches gold; the neighbouring tiles keep the
// old behaviour (no teleport tile, silence).
func TestReqTeleportWaterScrollEntrance(t *testing.T) {
	addr, d, w, _ := startKefraServer(t, perzenDB(0))
	c := enterWorld(t, addr)
	defer c.Close()
	var s *world.Session
	runInLoop(t, w, func() { s, _ = w.SessionByName("Hero") })
	if s == nil {
		t.Fatal("missing session")
	}

	// panels drains the stream and returns every message panel text in it.
	panels := func(t *testing.T) []string {
		t.Helper()
		var texts []string
		for {
			h, p, ok := readMaybeHeader(t, c)
			if !ok {
				return texts
			}
			if h.Type == protocol.MsgMessagePanel {
				if h.ID != 0 {
					t.Fatalf("panel HEADER.ID = %d, want 0", h.ID)
				}
				texts = append(texts, cstr(p))
			}
		}
	}

	tests := []struct {
		x, y      int16
		wantPanel bool
	}{
		{1964, 1772, true},
		{1967, 1772, true},
		{1964, 1775, true},
		{1967, 1775, true},
		{1965, 1773, true}, // AQ-08 capture position
		{1963, 1773, false},
		{1968, 1773, false},
		{1965, 1771, false},
		{1965, 1776, false},
	}
	for _, tt := range tests {
		t.Run(fmt.Sprintf("%d,%d", tt.x, tt.y), func(t *testing.T) {
			panels(t)
			var changed bool
			runInLoop(t, w, func() {
				w.SetEntityPos(s.Conn, tt.x, tt.y)
				e := w.Entity(s.Conn)
				e.Coin = 1000
				before := *w.Rand()
				jumps := w.SentOfType(s, protocol.MsgAction)
				d.Handle(w, s, protocol.Header{Type: protocol.MsgReqTeleport}, nil)
				changed = e.X != tt.x || e.Y != tt.y || e.Coin != 1000 ||
					*w.Rand() != before || w.SentOfType(s, protocol.MsgAction) != jumps
			})
			if changed {
				t.Fatal("request changed position, gold, RNG or sent a jump")
			}
			got := panels(t)
			if tt.wantPanel {
				if len(got) != 1 || got[0] != onlyByWaterScroll {
					t.Fatalf("panels = %q, want [%q]", got, onlyByWaterScroll)
				}
			} else if len(got) != 0 {
				t.Fatalf("panels = %q, want none", got)
			}
		})
	}
}

package handler

import (
	"net"
	"testing"
	"time"

	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/protocol"
	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/world"
)

// nextPanel skips frames until the next message panel and returns its header
// and text, so a test can pin HEADER.ID as well as the wording.
func nextPanel(t *testing.T, c net.Conn) (protocol.Header, string) {
	t.Helper()
	for {
		h, payload, ok := readMaybeHeader(t, c)
		if !ok {
			t.Fatal("no message panel before the stream went quiet")
		}
		if h.Type == protocol.MsgMessagePanel {
			return h, cstr(payload)
		}
	}
}

// TestNightmareRefusalPanels pins each ticket refusal to the legacy
// SendClientMessage (_MSG_UseItem.cpp:2548-2866): HEADER.ID 0, the only panel
// the 7662 client shows (TMScene.cpp:1371), with the Language.txt wording.
func TestNightmareRefusalPanels(t *testing.T) {
	addr, d, w, _ := startKefraServer(t, perzenDB(0))
	c := enterWorld(t, addr)
	defer c.Close()
	runInLoop(t, w, func() {
		installNightmareGenerators(w)
		d.itemVolatiles = map[int]int{3324: 173, 3325: 174, 3326: 175, 3390: 173, 3391: 174, 3392: 175}
	})
	tests := []struct {
		name    string
		kind    int
		group   bool
		failure string
		want    string
	}{
		{"PS-04 mortal outside the block", 0, false, "position", "N\xe3o est\xe1 dispon\xedvel nesta \xe1rea."},
		{"arch outside the block", 1, false, "position", "N\xe3o est\xe1 dispon\xedvel nesta \xe1rea."},
		{"celestial outside the block", 2, false, "position", "N\xe3o est\xe1 dispon\xedvel nesta \xe1rea."},
		{"PS-05 non-leader member", 0, true, "member", "Uso restrito ao l\xedder do grupo."},
		{"PS-02 wrong class mortal", 0, false, "class", "Entrada permitida somente \xe0 Mortais"},
		{"wrong class arch", 1, false, "class", "Entrada permitida somente \xe0 Archs"},
		{"wrong class celestial", 2, false, "class", "Entrada permitida somente \xe0 Celestiais"},
		{"PS-03 outside the window", 0, false, "time", "Hor\xe1rio n\xe3o permitido."},
		{"PS-09 celestial without entries", 2, false, "credits", "Entrada n\xe3o permitida. Cheque sua quantidade de entradas com o comando /nt"}, //nolint:misspell // Portuguese legacy text
		{"PS-07 group ticket over the limit", 0, true, "capacity", "H\xe1 muitos jogadores."},
		{"arcane over the limit", 2, false, "capacity", "H\xe1 muitos jogadores."},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			runInLoop(t, w, func() {
				s, _ := w.SessionByName("Hero")
				e := w.Entity(s.Conn)
				now := nightmareTestTime(tt.kind*5, 0)
				d.now = func() time.Time { return now }
				w.SetEntityPos(s.Conn, 5, 5)
				w.SetNightmareState(world.NightmareState{})
				d.tickNightmare(w)
				w.SetEntityPos(s.Conn, nightmareOrigins[tt.kind][0]*128+10, nightmareOrigins[tt.kind][1]*128+10)
				e.ClassMaster = [3]uint8{2, 1, 3}[tt.kind]
				e.HP = 100
				e.Leader = 0
				e.NightmareEntries = 2
				e.Carry[0] = world.Item{Index: int16(3390 + tt.kind), Effects: [3]world.Effect{{Effect: efAmount, Value: 2}}}
				if tt.group {
					e.Carry[0].Index = int16(3324 + tt.kind)
				}
				s.Trade.Active = false
				switch tt.failure {
				case "position":
					w.SetEntityPos(s.Conn, 5, 5)
				case "member":
					e.Leader = 10
				case "class":
					e.ClassMaster = 0
				case "time":
					now = now.Add(4 * time.Minute)
				case "credits":
					e.NightmareEntries = 0
				case "capacity":
					st := w.NightmareState()
					st.Cycles[tt.kind].Admissions = 3
					w.SetNightmareState(st)
				}
				before := e.Carry[0]
				body := protocol.MsgUseItemBody{SourType: world.ItemPlaceCarry, SourPos: 0}
				d.useItem(w, s, protocol.Header{}, body.Encode())
				if e.Carry[0] != before {
					t.Error("refusal consumed the ticket")
				}
			})
			h, text := nextPanel(t, c)
			if h.ID != 0 {
				t.Errorf("panel HEADER.ID = %d, want 0", h.ID)
			}
			if text != tt.want {
				t.Errorf("panel = %q, want %q", text, tt.want)
			}
		})
	}

	// /nig answers through SendClientMessage too (_MSG_MessageWhisper.cpp:522-535).
	runInLoop(t, w, func() { d.now = func() time.Time { return nightmareTestTime(10, 2) } })
	whisperFrame(t, c, "nig", "")
	if h, text := nextPanel(t, c); h.ID != 0 || text != "!!121002" {
		t.Errorf("/nig panel ID=%d text=%q, want ID 0 %q", h.ID, text, "!!121002")
	}
}

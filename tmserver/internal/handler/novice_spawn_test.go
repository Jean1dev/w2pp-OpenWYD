package handler

import (
	"testing"

	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/protocol"
	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/rng"
	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/world"
)

func TestIsNovice(t *testing.T) {
	tests := []struct {
		name        string
		classMaster uint8
		level       int
		want        bool
	}{
		{"mortal level 0", classMasterMortal, 0, true},
		{"mortal level 34", classMasterMortal, 34, true},
		{"mortal at FREEEXP", classMasterMortal, 35, false},
		{"mortal above FREEEXP", classMasterMortal, 120, false},
		{"unpersisted classMaster is mortal", 0, 10, true},
		{"arch below FREEEXP", 1, 10, false},
		{"celestial below FREEEXP", 3, 10, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := isNovice(tt.classMaster, tt.level); got != tt.want {
				t.Errorf("isNovice(%d, %d) = %v, want %v", tt.classMaster, tt.level, got, tt.want)
			}
		})
	}
}

// TestNoviceRecallSpawn checks the DoRecall jitter box (Server.cpp:8524-8525,
// 2112 + rand()%5 - 3, 2042 + rand()%5 - 3) and the x-then-y draw order
// against a reference LCG.
func TestNoviceRecallSpawn(t *testing.T) {
	for _, seed := range []uint32{1, 7, 0xdeadbeef} {
		r, ref := rng.NewSeeded(seed), rng.NewSeeded(seed)
		for i := 0; i < 200; i++ {
			x, y := noviceRecallSpawn(r)
			wantX := int16(2112 + ref.Rand()%5 - 3)
			wantY := int16(2042 + ref.Rand()%5 - 3)
			if x != wantX || y != wantY {
				t.Fatalf("seed %d roll %d = (%d,%d), want (%d,%d)", seed, i, x, y, wantX, wantY)
			}
			if x < 2109 || x > 2113 || y < 2039 || y > 2043 {
				t.Fatalf("seed %d roll %d = (%d,%d) outside 2109..2113 x 2039..2043", seed, i, x, y)
			}
		}
	}
}

// TestRestartNoviceRecall covers issue #493: _MSG_Restart sends a Mortal below
// FREEEXP to the Armia newbie area; everyone else keeps the last-city spawn.
func TestRestartNoviceRecall(t *testing.T) {
	tests := []struct {
		name        string
		classMaster uint8
		level       int
		novice      bool
	}{
		{"mortal level 10", classMasterMortal, 10, true},
		{"mortal level 34", classMasterMortal, 34, true},
		{"mortal level 35", classMasterMortal, 35, false},
		{"arch level 10", 1, 10, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			db := newDB()
			db.loadResult = world.CharacterState{
				Slot: 0, Name: "Hero", X: 5, Y: 5, LastCity: 2, Level: tt.level,
				ClassMaster: tt.classMaster, HP: 1000, MaxHP: 1000,
			}
			addr, stop := startServerClockVolGrid(t, db, nil, 2600)
			defer stop()
			c := enterWorld(t, addr)
			defer c.Close()

			send(t, c, protocol.MsgRestart, nil)
			var action protocol.MsgActionBody
			for {
				ty, payload := read(t, c)
				if ty != protocol.MsgAction {
					continue
				}
				if err := action.Decode(payload); err != nil {
					t.Fatal(err)
				}
				break
			}
			x, y := action.TargetX, action.TargetY
			if tt.novice {
				if x < 2109 || x > 2113 || y < 2039 || y > 2043 {
					t.Fatalf("novice recall = (%d,%d), want 2109..2113 x 2039..2043", x, y)
				}
				return
			}
			if city := world.Village(x, y); city != 2 {
				t.Fatalf("recall = (%d,%d) in city %d, want last city 2", x, y, city)
			}
		})
	}
}

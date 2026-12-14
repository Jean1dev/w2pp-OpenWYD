package main

import (
	"log/slog"
	"os"
	"path/filepath"
	"testing"

	"github.com/jeanluca/w2pp-openwyd/internal/npctemplate"
	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/world"
)

// guardaDaSorteGen is the NPCGener.txt block order of the Armia
// Guarda_da_Sorte (the "#	[6084]" comment is not its index), issue #534.
const guardaDaSorteGen = 6078

// TestGuardaDaSorteSpawnsInArmia boots the shipped Release/ catalog and checks
// that the Guarda_da_Sorte block ends up as a live entity in view of the spot
// the quest bot stands on (2100,2103), both when NPCGener.txt spawns it and when
// it is DB-managed and the npc_definition overlay regenerates the block
// (handler.applyNPCConfig: ClearGenerator, templates back, GenerateMob).
func TestGuardaDaSorteSpawnsInArmia(t *testing.T) {
	dir := filepath.Join("..", "..", "..", "Release")
	if _, err := os.Stat(filepath.Join(dir, "TMsrv", "run", "NPCGener.txt")); err != nil {
		t.Skip("Release/ content tree not available")
	}
	for _, dbManaged := range []bool{false, true} {
		name := "npcgener"
		if dbManaged {
			name = "npc_definition"
		}
		t.Run(name, func(t *testing.T) {
			log := slog.New(slog.DiscardHandler)
			w := world.New(world.Config{}, log, nil, nil)
			spawnNPCs(w, dir, nil, dbManaged, nil, log)
			g := w.GeneratorAt(guardaDaSorteGen)
			if g == nil {
				t.Fatal("generator 6078 not registered")
			}
			if g.DBManaged != dbManaged {
				t.Fatalf("DBManaged = %v, want %v", g.DBManaged, dbManaged)
			}
			if dbManaged {
				tmpl, _, err := npctemplate.Load(dir, "Guarda_da_Sorte")
				if err != nil {
					t.Fatal(err)
				}
				w.ClearGenerator(guardaDaSorteGen)
				g.LeaderTmpl, g.FollowerTmpl = tmpl, tmpl
				if ids := w.GenerateMob(guardaDaSorteGen); len(ids) == 0 {
					t.Fatal("GenerateMob(6078) produced no entity")
				}
			}
			found := false
			w.ForEachMobInViewAt(2100, 2103, func(e *world.Entity) {
				if int(e.GenIndex) == guardaDaSorteGen {
					found = true
					if e.X < 2092 || e.X > 2104 || e.Y < 2095 || e.Y > 2107 {
						t.Errorf("Guarda_da_Sorte at (%d,%d), want within 6 of (2098,2101)", e.X, e.Y)
					}
				}
			})
			if !found {
				t.Fatal("no generator-6078 entity in view of (2100,2103)")
			}
		})
	}
}

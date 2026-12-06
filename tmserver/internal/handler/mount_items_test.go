package handler

import (
	"io"
	"log/slog"
	"testing"

	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/combat"
	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/content"
	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/protocol"
	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/world"
)

// scriptedRand devolve os valores na ordem, para fixar cada rand() do legado.
type scriptedRand struct {
	vals []int
	n    int
}

func (r *scriptedRand) Intn(int) int {
	if r.n >= len(r.vals) {
		return 0
	}
	v := r.vals[r.n]
	r.n++
	return v
}

// mountItem monta uma montaria com HP (stEffect[0].sValue), nível, vitalidade,
// ração e crescimento.
func mountItem(index int16, hp int, level, vit, feed, growth uint8) world.Item {
	it := world.Item{Index: index}
	setMountHP(&it, hp)
	it.Effects[1] = world.Effect{Effect: level, Value: vit}
	it.Effects[2] = world.Effect{Effect: feed, Value: growth}
	return it
}

func TestMountSpeciesKeys(t *testing.T) {
	tests := []struct {
		name               string
		mount              int16
		wantSpecies        int
		wantRation, wantAm int
	}{
		{"porco cria", 2330, 0, 0, 0},
		{"lobo adulto", 2362, 2, 2, 2},
		{"cavalo N vira 6 na ração", 2366, 6, 6, 6},
		{"andaluz B vira 6 na ração", 2375, 15, 6, 15},
		{"tigre de fogo", 2379, 19, 7, 19},
		{"unicórnio", 2381, 21, 9, 21},
		{"grifo", 2384, 24, 10, 24},
		{"svadilfari: 27→6 na ração, 27→10 no Âmago", 2387, 27, 6, 10},
		{"sleipnir: 28→9 na ração, 28→21 no Âmago", 2388, 28, 9, 21},
		{"pantera negra", 2389, 29, 19, 29},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sp, ok := mountSpecies(world.Item{Index: tt.mount})
			if !ok || sp != tt.wantSpecies {
				t.Fatalf("mountSpecies(%d) = %d,%v, want %d", tt.mount, sp, ok, tt.wantSpecies)
			}
			if got := rationSpeciesKey(sp); got != tt.wantRation {
				t.Errorf("rationSpeciesKey(%d) = %d, want %d", sp, got, tt.wantRation)
			}
			if got := coreSpeciesKey(sp); got != tt.wantAm {
				t.Errorf("coreSpeciesKey(%d) = %d, want %d", sp, got, tt.wantAm)
			}
		})
	}
	if _, ok := mountSpecies(world.Item{Index: 2390}); ok {
		t.Error("mountSpecies(2390) ok, want false")
	}
	for idx, want := range map[int16]int{2420: 0, 2422: 2, 2429: 9, 2432: 12, 3367: 0, 3370: 3} {
		if got := rationItemKey(idx); got != want {
			t.Errorf("rationItemKey(%d) = %d, want %d", idx, got, want)
		}
	}
}

func TestApplyMountRation(t *testing.T) {
	tests := []struct {
		name     string
		mount    world.Item
		ration   int16
		want     mountUseOutcome
		wantHP   int
		wantFeed uint8
	}{
		{"lobo adulto +5000 HP e +2 ração", mountItem(2362, 10000, 50, 100, 50, 0), 2422, mountUseApplied, 15000, 52},
		{"cria de lobo também come", mountItem(2332, 10000, 10, 0, 10, 0), 2422, mountUseApplied, 15000, 12},
		{"teto de 30000 HP", mountItem(2362, 28000, 50, 100, 50, 0), 2422, mountUseApplied, 30000, 52},
		{"teto de 100 de ração", mountItem(2362, 1000, 50, 100, 99, 0), 2422, mountUseApplied, 6000, 100},
		{"espécie errada", mountItem(2362, 10000, 50, 100, 50, 0), 2421, mountUseNotMatch, 10000, 50},
		{"sleipnir recusa a própria ração", mountItem(2388, 10000, 50, 100, 50, 0), 2432, mountUseNotMatch, 10000, 50},
		{"sleipnir aceita a de unicórnio", mountItem(2388, 10000, 50, 100, 50, 0), 2429, mountUseApplied, 15000, 52},
		{"svadilfari aceita a de cavalo N", mountItem(2387, 10000, 50, 100, 50, 0), 2426, mountUseApplied, 15000, 52},
		{"HP 0 recusa calado", mountItem(2362, 0, 50, 100, 0, 0), 2422, mountUseRefused, 0, 0},
		{"sem montaria", world.Item{Index: 3987}, 2422, mountUseRefused, 0, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := tt.mount
			if got := applyMountRation(&m, tt.ration); got != tt.want {
				t.Fatalf("outcome = %d, want %d", got, tt.want)
			}
			if !isMountItem(m) {
				return
			}
			if got := int(mountHP(m)); got != tt.wantHP {
				t.Errorf("HP = %d, want %d", got, tt.wantHP)
			}
			if m.Effects[2].Effect != tt.wantFeed {
				t.Errorf("ração = %d, want %d", m.Effects[2].Effect, tt.wantFeed)
			}
		})
	}
}

func TestApplyMountCore(t *testing.T) {
	rates := content.DefaultSancRate() // linha Âmago: 100 até o nível 99, 80 do 100 ao 119
	tests := []struct {
		name      string
		mount     world.Item
		core      int16
		rolls     []int
		want      mountUseOutcome
		wantIndex int16
		wantLevel uint8
		wantVit   uint8
		wantGrow  uint8
	}{
		{"cria de lobo 99 vira adulta", mountItem(2332, 500, 99, 0, 10, 7), 2392, []int{13},
			mountUseGrown, 2362, 0, 113, 0},
		{"cria de porco 24 vira adulta no 25", mountItem(2330, 500, 24, 0, 10, 7), 2390, []int{5},
			mountUseGrown, 2360, 0, 30, 0},
		{"cria de javali 49 vira adulta no 50", mountItem(2331, 500, 49, 0, 10, 7), 2391, []int{19},
			mountUseGrown, 2361, 0, 69, 0},
		{"cria de lobo 50 só sobe", mountItem(2332, 500, 50, 0, 10, 7), 2392, nil,
			mountUseApplied, 2332, 51, 0, 1},
		{"adulta 105 sucesso (rand 80 <= 80)", mountItem(2362, 500, 105, 110, 10, 0), 2392, []int{80},
			mountUseApplied, 2362, 106, 110, 1},
		{"adulta 105 falha e perde nível", mountItem(2362, 500, 105, 110, 10, 0), 2392, []int{81, 0},
			mountUseFailed, 2362, 104, 110, 0},
		{"adulta 105 falha sem perder", mountItem(2362, 500, 105, 110, 10, 0), 2392, []int{100, 3},
			mountUseFailed, 2362, 105, 110, 0},
		{"adulta 99 nunca falha", mountItem(2362, 500, 99, 110, 10, 0), 2392, []int{100},
			mountUseApplied, 2362, 100, 110, 1},
		{"adulta 120 no teto", mountItem(2362, 100, 120, 110, 10, 0), 2392, nil,
			mountUseCapped, 2362, 120, 110, 0},
		{"espécie errada", mountItem(2362, 500, 50, 110, 10, 0), 2393, nil,
			mountUseNotMatch, 2362, 50, 110, 0},
		{"svadilfari recusa o próprio Âmago", mountItem(2387, 500, 50, 110, 10, 0), 2417, nil,
			mountUseNotMatch, 2387, 50, 110, 0},
		{"svadilfari aceita o de andaluz N", mountItem(2387, 500, 50, 110, 10, 0), 2400, []int{0},
			mountUseApplied, 2387, 51, 110, 1},
		{"sleipnir aceita o de unicórnio", mountItem(2388, 500, 50, 110, 10, 0), 2411, []int{0},
			mountUseApplied, 2388, 51, 110, 1},
		{"HP 0 recusa", mountItem(2362, 0, 50, 110, 0, 0), 2392, nil,
			mountUseRefused, 2362, 50, 110, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := tt.mount
			r := &scriptedRand{vals: tt.rolls}
			if got := applyMountCore(&m, tt.core, rates, r); got != tt.want {
				t.Fatalf("outcome = %d, want %d", got, tt.want)
			}
			if m.Index != tt.wantIndex || m.Effects[1].Effect != tt.wantLevel || m.Effects[1].Value != tt.wantVit || m.Effects[2].Value != tt.wantGrow {
				t.Errorf("mount = idx %d lv %d vit %d grow %d, want %d/%d/%d/%d",
					m.Index, m.Effects[1].Effect, m.Effects[1].Value, m.Effects[2].Value,
					tt.wantIndex, tt.wantLevel, tt.wantVit, tt.wantGrow)
			}
			healed := tt.want != mountUseNotMatch && tt.want != mountUseRefused
			if wantHP := int(mountHP(tt.mount)); healed {
				if mountHP(m) != mountCoreHP || m.Effects[2].Effect != mountFeedMax {
					t.Errorf("HP/ração = %d/%d, want 20000/100", mountHP(m), m.Effects[2].Effect)
				}
			} else if int(mountHP(m)) != wantHP {
				t.Errorf("HP = %d, want intocado %d", mountHP(m), wantHP)
			}
			if r.n != len(tt.rolls) {
				t.Errorf("rand() consumido %d vezes, want %d", r.n, len(tt.rolls))
			}
		})
	}
}

func TestApplyMountCatalystAndRestorer(t *testing.T) {
	catalyst := []struct {
		name  string
		mount world.Item
		item  int16
		want  mountUseOutcome
	}{
		{"cria de lobo no grupo 0", mountItem(2333, 500, 40, 0, 10, 0), 3344, mountUseGrown},
		{"cria de lobo com catalisador do grupo 1", mountItem(2333, 500, 40, 0, 10, 0), 3345, mountUseNotMatch},
		{"adulta não cresce de novo", mountItem(2363, 500, 40, 0, 10, 0), 3344, mountUseNotMatch},
	}
	for _, tt := range catalyst {
		t.Run("catalisador/"+tt.name, func(t *testing.T) {
			m := tt.mount
			if got := applyMountCatalyst(&m, tt.item, &scriptedRand{vals: []int{4}}); got != tt.want {
				t.Fatalf("outcome = %d, want %d", got, tt.want)
			}
			if tt.want == mountUseGrown && (m.Index != tt.mount.Index+30 || m.Effects[1].Value != 44 || m.Effects[1].Effect != 0) {
				t.Errorf("mount = %+v, want adulta lv 0 vit 44", m)
			}
		})
	}
	restorer := []struct {
		name    string
		mount   world.Item
		item    int16
		want    mountUseOutcome
		wantVit uint8
	}{
		{"vitalidade 20 sobe 2", mountItem(2363, 500, 40, 20, 10, 0), 3351, mountUseApplied, 22},
		{"grupo errado", mountItem(2363, 500, 40, 20, 10, 0), 3352, mountUseNotMatch, 20},
		{"vitalidade 50 recusa", mountItem(2363, 500, 40, 50, 10, 0), 3351, mountUseRefused, 50},
		{"vitalidade 5 recusa", mountItem(2363, 500, 40, 5, 10, 0), 3351, mountUseRefused, 5},
		{"HP 0 recusa", mountItem(2363, 0, 40, 20, 10, 0), 3351, mountUseRefused, 20},
	}
	for _, tt := range restorer {
		t.Run("restaurador/"+tt.name, func(t *testing.T) {
			m := tt.mount
			if got := applyMountRestorer(&m, tt.item, &scriptedRand{vals: []int{1}}); got != tt.want {
				t.Fatalf("outcome = %d, want %d", got, tt.want)
			}
			if m.Effects[1].Value != tt.wantVit {
				t.Errorf("vitalidade = %d, want %d", m.Effects[1].Value, tt.wantVit)
			}
		})
	}
}

func TestAdultMountTakeHP(t *testing.T) {
	tests := []struct {
		name               string
		hp                 int
		feed               uint8
		lost, maxHP        int
		wantBefore, wantHP int
		wantFeed           uint8
	}{
		{"perde HP", 20000, 50, 25, 0, 20000, 19975, 50},
		{"teto do MaxHp", 30000, 50, 0, 24000, 30000, 24000, 50},
		{"zera e perde a ração", 10, 50, 25, 0, 10, 0, 0},
		{"sem ração morre", 5000, 0, 0, 0, 0, 0, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := mountItem(2362, tt.hp, 50, 100, tt.feed, 0)
			before, after := adultMountTakeHP(&m, tt.lost, tt.maxHP)
			if before != tt.wantBefore || after != tt.wantHP || int(mountHP(m)) != tt.wantHP || m.Effects[2].Effect != tt.wantFeed {
				t.Errorf("before/after/HP/ração = %d/%d/%d/%d, want %d/%d/%d/%d",
					before, after, mountHP(m), m.Effects[2].Effect, tt.wantBefore, tt.wantHP, tt.wantHP, tt.wantFeed)
			}
		})
	}
}

func TestMountAbsorbDamage(t *testing.T) {
	tests := []struct {
		name         string
		id           int
		mount        world.Item
		dmg          int
		wantTaken    int
		wantAbsorbed int
	}{
		{"adulta viva absorve 1/4", 1, mountItem(2362, 20000, 50, 100, 50, 0), 100, 75, 25},
		{"arredonda como o legado", 1, mountItem(2362, 20000, 50, 100, 50, 0), 7, 5, 2},
		{"mínimo de 1 para o jogador", 1, mountItem(2362, 20000, 50, 100, 50, 0), 1, 1, 1},
		{"adulta com HP 0 não absorve", 1, mountItem(2362, 0, 50, 100, 0, 0), 100, 100, 0},
		{"cria não absorve", 1, mountItem(2332, 20000, 50, 0, 50, 0), 100, 100, 0},
		{"mob não absorve", world.MaxUser + 1, mountItem(2362, 20000, 50, 100, 50, 0), 100, 100, 0},
		{"sem dano", 1, mountItem(2362, 20000, 50, 100, 50, 0), 0, 0, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := &world.Entity{ID: tt.id}
			e.Equip[mountEquipSlot] = tt.mount
			taken, absorbed := mountAbsorbDamage(e, tt.dmg)
			if taken != tt.wantTaken || absorbed != tt.wantAbsorbed {
				t.Errorf("= %d,%d, want %d,%d", taken, absorbed, tt.wantTaken, tt.wantAbsorbed)
			}
		})
	}
}

// TestMobAttackMountAbsorb: no MobAttack a montaria perde o absorvido inteiro
// (Server.cpp:10030-10039,10114-10115).
func TestMobAttackMountAbsorb(t *testing.T) {
	for _, tt := range []struct {
		name    string
		mountHP int
	}{{"viva", 20000}, {"HP 0", 0}} {
		t.Run(tt.name, func(t *testing.T) {
			log := slog.New(slog.NewTextHandler(io.Discard, nil))
			d := New(Config{Log: log})
			w := world.New(world.Config{GridDim: 16, Now: func() uint32 { return serverTime }}, log, nil, d.Handle)
			mob := &world.Entity{ID: world.MaxUser, HP: 1000, Damage: 500, Mode: world.MobCombat, Target: 1}
			player := &world.Entity{ID: 1, HP: 100000, MaxHP: 100000}
			player.Equip[mountEquipSlot] = mountItem(2362, tt.mountHP, 50, 100, 50, 0)

			preview := *w.Rand()
			dmg := combat.ResolveHit(&preview, combat.HitInput{AttackerDamage: 500, TargetIsPlayer: true})
			if dmg <= 0 {
				t.Fatalf("dano de referência %d", dmg)
			}
			d.mobAttack(w, mob.ID, mob, player)

			wantTaken, wantMount := dmg, tt.mountHP
			if tt.mountHP > 0 {
				wantTaken = dmg * 3 / 4
				wantMount -= dmg - wantTaken
			}
			if got := 100000 - int(player.HP); got != wantTaken {
				t.Errorf("jogador perdeu %d, want %d (D=%d)", got, wantTaken, dmg)
			}
			if got := int(mountHP(player.Equip[mountEquipSlot])); got != wantMount {
				t.Errorf("HP da montaria = %d, want %d", got, wantMount)
			}
		})
	}
}

func TestAttackRunOfDeadAdultMount(t *testing.T) {
	alive := &world.Entity{ID: 1}
	alive.Equip[mountEquipSlot] = mountItem(2362, 100, 50, 100, 50, 0)
	if got := attackRunOf(alive); got&0x0F != mountedMoveSpeed {
		t.Errorf("adulta viva: velocidade %d, want %d", got&0x0F, mountedMoveSpeed)
	}
	dead := &world.Entity{ID: 1}
	dead.Equip[mountEquipSlot] = mountItem(2362, 0, 50, 100, 0, 0)
	if got := attackRunOf(dead); got != baseAttackRun {
		t.Errorf("adulta com HP 0: AttackRun %#x, want base %#x", got, baseAttackRun)
	}
}

// TestUseMountItems passa ração e Âmago pelo UseItem real: consumo, devolução
// e efeito no Equip[14].
func TestUseMountItems(t *testing.T) {
	addr, d, w, _ := startKefraServer(t, perzenDB(2422))
	c := enterWorld(t, addr)
	defer c.Close()

	tests := []struct {
		name      string
		item      int16
		amount    uint8
		destPos   int32
		mount     world.Item
		wantCarry int16
		wantAmt   int
		wantMount world.Item
	}{
		{"ração de lobo consome 1 do pacote", 2422, 5, mountEquipSlot, mountItem(2362, 10000, 50, 100, 50, 0),
			2422, 4, mountItem(2362, 15000, 50, 100, 52, 0)},
		{"ração fora do slot 14 volta", 2422, 0, 13, mountItem(2362, 10000, 50, 100, 50, 0),
			2422, 1, mountItem(2362, 10000, 50, 100, 50, 0)},
		{"ração de javali no lobo volta", 2421, 0, mountEquipSlot, mountItem(2362, 10000, 50, 100, 50, 0),
			2421, 1, mountItem(2362, 10000, 50, 100, 50, 0)},
		{"Âmago no nível 120 volta e cura", 2392, 0, mountEquipSlot, mountItem(2362, 100, 120, 100, 10, 0),
			2392, 1, mountItem(2362, 20000, 120, 100, 100, 0)},
		{"Âmago na cria sobe um nível", 2392, 0, mountEquipSlot, mountItem(2332, 100, 10, 0, 10, 4),
			0, 0, mountItem(2332, 20000, 11, 0, 100, 1)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			runInLoop(t, w, func() {
				d.itemVolatiles = map[int]int{2421: volMountFeed, 2422: volMountFeed, 2392: volMountCore}
				s, e := w.SessionByName("Hero")
				e.Equip[mountEquipSlot] = tt.mount
				e.Carry = [world.MaxCarry]world.Item{}
				e.Carry[0] = world.Item{Index: tt.item}
				if tt.amount != 0 {
					e.Carry[0].Effects[0] = world.Effect{Effect: efAmount, Value: tt.amount}
				}
				body := protocol.MsgUseItemBody{SourType: world.ItemPlaceCarry, SourPos: 0,
					DestType: world.ItemPlaceEquip, DestPos: tt.destPos}
				d.useItem(w, s, protocol.Header{}, body.Encode())

				if e.Carry[0].Index != tt.wantCarry {
					t.Errorf("Carry[0] = %d, want %d", e.Carry[0].Index, tt.wantCarry)
				}
				if tt.wantCarry != 0 && itemAmount(e.Carry[0]) != tt.wantAmt {
					t.Errorf("quantidade = %d, want %d", itemAmount(e.Carry[0]), tt.wantAmt)
				}
				if got := e.Equip[mountEquipSlot]; got != tt.wantMount {
					t.Errorf("Equip[14] = %+v, want %+v", got, tt.wantMount)
				}
			})
		})
	}
}

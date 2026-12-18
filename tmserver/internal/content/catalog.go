package content

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
)

// ItemEntry is one row of ItemList.csv (data-formats.md §3.1).
//
// UNVERIFIED: only Index and Name are reliably mapped; the full column→
// STRUCT_ITEMLIST mapping (Price/Grade/Extra/nPos and the EF_* effect pairs) is
// not confirmed from the CSV and is kept raw for later (the .bin is the compiled
// form). Fields holds the raw comma-separated columns.
type ItemEntry struct {
	Index  int
	Name   string
	Fields []string
}

// ItemList is the item catalog indexed by item index (g_pItemList).
type ItemList struct {
	items map[int]ItemEntry
}

// Get returns the entry for an item index.
func (l *ItemList) Get(index int) (ItemEntry, bool) { e, ok := l.items[index]; return e, ok }

// Len returns the number of loaded items.
func (l *ItemList) Len() int { return len(l.items) }

// Names returns a map of item index → Name (g_pItemList[].Name), kept as the raw
// Windows-1252 bytes of the CSV so NPC lines formatted with it (_SN_BRINGITEM)
// reach the client exactly like the legacy sprintf.
func (l *ItemList) Names() map[int]string {
	out := make(map[int]string, len(l.items))
	for idx, e := range l.items {
		out[idx] = e.Name
	}
	return out
}

// Prices returns a map of item index → base Price (STRUCT_ITEMLIST.Price). In the
// CSV that is the 6th column (0-based index 5):
// "831,Garra,837.0,4.10.0.0.11,43,530,..." → 530 (BASE_ReadItemListFile, Basedef.cpp).
func (l *ItemList) Prices() map[int]int32 {
	out := make(map[int]int32, len(l.items))
	for idx, e := range l.items {
		if len(e.Fields) > 5 {
			if p, err := strconv.Atoi(strings.TrimSpace(e.Fields[5])); err == nil {
				out[idx] = int32(p)
			}
		}
	}
	return out
}

// BaseEffect is one static item effect (STRUCT_ITEMLIST.stEffect): an EF_* effect
// id and its value — the item's inherent stats (weapon damage, armor AC, attribute
// bonuses). These come from the catalog by item index, distinct from the per-item
// instance refines stored on STRUCT_ITEM.
type BaseEffect struct {
	Eff uint8
	Val int16
}

// efName maps the ItemList.csv EF_<name> tokens to their STRUCT_EFFECT.cEffect ids
// (the same ids the instance refines use). Only effects the score model can represent
// are mapped. EF_WTYPE is included because some Huntress affects key off the
// equipped weapon type, but it still does not fold into CurrentScore. The purely
// visual/requirement ones (EF_CLASS/EF_GRID/EF_RANGE/EF_REGEN*/…) are ignored. The ids
// match ItemEffect.h. EF_SANC carries an item's refine level (the joias), consumed as a
// multiplier by the handler rather than a flat stat.
//
// EF_CRITICAL/EF_CRITICAL2 ARE score stats (Basedef.cpp:3209 derives MOB.Critical from
// them) — they were misfiled as visual here, which is why crit gear granted nothing
// (issue #102). Most crit lives in the catalog: the class body items and the armor sets
// carry EF_CRITICAL directly.
//
// EF_RESIST1..4/EF_RESISTALL (ItemEffect.h:106-111) are the same bug class (issue #211):
// they ARE score stats too (CMob.cpp:640-643 derives MOB.Resist[0..3] from them via
// BASE_GetMobAbility), so leaving them off this whitelist silently dropped every
// immunity/resist item's effect at parse time — the items looked correct in the catalog
// but granted nothing on the character.
//
// EF_MAGIC/EF_MAGICADD (ItemEffect.h:117,124-125) are the same bug class again (issue #223):
// Basedef.cpp:3194-3195 derives the caster's Magic score from BASE_GetMobAbility(EF_MAGIC)+
// BASE_GetMobAbility(EF_MAGICADD), so an "Ataque Mágico" item's bonus was silently dropped at
// parse time — the item looked correct in the catalog but granted no extra magic damage.
var efName = map[string]uint8{
	"EF_DAMAGE": 2, "EF_AC": 3, "EF_HP": 4, "EF_MP": 5,
	"EF_STR": 7, "EF_INT": 8, "EF_DEX": 9, "EF_CON": 10,
	"EF_SPECIAL1": 11, "EF_SPECIAL2": 12, "EF_SPECIAL3": 13, "EF_SPECIAL4": 14,
	"EF_SPECIALALL": 74,
	"EF_POS":        17, "EF_WTYPE": 21, "EF_CRITICAL": 42, "EF_SANC": 43,
	"EF_HPADD": 45, "EF_MPADD": 46,
	"EF_RESIST1": 49, "EF_RESIST2": 50, "EF_RESIST3": 51, "EF_RESIST4": 52, "EF_ACADD": 53, "EF_RESISTALL": 54,
	"EF_MAGIC":     60,
	"EF_DAMAGEADD": 67, "EF_MAGICADD": 68, "EF_HPADD2": 69, "EF_MPADD2": 70, "EF_CRITICAL2": 71,
	"EF_ITEMLEVEL": 87, "EF_MOBTYPE": 112, "EF_RUNSPEED": 29,
	// EF_ITEMTYPE is not a score stat either: it is read only by the combine
	// matchers (GetFunc.cpp:487 Agatha) as a recipe gate, exactly like EF_NOSANC
	// gates the refine path. Without it in this whitelist those gates read 0 for
	// every item and silently pass/fail the wrong way.
	"EF_ITEMTYPE": 113,
	// Refine gates (_MSG_UseItem.cpp dust path): EF_NOSANC marks an item that can
	// never be refined; the two incubation effects drive the mount-egg branch.
	"EF_NOSANC": 126, "EF_INCUBATE": 78, "EF_INCUDELAY": 84,
	// EF_KEYID (ItemEffect.h:96) is not a score stat either: a gate and its key both
	// carry it, and only in the catalog (757 Portão_dos_2_Castelos, 751
	// Emblema_do_Dragão, 451 Chave_da_Primeira_Porta…). Without it here every gate and
	// every key read EF_KEYID 0: LockCastleGatesBoot found no Castle Zakum gate, the
	// UpdateItem request never reached openCastleGate and the key was never asked for
	// nor consumed (issue #561, the #542 bug class again).
	"EF_KEYID": 39,
}

// BaseEffects returns item index → its score-relevant static effects, parsed from
// the trailing "EF_<name>,value" pairs of each ItemList row (the row's stEffect
// array). It scans for EF_ tokens anywhere in the row (robust to the exact column
// count) and reads the following column as the value.
func (l *ItemList) BaseEffects() map[int][]BaseEffect {
	out := make(map[int][]BaseEffect, len(l.items))
	for idx, e := range l.items {
		var effs []BaseEffect
		for i := 0; i+1 < len(e.Fields); i++ {
			id, ok := efName[strings.TrimSpace(e.Fields[i])]
			if !ok {
				continue
			}
			v, err := strconv.Atoi(strings.TrimSpace(e.Fields[i+1]))
			if err != nil {
				continue
			}
			effs = append(effs, BaseEffect{Eff: id, Val: int16(v)})
		}
		if len(effs) > 0 {
			out[idx] = effs
		}
	}
	return out
}

// Volatiles returns item index → its EF_VOLATILE value (the cValue of the EF_VOLATILE
// pair). On _MSG_UseItem the server classifies the action by this value: 0 = equippable,
// 64/65/66 = Divine 7/15/30d, 58 = Vigor, 1 = HP/MP potion, etc.
// (captura-wyd-affect-divina.md §B; note EF_VOLATILE the *id* is 38).
func (l *ItemList) Volatiles() map[int]int {
	out := make(map[int]int)
	for idx, e := range l.items {
		for i := 0; i+1 < len(e.Fields); i++ {
			if strings.TrimSpace(e.Fields[i]) == "EF_VOLATILE" {
				if v, err := strconv.Atoi(strings.TrimSpace(e.Fields[i+1])); err == nil {
					out[idx] = v
				}
				break
			}
		}
	}
	return out
}

// Ranges returns item index → its EF_RANGE value (the attack reach an equipped
// item grants). A mob's reach is the max EF_RANGE over its template's 16 equips
// (BASE_GetMobAbility → BASE_GetMaxAbility, Basedef.cpp:2415/2523); EF_RANGE is
// deliberately NOT in efName/BaseEffects — it isn't a score stat and must not
// fold into CurrentScore. Note EF_RANGE is exempt from the refine multiplier
// (Basedef.cpp:1854).
func (l *ItemList) Ranges() map[int]int16 {
	out := make(map[int]int16)
	for idx, e := range l.items {
		for i := 0; i+1 < len(e.Fields); i++ {
			if strings.TrimSpace(e.Fields[i]) == "EF_RANGE" {
				if v, err := strconv.Atoi(strings.TrimSpace(e.Fields[i+1])); err == nil {
					out[idx] = int16(v)
				}
				break
			}
		}
	}
	return out
}

// Grades returns item index → Grade (STRUCT_ITEMLIST.Grade — CSV column 8 per
// BASE_ReadItemListFile sscanf in Basedef.cpp:5718). UNVERIFIED against every row
// until content_test pins samples; used for grade-7 ExpBonus (+2 per piece).
func (l *ItemList) Grades() map[int]int {
	out := make(map[int]int)
	for idx, e := range l.items {
		if len(e.Fields) > 8 {
			if v, err := strconv.Atoi(strings.TrimSpace(e.Fields[8])); err == nil {
				out[idx] = v
			}
		}
	}
	return out
}

// Positions returns item index → nPos (STRUCT_ITEMLIST.nPos, the equip-slot class —
// CSV column 6). nPos drives the refine (+9) threshold bonuses: weapons 64/192 add
// +40 weapon damage, defense pieces 4/8/128 add +25 AC (captura §E). Confirmed by
// Garra (weapon) nPos=64 and potions nPos=0.
func (l *ItemList) Positions() map[int]int {
	out := make(map[int]int)
	for idx, e := range l.items {
		if len(e.Fields) > 6 {
			if v, err := strconv.Atoi(strings.TrimSpace(e.Fields[6])); err == nil {
				out[idx] = v
			}
		}
	}
	return out
}

// Uniques returns item index → nUnique (STRUCT_ITEMLIST.nUnique — CSV column 4,
// sscanf field `unique` in BASE_ReadItemListFile). nUnique in [41,50] marks the
// damage-jewel items whose EF_DAMAGEADD counts in the score (captura §B/E) and
// gates the base Anct combine recipe (GetMatchCombine, GetFunc.cpp:94).
func (l *ItemList) Uniques() map[int]int {
	out := make(map[int]int)
	for idx, e := range l.items {
		if len(e.Fields) > 4 {
			if v, err := strconv.Atoi(strings.TrimSpace(e.Fields[4])); err == nil {
				out[idx] = v
			}
		}
	}
	return out
}

// Extras returns item index → Extra (STRUCT_ITEMLIST.Extra — CSV column 7).
// Extra is the result-item base index used by the Anct combine (joia + Extra).
func (l *ItemList) Extras() map[int]int {
	out := make(map[int]int)
	for idx, e := range l.items {
		if len(e.Fields) > 7 {
			if v, err := strconv.Atoi(strings.TrimSpace(e.Fields[7])); err == nil {
				out[idx] = v
			}
		}
	}
	return out
}

// ItemReq is an item's equip requirement (STRUCT_ITEMLIST ReqLvl/Str/Int/Dex/Con).
// A zero value means no requirement.
type ItemReq struct {
	Lvl, Str, Int, Dex, Con int16
}

// Requirements returns item index → its equip requirement, parsed from the
// dot-separated 4th CSV column "ReqLvl.ReqStr.ReqInt.ReqDex.ReqCon" (the column
// order matches STRUCT_ITEMLIST, confirmed against warrior weapons: axes/swords
// put their STR requirement in the 2nd value). Items with no requirement are
// omitted.
func (l *ItemList) Requirements() map[int]ItemReq {
	out := make(map[int]ItemReq, len(l.items))
	for idx, e := range l.items {
		if len(e.Fields) < 4 {
			continue
		}
		parts := strings.Split(strings.TrimSpace(e.Fields[3]), ".")
		if len(parts) != 5 {
			continue
		}
		var v [5]int16
		ok := true
		for i, p := range parts {
			n, err := strconv.Atoi(strings.TrimSpace(p))
			if err != nil {
				ok = false
				break
			}
			v[i] = int16(n)
		}
		req := ItemReq{Lvl: v[0], Str: v[1], Int: v[2], Dex: v[3], Con: v[4]}
		if ok && req != (ItemReq{}) {
			out[idx] = req
		}
	}
	return out
}

// LoadItemList reads ItemList.csv (index,Name,...).
func LoadItemList(path string) (*ItemList, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("content: open ItemList: %w", err)
	}
	defer f.Close()
	return parseItemList(f)
}

func parseItemList(r io.Reader) (*ItemList, error) {
	l := &ItemList{items: make(map[int]ItemEntry)}
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64*1024), 1024*1024) // rows can be long
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		fields := strings.Split(line, ",")
		if len(fields) < 2 {
			continue
		}
		idx, err := strconv.Atoi(strings.TrimSpace(fields[0]))
		if err != nil {
			continue
		}
		l.items[idx] = ItemEntry{Index: idx, Name: strings.TrimSpace(fields[1]), Fields: fields}
	}
	return l, sc.Err()
}

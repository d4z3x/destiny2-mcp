package main

// review_weapons with a `weapon` name: instead of the whole-arsenal review, judge every owned copy of just that
// weapon and show the details (which perks it has, which list roll it satisfies, what is missing).

import (
	"fmt"
	"sort"
	"strings"
)

type weaponCopy struct {
	weaponPiece
	Verdict  string `json:"verdict"`
	Equipped bool   `json:"equipped,omitempty"`
	// ActivePerks are the perks currently selected; AllPerks is everything the copy can swap to (like DIM, a copy
	// counts as a god roll if the list's perks are all among its options).
	ActivePerks  []string `json:"active_perks,omitempty"`
	AllPerks     []string `json:"all_perks,omitempty"`
	MatchedRoll  []string `json:"matched_roll,omitempty"`
	MatchedNotes string   `json:"matched_notes,omitempty"`
	// ActiveIsGodRoll: for a god_roll copy, whether the perks selected right now already form that roll.
	ActiveIsGodRoll *bool `json:"active_is_god_roll,omitempty"`
}

type weaponLookup struct {
	Query    string         `json:"query"`
	Mode     string         `json:"mode"`
	Owned    []string       `json:"owned_weapons"`
	Copies   []weaponCopy   `json:"copies"`
	Summary  map[string]int `json:"summary"`
	Wishlist map[string]any `json:"wishlist"`
	Notes    []string       `json:"notes,omitempty"`
}

func knownPerkNames(idx *armorIndex, hashes []uint32) []string {
	var out []string
	seen := map[string]bool{}
	for _, h := range hashes {
		if _, ok := idx.Perks[h]; !ok {
			continue // not a weapon perk (shader, ornament, mod...)
		}
		if n := perkName(idx, h); !seen[n] {
			seen[n] = true
			out = append(out, n)
		}
	}
	return out
}

// lookupWeaponCopies judges every owned copy of the weapons matching query.
// describeCopy builds the detailed view of one weapon copy: its verdict, active and available perks, and the
// list roll it satisfies. w must already have been through judgeWeapon.
func describeCopy(w *weaponPiece, verdict string, idx *armorIndex) weaponCopy {
	c := weaponCopy{weaponPiece: *w, Verdict: verdict, Equipped: w.equipped}
	c.ActivePerks = knownPerkNames(idx, w.active)
	c.AllPerks = knownPerkNames(idx, w.allPlugs)
	if w.matched != nil {
		for _, p := range w.matched.perks {
			c.MatchedRoll = append(c.MatchedRoll, perkName(idx, p))
		}
		c.MatchedNotes = w.matched.notes
		active := map[uint64]bool{}
		for _, h := range w.active {
			active[perkKey(idx, h)] = true
		}
		ok := true
		for _, p := range w.matched.perks {
			if !active[perkKey(idx, p)] {
				ok = false
			}
		}
		c.ActiveIsGodRoll = &ok
	}
	return c
}

func lookupWeaponCopies(weapons []weaponPiece, wl *wishlist, idx *armorIndex, mode uint8, query string) weaponLookup {
	names := map[string]bool{}
	for _, w := range weapons {
		names[w.Name] = true
	}
	matched := map[string]bool{}
	for _, n := range matchNames(names, query) {
		matched[n] = true
	}
	byName := map[string][]uint32{}
	for h, d := range idx.Weapons {
		if _, ok := wl.rules[h]; ok {
			byName[d.Name] = append(byName[d.Name], h)
		}
	}
	res := weaponLookup{Query: query, Mode: map[uint8]string{0: "any", tagPvE: "pve", tagPvP: "pvp"}[mode],
		Owned: []string{}, Copies: []weaponCopy{}, Summary: map[string]int{}}
	for i := range weapons {
		w := &weapons[i]
		if !matched[w.Name] {
			continue
		}
		v := judgeWeapon(w, wl, idx, byName, mode)
		c := describeCopy(w, v, idx)
		res.Copies = append(res.Copies, c)
		res.Summary[v]++
	}
	rank := map[string]int{wvGod: 0, wvNotGod: 1, wvNotCovered: 2}
	sort.SliceStable(res.Copies, func(i, j int) bool {
		a, b := res.Copies[i], res.Copies[j]
		if rank[a.Verdict] != rank[b.Verdict] {
			return rank[a.Verdict] < rank[b.Verdict]
		}
		return a.Power > b.Power
	})
	for n := range matched {
		res.Owned = append(res.Owned, n)
	}
	sort.Strings(res.Owned)
	if len(res.Copies) == 0 {
		res.Notes = append(res.Notes, fmt.Sprintf("no weapon matching %q found in the vault, character inventories, Postmaster or equipped gear", query))
	}
	res.Notes = append(res.Notes,
		"Read-only: nothing was moved, locked or deleted.",
		"god_roll = the wish list has a roll whose perks are all among this copy's options. not_god_roll lists the perks the closest roll has that this copy lacks. not_covered = the list has no entry, which does not mean the roll is bad.",
		"active_perks are selected right now; all_perks includes every option the copy can swap to. active_is_god_roll=false on a god_roll copy means the roll is available but not currently selected.",
		"matched_by=name means the list entry was found by weapon name (a reissue with a different hash), so treat that verdict as lower confidence. Use find_god_rolls for the weapon's full list of rolls and where it drops.")
	res.Wishlist = map[string]any{"rolls": wl.lines, "weapons": len(wl.rules)}
	if strings.TrimSpace(query) == "" {
		res.Notes = append(res.Notes, "empty weapon name")
	}
	return res
}

package main

import "testing"

func copyPiece(hash uint32, loc string, power int, equipped bool, active, all []uint32) weaponPiece {
	w := weaponPiece{hash: hash, Name: "Gun", Location: loc, Power: power, InstanceID: loc, equipped: equipped,
		active: active, allPlugs: all, perks: map[uint64]bool{}}
	for _, p := range all {
		w.perks[perkKey(weaponIdx(), p)] = true
	}
	return w
}

func TestLookupWeaponCopies(t *testing.T) {
	idx := weaponIdx()
	other := copyPiece(500, "vault", 1, false, nil, nil)
	other.Name = "Other"
	wl := &wishlist{rules: map[uint32][]wlRule{100: {{perks: []uint32{1, 2}, notes: "pve pick"}}}}
	ws := []weaponPiece{
		copyPiece(100, "vault", 1800, false, []uint32{3}, []uint32{3, 1, 20}), // options include 1 and Enhanced 2, active is wrong
		copyPiece(100, "titan", 1810, true, []uint32{1, 2}, []uint32{1, 2}),   // equipped, active roll is the god roll
		copyPiece(100, "postmaster", 1790, false, []uint32{3}, []uint32{3}),   // not a god roll
		other,
	}
	r := lookupWeaponCopies(ws, wl, idx, 0, "gun")
	if len(r.Copies) != 3 || len(r.Owned) != 1 || r.Owned[0] != "Gun" {
		t.Fatalf("filter: %d copies, owned %v", len(r.Copies), r.Owned)
	}
	if r.Summary[wvGod] != 2 || r.Summary[wvNotGod] != 1 {
		t.Errorf("summary: %v", r.Summary)
	}
	// Sorted god first, then by power: the equipped 1810 copy leads.
	c0, c1, c2 := r.Copies[0], r.Copies[1], r.Copies[2]
	if c0.Location != "titan" || !c0.Equipped || c0.ActiveIsGodRoll == nil || !*c0.ActiveIsGodRoll || c0.MatchedNotes != "pve pick" {
		t.Errorf("equipped god copy: %+v", c0)
	}
	if c1.Location != "vault" || c1.ActiveIsGodRoll == nil || *c1.ActiveIsGodRoll {
		t.Errorf("vault copy has the roll available but not selected: %+v", c1)
	}
	if c2.Verdict != wvNotGod || len(c2.Missing) == 0 || c2.ActiveIsGodRoll != nil {
		t.Errorf("not god roll: %+v", c2)
	}
	if got := r.Copies[0].MatchedRoll; len(got) != 2 || got[0] != "Fluted Barrel" || got[1] != "Rampage" {
		t.Errorf("matched roll: %v", got)
	}
	// Unowned weapon: empty result with an explanation.
	if r := lookupWeaponCopies(ws, wl, idx, 0, "nothing"); len(r.Copies) != 0 || len(r.Notes) == 0 {
		t.Errorf("unowned: %+v", r)
	}
}

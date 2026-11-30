package main

import (
	"strings"
	"testing"
)

func TestFindGodRolls(t *testing.T) {
	idx := weaponIdx()
	idx.Weapons[100] = weaponDef{Name: "Gun", Sub: 9, Tier: "Legendary", Source: "Test Raid"}
	idx.Weapons[900] = weaponDef{Name: "Gun", Sub: 9, Tier: "Legendary", Source: "Test Raid"}
	idx.Weapons[600] = weaponDef{Name: "Gun Of Doom", Sub: 9, Tier: "Legendary"}
	wl, err := parseWishlist(strings.NewReader(strings.Join([]string{
		"dimwishlist:item=100&perks=1,2#notes:best pve|tags:pve",
		"dimwishlist:item=900&perks=1,20#notes:dupe via enhanced reissue|tags:pve", // same roll once names are compared
		"dimwishlist:item=900&perks=3|tags:pvp",
		"dimwishlist:item=100&perks=1",
	}, "\n")))
	if err != nil {
		t.Fatal(err)
	}

	// Exact, case-insensitive name: reissues merged, identical rolls collapsed, notes kept.
	r := findGodRolls(wl, idx, "gun", 0, 0, 0)
	if len(r.Matches) != 1 || r.Matches[0].Name != "Gun" {
		t.Fatalf("exact match should win over 'Gun Of Doom': %+v", r.Matches)
	}
	m := r.Matches[0]
	if m.TotalRolls != 3 || m.HashesMerged != 2 || m.NotCovered {
		t.Fatalf("rolls: %+v", m)
	}
	if got := strings.Join(m.Rolls[0].Perks, ","); got != "Fluted Barrel,Rampage" || m.Rolls[0].Notes != "best pve" || m.Rolls[0].Tags[0] != "pve" {
		t.Errorf("first roll: %+v", m.Rolls[0])
	}

	if len(m.DropsFrom) != 1 || m.DropsFrom[0] != "Test Raid" {
		t.Errorf("drops_from should be merged across reissues: %v", m.DropsFrom)
	}

	// Mode filter drops the PvP-only roll but keeps untagged ones.
	if m := findGodRolls(wl, idx, "Gun", tagPvE, 0, 0).Matches[0]; m.TotalRolls != 2 {
		t.Errorf("pve mode: %+v", m)
	}

	// Partial names: every word must appear; uncovered weapons are reported as such.
	r = findGodRolls(wl, idx, "doom gun", 0, 0, 0)
	if len(r.Matches) != 1 || r.Matches[0].Name != "Gun Of Doom" || !r.Matches[0].NotCovered {
		t.Errorf("partial/uncovered: %+v", r.Matches)
	}

	// Caps and unknown names.
	if m := findGodRolls(wl, idx, "Gun", 0, 0, 1).Matches[0]; len(m.Rolls) != 1 || m.TotalRolls != 3 {
		t.Errorf("max_rolls: %+v", m)
	}
	if r := findGodRolls(wl, idx, "nonexistent", 0, 0, 0); len(r.Matches) != 0 || len(r.Notes) == 0 {
		t.Errorf("unknown weapon: %+v", r)
	}
}

func TestCollectibleSources(t *testing.T) {
	src := `{"1":{"sourceString":"Source: Vault of Glass raid."},"2":{"sourceString":""},"3":{"sourceString":"Dares of Eternity"}}`
	m, err := parseCollectibleSources(strings.NewReader(src))
	if err != nil {
		t.Fatal(err)
	}
	if len(m) != 2 || m[1] != "Vault of Glass raid." || m[3] != "Dares of Eternity" {
		t.Fatalf("sources: %v", m)
	}
	ix, err := parseItemIndex(strings.NewReader(`{"10":{"displayProperties":{"name":"A"},"itemType":3,"collectibleHash":1,"displaySource":"Source: Fallback."}}`))
	if err != nil || ix.Weapons[10].Coll != 1 || ix.Weapons[10].Source != "Fallback." {
		t.Fatalf("weapon def: %+v %v", ix.Weapons[10], err)
	}
}

func TestFindGodRollsBySlot(t *testing.T) {
	idx := weaponIdx()
	idx.PerkCats = map[uint32]string{1: "barrels", 2: "frames", 3: "frames"}
	wl := &wishlist{rules: map[uint32][]wlRule{100: {
		{perks: []uint32{1, 3}},
		{perks: []uint32{1, 3}, tags: tagPvP},
		{perks: []uint32{1, 2}, notes: "curated"},
	}}}
	m := findGodRolls(wl, idx, "Gun", 0, 0, 0).Matches[0]
	if len(m.BySlot) != 2 || m.BySlot[0].Slot != "barrel" || m.BySlot[1].Slot != "trait" {
		t.Fatalf("slots/order: %+v", m.BySlot)
	}
	// Outlaw (3) is in two rolls, Rampage (2) in one: most frequent first.
	if tr := m.BySlot[1].Perks; len(tr) != 2 || tr[0] != "Outlaw" || tr[1] != "Rampage" {
		t.Errorf("trait: %+v", tr)
	}
	// The noted roll leads god_rolls and drives `highlighted`.
	if m.Rolls[0].Notes != "curated" || len(m.Rolls) != 3 {
		t.Errorf("noted roll should come first: %+v", m.Rolls)
	}
	if len(m.Highlighted) != 2 || m.Highlighted[1].Perks[0] != "Rampage" || len(m.Highlighted[1].Perks) != 1 {
		t.Errorf("highlighted: %+v", m.Highlighted)
	}
	// With the cap at 1, the curated roll is the one kept.
	if m := findGodRolls(wl, idx, "Gun", 0, 0, 1).Matches[0]; len(m.Rolls) != 1 || m.Rolls[0].Notes != "curated" {
		t.Errorf("cap keeps curated: %+v", m.Rolls)
	}
}

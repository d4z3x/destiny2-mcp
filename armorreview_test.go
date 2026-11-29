package main

import (
	"fmt"
	"testing"
)

func ap(slot, name, tier string, id string, equipped bool, v [6]int) armorPiece {
	p := mk(slot, name, tier, "titan", v)
	p.InstanceID, p.Equipped, p.Location, p.Power = id, equipped, "titan inventory", 550
	return p
}

func TestBeats(t *testing.T) {
	strong := ap("helmet", "A", "Legendary", "1", false, [6]int{10, 40, 20, 10, 10, 10})
	weak := ap("helmet", "B", "Legendary", "2", false, [6]int{10, 30, 20, 5, 10, 10})
	if !beats(strong, weak) || beats(weak, strong) {
		t.Error("strictly better in some stats and equal in the rest should win")
	}
	mixed := ap("helmet", "C", "Legendary", "3", false, [6]int{40, 0, 0, 0, 0, 0})
	if beats(strong, mixed) || beats(mixed, strong) {
		t.Error("a trade-off is not domination")
	}
	if beats(strong, ap("gauntlets", "D", "Legendary", "4", false, [6]int{0, 0, 0, 0, 0, 0})) {
		t.Error("different slots never compare")
	}
	exo := ap("helmet", "Exo", "Exotic", "5", false, [6]int{0, 10, 0, 0, 0, 0})
	if beats(strong, exo) || beats(exo, weak) {
		t.Error("exotics and non-exotics are not interchangeable")
	}
	exoOther := ap("helmet", "Other Exo", "Exotic", "6", false, [6]int{0, 5, 0, 0, 0, 0})
	exoSame := ap("helmet", "Exo", "Exotic", "7", false, [6]int{0, 5, 0, 0, 0, 0})
	if beats(exo, exoOther) {
		t.Error("different exotics are not interchangeable")
	}
	if !beats(exo, exoSame) {
		t.Error("the same exotic with better stats wins")
	}
}

func TestBeatsTieBreak(t *testing.T) {
	v := [6]int{10, 20, 30, 0, 0, 0}
	equipped := ap("helmet", "Same", "Legendary", "9", true, v)
	onChar := ap("helmet", "Same", "Legendary", "8", false, v)
	vault := ap("helmet", "Same", "Legendary", "7", false, v)
	vault.CharID, vault.Location = "", "vault"
	onChar.CharID = "C1"
	post := ap("helmet", "Same", "Legendary", "6", false, v)
	post.CharID, post.Postmaster = "C1", true
	if !beats(equipped, onChar) || !beats(onChar, vault) || !beats(vault, post) {
		t.Error("preference order: equipped > character > vault > postmaster")
	}
	a := ap("helmet", "Same", "Legendary", "100", false, v)
	b := ap("helmet", "Same", "Legendary", "200", false, v)
	if beats(a, b) == beats(b, a) {
		t.Error("exact duplicates must resolve to exactly one winner")
	}
}

// A full titan inventory: one strong piece per slot plus a helmet pool built so that one helmet is neither
// beaten by anything nor ever in a best set.
func TestReviewArmorVerdicts(t *testing.T) {
	var pieces []armorPiece
	for _, s := range []string{"gauntlets", "chest", "legs", "class_item"} {
		pieces = append(pieces, ap(s, "Plain "+s, "Legendary", "p-"+s, false, [6]int{20, 20, 20, 20, 20, 20}))
	}
	helmets := map[string][6]int{
		"base":      {0, 40, 0, 0, 0, 0},
		"str1":      {0, 0, 0, 0, 0, 30}, // best strength
		"str2":      {5, 0, 0, 0, 0, 25},
		"str3":      {10, 0, 0, 0, 0, 20},
		"int1":      {0, 0, 0, 0, 30, 0},
		"int2":      {0, 0, 5, 0, 25, 0},
		"int3":      {0, 0, 10, 0, 20, 0},
		"spare":     {0, 0, 0, 0, 5, 10}, // never the best at anything, not beaten by any single piece
		"dominated": {0, 30, 0, 0, 0, 0}, // beaten by base
	}
	for name, v := range helmets {
		pieces = append(pieces, ap("helmet", name, "Legendary", "h-"+name, false, v))
	}
	// A weak equipped helmet must still be kept.
	pieces = append(pieces, ap("helmet", "worn", "Legendary", "h-worn", true, [6]int{0, 1, 0, 0, 0, 0}))

	rev := reviewArmorPieces(pieces, "titan", 100)
	verdictOf := func(id string) string {
		for _, it := range rev.Dominated {
			if it.InstanceID == id {
				return "dominated"
			}
		}
		for _, it := range rev.Spare {
			if it.InstanceID == id {
				return "spare"
			}
		}
		return "keep"
	}
	for id, want := range map[string]string{
		"h-dominated": "dominated",
		"h-spare":     "spare",
		"h-base":      "keep",
		"h-str1":      "keep",
		"h-worn":      "keep", // equipped
	} {
		if got := verdictOf(id); got != want {
			t.Errorf("%s: got %s want %s", id, got, want)
		}
	}
	for _, it := range rev.Dominated {
		if it.InstanceID == "h-dominated" && it.BeatenBy == "" {
			t.Error("dominated pieces must say what beats them")
		}
	}
	s := rev.Summary["titan"]
	if s.Total != len(pieces) || s.Keep+s.Spare+s.Dominated != s.Total {
		t.Fatalf("summary doesn't add up: %+v (pieces %d)", s, len(pieces))
	}
	// Limit applies to the lists, not the counts.
	short := reviewArmorPieces(pieces, "titan", 1)
	if len(short.Dominated) > 1 || len(short.Spare) > 1 || short.Summary["titan"] != s {
		t.Errorf("limit: %+v", short)
	}
}

func TestPlanEquipRejectsPostmaster(t *testing.T) {
	ps := equipFixture()
	ps[5].Postmaster = true // "Lustrous Helm", id 20
	if _, err := planEquip(ps, "C1", "titan", []string{"20"}, nil); err == nil {
		t.Error("postmaster piece must be rejected for equip")
	}
	ps = equipFixture()
	ps[7].Postmaster = true // id 22, on C1 but in the Postmaster
	if _, err := planEquip(ps, "C1", "titan", []string{"20"}, []string{"22"}); err == nil {
		t.Error("postmaster piece must be rejected for vaulting")
	}
	_ = fmt.Sprint
}

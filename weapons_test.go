package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestParseItemIndexClassifiesAndGroupsPerks(t *testing.T) {
	src := `{
	 "10": {"displayProperties":{"name":"Hand Gun"},"itemType":3,"itemSubType":9,"inventory":{"tierTypeName":"Legendary"}},
	 "20": {"displayProperties":{"name":"Plate"},"itemType":2,"itemSubType":28,"classType":0,"inventory":{"tierTypeName":"Legendary"}},
	 "30": {"displayProperties":{"name":"Outlaw"},"itemType":19,"plug":{"plugCategoryIdentifier":"frames"}},
	 "31": {"displayProperties":{"name":"Outlaw"},"itemType":19,"plug":{"plugCategoryIdentifier":"frames"}},
	 "32": {"displayProperties":{"name":"Rampage"},"itemType":19,"plug":{"plugCategoryIdentifier":"frames"}},
	 "33": {"displayProperties":{"name":"Outlaw"},"itemType":19,"plug":{"plugCategoryIdentifier":"barrels"}},
	 "34": {"displayProperties":{"name":"Wave"},"itemType":19,"plug":{"plugCategoryIdentifier":"emote"}},
	 "35": {"displayProperties":{"name":"Super Mod"},"itemType":19,"plug":{"plugCategoryIdentifier":"enhancements.v2_legs"}}
	}`
	ix, err := parseItemIndex(strings.NewReader(src))
	if err != nil {
		t.Fatal(err)
	}
	if ix.Weapons[10].Name != "Hand Gun" || ix.Weapons[10].Sub != 9 || ix.Armor[20].Slot != 28 {
		t.Fatalf("weapons/armor: %+v %+v", ix.Weapons, ix.Armor)
	}
	// Same name + category = same class (base and Enhanced); different name or category = different class.
	if ix.Perks[30] == 0 || ix.Perks[30] != ix.Perks[31] {
		t.Errorf("Outlaw variants should share a class: %v", ix.Perks)
	}
	if ix.Perks[30] == ix.Perks[32] || ix.Perks[30] == ix.Perks[33] {
		t.Errorf("different perk/category must not share a class: %v", ix.Perks)
	}
	if _, ok := ix.Perks[34]; ok {
		t.Error("emotes are not perks")
	}
	if _, ok := ix.Perks[35]; ok {
		t.Error("dotted categories (armor/weapon mods) are not perks")
	}
}

func TestParseWishlist(t *testing.T) {
	src := strings.Join([]string{
		"title:Test list",
		"// a comment",
		"dimwishlist:item=100&perks=1,2",
		"dimwishlist:item=100&perks=1,3#notes:great roll|tags:pve,mkb",
		"dimwishlist:item=100&perks=4|tags:PvP",
		"dimwishlist:item=200",
		"dimwishlist:item=-69420&perks=1",
		"dimwishlist:item=300&perks=-5",
		"dimwishlist:item=abc&perks=1",
		"not a roll",
	}, "\n")
	wl, err := parseWishlist(strings.NewReader(src))
	if err != nil {
		t.Fatal(err)
	}
	if wl.lines != 4 || len(wl.rules) != 2 {
		t.Fatalf("lines=%d items=%d", wl.lines, len(wl.rules))
	}
	r := wl.rules[100]
	if len(r) != 3 || r[0].tags != 0 || r[1].tags != tagPvE || r[2].tags != tagPvP {
		t.Fatalf("rules for 100: %+v", r)
	}
	if len(wl.rules[200]) != 1 || len(wl.rules[200][0].perks) != 0 {
		t.Fatalf("item-only rule: %+v", wl.rules[200])
	}
}

func weaponIdx() *armorIndex {
	return &armorIndex{
		Weapons: map[uint32]weaponDef{
			100: {Name: "Gun", Sub: 9, Tier: "Legendary"},
			900: {Name: "Gun", Sub: 9, Tier: "Legendary"}, // reissue, different hash, same name
			500: {Name: "Other", Sub: 13, Tier: "Legendary"},
		},
		// plug 20 is the Enhanced version of plug 2; plug 3 is unrelated.
		Perks:     map[uint32]uint32{1: 1, 2: 2, 20: 2, 3: 3},
		PerkNames: map[uint32]string{1: "Fluted Barrel", 2: "Rampage", 3: "Outlaw"},
	}
}

func wpn(hash uint32, perks ...uint32) weaponPiece {
	w := weaponPiece{hash: hash, InstanceID: "x", perks: map[uint64]bool{}}
	for _, p := range perks {
		w.perks[perkKey(weaponIdx(), p)] = true
	}
	return w
}

func TestJudgeWeapon(t *testing.T) {
	idx := weaponIdx()
	wl := &wishlist{rules: map[uint32][]wlRule{
		100: {{perks: []uint32{1, 2}}, {perks: []uint32{3}, tags: tagPvP}},
	}}
	byName := map[string][]uint32{"Gun": {100}}

	w := wpn(100, 1, 20) // 20 is the Enhanced form of 2
	if v := judgeWeapon(&w, wl, idx, byName, 0); v != wvGod || w.Basis != "hash" {
		t.Errorf("enhanced perk should match: %s %s", v, w.Basis)
	}
	w = wpn(100, 1, 3)
	if v := judgeWeapon(&w, wl, idx, byName, 0); v != wvGod { // matches the PvP rule [3]
		t.Errorf("any-mode: %s", v)
	}
	if v := judgeWeapon(&w, wl, idx, byName, tagPvE); v != wvNotGod { // PvP-only rule excluded, [1,2] not met
		t.Errorf("pve mode must ignore the PvP rule: %s", v)
	}
	w = wpn(100, 1)
	if v := judgeWeapon(&w, wl, idx, byName, 0); v != wvNotGod {
		t.Errorf("missing perk: %s", v)
	}
	// The closest roll is [1,2]: it only lacks Rampage (the PvP roll [3] also lacks one, but comes later).
	if len(w.Missing) != 1 || w.Missing[0] != "Rampage" {
		t.Errorf("closest roll should explain what is missing: %v", w.Missing)
	}
	w = wpn(100, 1, 2)
	judgeWeapon(&w, wl, idx, byName, 0)
	if w.Missing != nil {
		t.Errorf("a god roll has nothing missing: %v", w.Missing)
	}
	// Reissue: no rules for hash 900, but a same-name weapon has them -> judged by name.
	w = wpn(900, 1, 2)
	if v := judgeWeapon(&w, wl, idx, byName, 0); v != wvGod || w.Basis != "name" {
		t.Errorf("name fallback: %s %s", v, w.Basis)
	}
	// No rules anywhere.
	w = wpn(500, 1, 2)
	if v := judgeWeapon(&w, wl, idx, byName, 0); v != wvNotCovered {
		t.Errorf("uncovered: %s", v)
	}
	// Only PvP rules and a PvE query: not covered for that mode.
	wl2 := &wishlist{rules: map[uint32][]wlRule{100: {{perks: []uint32{1}, tags: tagPvP}}}}
	w = wpn(100, 1)
	if v := judgeWeapon(&w, wl2, idx, byName, tagPvE); v != wvNotCovered {
		t.Errorf("mode with no rules: %s", v)
	}
	// An item-only rule means any roll is wanted.
	wl3 := &wishlist{rules: map[uint32][]wlRule{100: {{}}}}
	w = wpn(100)
	if v := judgeWeapon(&w, wl3, idx, byName, 0); v != wvGod {
		t.Errorf("item-only rule: %s", v)
	}
}

func TestGatherWeaponsAndReview(t *testing.T) {
	js := `{"Response":{
	 "profileInventory":{"data":{"items":[{"itemHash":100,"itemInstanceId":"1","bucketHash":138197802}]}},
	 "characterInventories":{"data":{"c1":{"items":[{"itemHash":100,"itemInstanceId":"2","bucketHash":215593132},
	                                              {"itemHash":500,"itemInstanceId":"4","bucketHash":1498876634}]}}},
	 "characterEquipment":{"data":{"c1":{"items":[{"itemHash":100,"itemInstanceId":"3","bucketHash":1498876634}]}}},
	 "characters":{"data":{"c1":{"classType":0}}},
	 "itemComponents":{
	  "instances":{"data":{"1":{"primaryStat":{"value":500}}}},
	  "sockets":{"data":{"1":{"sockets":[{"plugHash":1},{"plugHash":0}]},"2":{"sockets":[{"plugHash":1}]},"3":{"sockets":[{"plugHash":1}]}}},
	  "reusablePlugs":{"data":{"1":{"plugs":{"0":[{"plugItemHash":20}]}}}}}}}`
	var p profileResp
	if err := json.Unmarshal([]byte(js), &p); err != nil {
		t.Fatal(err)
	}
	idx := weaponIdx()
	ws := gatherWeapons(&p, idx)
	if len(ws) != 4 {
		t.Fatalf("weapons: %d", len(ws))
	}
	by := map[string]weaponPiece{}
	for _, w := range ws {
		by[w.InstanceID] = w
	}
	if by["1"].Location != "vault" || by["1"].Power != 500 || by["1"].Type != "hand cannon" {
		t.Errorf("vault weapon: %+v", by["1"])
	}
	if by["2"].Location != "titan postmaster" || !by["2"].postmaster {
		t.Errorf("postmaster weapon: %+v", by["2"])
	}
	if !by["3"].equipped || by["3"].Location != "titan equipped" {
		t.Errorf("equipped weapon: %+v", by["3"])
	}
	// Vault weapon has perk 1 (socket) and the Enhanced 2 (reusable plug).
	if !by["1"].perks[perkKey(idx, 1)] || !by["1"].perks[perkKey(idx, 2)] {
		t.Errorf("perks: %v", by["1"].perks)
	}

	wl := &wishlist{lines: 1, rules: map[uint32][]wlRule{100: {{perks: []uint32{1, 2}}}}}
	rev := reviewWeaponPieces(ws, wl, idx, 0, 100)
	if rev.Summary[wvGod] != 1 || rev.Summary[wvNotGod] != 1 || rev.Summary[wvNotCovered] != 1 {
		t.Fatalf("summary should exclude equipped weapons: %v", rev.Summary)
	}
	// The equipped weapon (instance 3, perk 1 only) is judged and listed with its details, not hidden.
	if len(rev.Equipped) != 1 || rev.Equipped[0].InstanceID != "3" || !rev.Equipped[0].Equipped {
		t.Fatalf("equipped list: %+v", rev.Equipped)
	}
	if rev.Equipped[0].Verdict != wvNotGod || rev.EquippedSummary[wvNotGod] != 1 {
		t.Fatalf("equipped verdict: %+v / %v", rev.Equipped[0], rev.EquippedSummary)
	}
	if len(rev.Equipped[0].ActivePerks) == 0 {
		t.Errorf("equipped weapon should show its active perks: %+v", rev.Equipped[0])
	}
	for _, w := range rev.NotGod {
		if w.equipped {
			t.Error("equipped weapons must not appear in the review lists")
		}
	}
	if len(rev.NotGod) != 1 || rev.NotGod[0].InstanceID != "2" || rev.NotGod[0].Location != "titan postmaster" {
		t.Fatalf("not god: %+v", rev.NotGod)
	}
	if len(rev.Uncovered) != 1 || rev.Uncovered[0].Name != "Other" {
		t.Fatalf("uncovered: %+v", rev.Uncovered)
	}
	if rev.ByPlace["titan postmaster"][wvNotGod] != 1 {
		t.Errorf("by location: %v", rev.ByPlace)
	}
}

func TestLoadWishlistLocalAndRemoteCache(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("BUNGIE_CACHE_DIR", dir)
	list := "dimwishlist:item=100&perks=1,2\ndimwishlist:item=100&perks=3\n"

	// Local file path.
	local := filepath.Join(dir, "mine.txt")
	if err := os.WriteFile(local, []byte(list), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("BUNGIE_WISHLIST_URL", local)
	c := &Client{}
	wl, src, err := c.loadWishlist(t.Context(), false)
	if err != nil || wl.lines != 2 || src != local {
		t.Fatalf("local: %v %v %s", err, wl, src)
	}

	// Remote URL: downloaded once, then served from the on-disk cache.
	var hits int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&hits, 1)
		_, _ = w.Write([]byte(list))
	}))
	defer srv.Close()
	t.Setenv("BUNGIE_WISHLIST_URL", srv.URL+"/list.txt")
	c2 := &Client{}
	if _, _, err := c2.loadWishlist(t.Context(), false); err != nil {
		t.Fatal(err)
	}
	c3 := &Client{} // a fresh process still finds the disk cache
	if _, _, err := c3.loadWishlist(t.Context(), false); err != nil {
		t.Fatal(err)
	}
	if atomic.LoadInt32(&hits) != 1 {
		t.Fatalf("expected 1 download, got %d", hits)
	}
	if _, _, err := c3.loadWishlist(t.Context(), true); err != nil || atomic.LoadInt32(&hits) != 2 {
		t.Fatalf("refresh should re-download: hits=%d err=%v", hits, err)
	}
	// Stale cache is used if the refresh fails.
	srv.Close()
	old := time.Now().Add(-48 * time.Hour)
	_ = os.Chtimes(wishlistCachePath(srv.URL+"/list.txt"), old, old)
	c4 := &Client{}
	if wl, _, err := c4.loadWishlist(t.Context(), false); err != nil || wl.lines != 2 {
		t.Fatalf("stale fallback: %v", err)
	}
}

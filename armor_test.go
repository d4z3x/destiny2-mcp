package main

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestParseArmorIndexKeepsOnlyArmor(t *testing.T) {
	src := `{
	 "100": {"displayProperties":{"name":"Hand Cannon"},"itemType":3,"itemSubType":9,"classType":3,"inventory":{"tierTypeName":"Legendary"}},
	 "200": {"displayProperties":{"name":"Plate Helm"},"itemType":2,"itemSubType":26,"classType":0,"inventory":{"tierTypeName":"Legendary"}},
	 "300": {"displayProperties":{"name":"Cloak"},"itemType":2,"itemSubType":30,"classType":1,"inventory":{"tierTypeName":"Exotic"}},
	 "bad": {"itemType":2}
	}`
	idx, err := parseArmorIndex(strings.NewReader(src))
	if err != nil {
		t.Fatal(err)
	}
	if len(idx) != 2 || idx[200].Name != "Plate Helm" || idx[200].Slot != 26 || idx[300].Tier != "Exotic" {
		t.Fatalf("index: %+v", idx)
	}
	if _, err := parseArmorIndex(strings.NewReader(`[1,2]`)); err == nil {
		t.Error("non-object should fail")
	}
}

// stat hashes: mobility 2996146975, resilience 392767087, recovery 1943323491,
// discipline 1735777505, intellect 144602215, strength 4244567218
func stats(mob, res, rec, dis, intl, str int) string {
	b, _ := json.Marshal(map[string]any{"stats": map[string]any{
		"2996146975": map[string]int{"value": mob}, "392767087": map[string]int{"value": res},
		"1943323491": map[string]int{"value": rec}, "1735777505": map[string]int{"value": dis},
		"144602215": map[string]int{"value": intl}, "4244567218": map[string]int{"value": str},
	}})
	return string(b)
}

func testProfile(t *testing.T) *profileResp {
	t.Helper()
	js := `{"Response":{
	 "profileInventory":{"privacy":2,"data":{"items":[
	    {"itemHash":200,"itemInstanceId":"1"},{"itemHash":200,"itemInstanceId":"2"},
	    {"itemHash":300,"itemInstanceId":"3"},{"itemHash":100,"itemInstanceId":"9"}]}},
	 "characterInventories":{"privacy":2,"data":{"c1":{"items":[{"itemHash":200,"itemInstanceId":"4"}]}}},
	 "characterEquipment":{"data":{"c1":{"items":[{"itemHash":300,"itemInstanceId":"5"},{"itemHash":300,"itemInstanceId":"5"}]}}},
	 "characters":{"data":{"c1":{"classType":0}}},
	 "itemComponents":{
	  "instances":{"data":{"1":{"primaryStat":{"value":550}}}},
	  "stats":{"data":{
	    "1":` + stats(10, 25, 10, 10, 10, 10) + `,
	    "2":` + stats(30, 5, 30, 5, 30, 5) + `,
	    "3":` + stats(1, 2, 3, 4, 5, 6) + `,
	    "4":` + stats(20, 20, 20, 20, 20, 20) + `,
	    "5":` + stats(8, 8, 8, 8, 8, 8) + `,
	    "9":` + stats(1, 1, 1, 1, 1, 1) + `}}}}}`
	var p profileResp
	if err := json.Unmarshal([]byte(js), &p); err != nil {
		t.Fatal(err)
	}
	return &p
}

var testIdx = map[uint32]armorDef{
	200: {Name: "Plate Helm", Class: 0, Slot: 26, Tier: "Legendary"},
	300: {Name: "Cloak", Class: 1, Slot: 30, Tier: "Exotic"},
}

func TestCollectArmorFiltersSortsDedupes(t *testing.T) {
	p := testProfile(t)

	// Unfiltered: weapon (100) ignored, duplicate equipped instance "5" counted once => 5 armor pieces.
	all := collectArmor(p, testIdx, armorQuery{})
	if all.TotalArmor != 5 || all.Matching != 5 || len(all.Items) != 5 {
		t.Fatalf("all: %+v", all)
	}
	if all.Items[0].InstanceID != "4" || all.Items[0].Total != 120 { // highest total first
		t.Fatalf("sort by total: %+v", all.Items[0])
	}
	if all.Items[0].Location != "titan inventory" {
		t.Errorf("location: %q", all.Items[0].Location)
	}
	for _, it := range all.Items {
		if it.InstanceID == "5" && it.Location != "titan equipped" {
			t.Errorf("equipped location: %q", it.Location)
		}
	}

	// Resilience >= 20, Titan only: instances 1 (25) and 4 (20); class filter drops the Hunter cloaks.
	r := collectArmor(p, testIdx, armorQuery{Class: "titan", Min: map[string]int{"resilience": 20}, SortBy: "resilience"})
	if r.Matching != 2 || r.Items[0].InstanceID != "1" || r.Items[0].Power != 550 || r.Items[1].InstanceID != "4" {
		t.Fatalf("resilience filter: %+v", r)
	}

	// Slot + tier + min_total.
	r = collectArmor(p, testIdx, armorQuery{Slot: "class_item", Tier: "exotic", Min: map[string]int{"total": 40}})
	if r.Matching != 1 || r.Items[0].InstanceID != "5" || r.Items[0].Class != "hunter" {
		t.Fatalf("slot/tier: %+v", r)
	}

	// Limit.
	if r = collectArmor(p, testIdx, armorQuery{Limit: 2}); r.Returned != 2 || r.Matching != 5 {
		t.Fatalf("limit: %+v", r)
	}
}

func TestCollectArmorNotesPrivateVault(t *testing.T) {
	var p profileResp
	_ = json.Unmarshal([]byte(`{"Response":{"profileInventory":{"privacy":2},"characterInventories":{"privacy":2},
	  "characterEquipment":{"data":{"c1":{"items":[{"itemHash":200,"itemInstanceId":"1"}]}}},
	  "itemComponents":{"stats":{"data":{"1":`+stats(1, 2, 3, 4, 5, 6)+`}}}}}`), &p)
	r := collectArmor(&p, testIdx, armorQuery{})
	if len(r.Notes) != 2 || r.TotalArmor != 1 {
		t.Fatalf("notes: %+v", r)
	}
}

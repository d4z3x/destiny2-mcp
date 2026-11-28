package main

import "testing"

func TestToolsBuildPathsAndRejectBadInput(t *testing.T) {
	ts := tools()
	if len(ts) != 18 {
		t.Fatalf("want 18 tools, got %d", len(ts))
	}
	by := map[string]handler{}
	for _, x := range ts {
		by[x.t.Name] = x.h
	}

	path, q, err := by["get_destiny_profile"](args{"membershipType": 3.0, "membershipId": "4611686018"})
	if err != nil || path != "/Destiny2/3/Profile/4611686018/" || q.Get("components") != "100,200" {
		t.Fatalf("profile: %q %v %v", path, q, err)
	}
	path, q, err = by["get_activity_history"](args{"membershipType": 3.0, "membershipId": "1", "characterId": "2", "mode": 5.0})
	if err != nil || path != "/Destiny2/3/Account/1/Character/2/Stats/Activities/" || q.Get("count") != "25" || q.Get("mode") != "5" {
		t.Fatalf("activities: %q %v %v", path, q, err)
	}
	path, q, err = by["search_destiny_player_by_bungie_name"](args{"membershipType": -1.0, "displayName": "a b", "displayNameCode": 7218.0})
	if err != nil || path != "/Destiny2/SearchDestinyPlayerByBungieName/-1/" || q.Get("displayNameCode") != "7218" {
		t.Fatalf("bungie name: %q %v %v", path, q, err)
	}

	bad := []struct {
		tool string
		a    args
	}{
		{"get_destiny_profile", args{"membershipType": 3.0, "membershipId": "../../x"}},
		{"get_destiny_profile", args{"membershipType": 3.5, "membershipId": "1"}},
		{"get_destiny_profile", args{"membershipId": "1"}},
		{"get_destiny_profile", args{"membershipType": 3.0, "membershipId": "1", "components": []any{"x"}}},
		{"get_destiny_entity_definition", args{"entityType": "A/../B", "hashIdentifier": 1.0}},
		{"get_post_game_carnage_report", args{"activityId": "1?x=y"}},
	}
	for _, b := range bad {
		if _, _, err := by[b.tool](b.a); err == nil {
			t.Errorf("%s %v: expected error", b.tool, b.a)
		}
	}
}

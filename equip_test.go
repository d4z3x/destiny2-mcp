package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func piece(slot, name, tier, class, id, charID string, equipped bool, power int, res int) armorPiece {
	p := mk(slot, name, tier, class, [6]int{0, res, 0, 0, 0, 0})
	p.InstanceID, p.CharID, p.Equipped, p.Power = id, charID, equipped, power
	p.ItemHash = uint32(len(id)) * 1000
	return p
}

// Titan character C1 wears: Loreley (exotic helmet), plain gauntlets/chest/legs/class item.
func equipFixture() []armorPiece {
	return []armorPiece{
		piece("helmet", "Loreley", "Exotic", "titan", "10", "C1", true, 550, 31),
		piece("gauntlets", "Cyber Gauntlets", "Legendary", "titan", "11", "C1", true, 550, 20),
		piece("chest", "Cyber Plate", "Legendary", "titan", "12", "C1", true, 550, 20),
		piece("legs", "Cyber Greaves", "Legendary", "titan", "13", "C1", true, 550, 20),
		piece("class_item", "Cyber Mark", "Legendary", "titan", "14", "C1", true, 550, 20),
		piece("helmet", "Lustrous Helm", "Legendary", "titan", "20", "", false, 550, 40),       // vault
		piece("gauntlets", "Pyrogale", "Exotic", "titan", "21", "", false, 354, 15),            // vault, exotic
		piece("legs", "Ferropotent Greaves", "Legendary", "titan", "22", "C1", false, 550, 30), // on character, not equipped
		piece("chest", "Hunter Plate", "Legendary", "hunter", "30", "", false, 550, 10),        // wrong class
		piece("chest", "Other Char Plate", "Legendary", "titan", "31", "C2", false, 550, 10),   // different character
		piece("class_item", "Any Mark", "Legendary", "any", "32", "", false, 550, 5),           // class-agnostic, vault
	}
}

func TestPlanEquipHappyPath(t *testing.T) {
	plan, err := planEquip(equipFixture(), "C1", "titan", []string{"20", "21", "22"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	// Vault pieces move; the one already on the character does not.
	if len(plan.toTransfer) != 2 || plan.toTransfer[0].InstanceID != "20" || plan.toTransfer[1].InstanceID != "21" {
		t.Fatalf("transfers: %+v", plan.Transfers)
	}
	if len(plan.toEquip) != 3 {
		t.Fatalf("equip: %d", len(plan.toEquip))
	}
	// Replaced pieces are reported and returned as undo IDs (helmet, gauntlets, legs).
	if got := strings.Join(plan.UndoItemIDs, ","); got != "10,11,13" {
		t.Fatalf("undo ids: %s", got)
	}
	// Final stats: Lustrous 40 + Pyrogale 15 + Cyber Plate 20 + Ferropotent 30 + Cyber Mark 20 = 125 resilience.
	if plan.FinalStats["resilience"] != 125 {
		t.Fatalf("final resilience %d", plan.FinalStats["resilience"])
	}
	// Power = (550+354+550+550+550)/5.
	if plan.FinalPower != 510 {
		t.Fatalf("final power %d", plan.FinalPower)
	}
}

func TestPlanEquipValidation(t *testing.T) {
	cases := []struct {
		name string
		ids  []string
		want string
	}{
		{"unknown item", []string{"999"}, "not an armor piece"},
		{"wrong class", []string{"30"}, "not titan"},
		{"other character", []string{"31"}, "different character"},
		{"two in a slot", []string{"20", "10"}, "both helmet"},
		{"second exotic", []string{"21"}, "2 exotics"}, // Loreley stays equipped, Pyrogale is exotic too
		{"none", nil, "1 to 5"},
		{"too many", []string{"20", "21", "22", "12", "14", "32"}, "1 to 5"},
	}
	for _, c := range cases {
		if _, err := planEquip(equipFixture(), "C1", "titan", c.ids, nil); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: err=%v, want %q", c.name, err, c.want)
		}
	}
	// Replacing the exotic helmet in the same request makes an exotic gauntlet legal.
	if _, err := planEquip(equipFixture(), "C1", "titan", []string{"20", "21"}, nil); err != nil {
		t.Errorf("swap exotic: %v", err)
	}
	// Class-agnostic pieces are allowed.
	if _, err := planEquip(equipFixture(), "C1", "titan", []string{"32"}, nil); err != nil {
		t.Errorf("class-agnostic: %v", err)
	}
}

func TestPlanEquipAlreadyEquipped(t *testing.T) {
	plan, err := planEquip(equipFixture(), "C1", "titan", []string{"11"}, nil)
	if err != nil || len(plan.toEquip) != 0 || len(plan.AlreadyEquipped) != 1 || len(plan.UndoItemIDs) != 0 {
		t.Fatalf("already equipped: %+v %v", plan, err)
	}
}

type reqLog struct {
	mu    sync.Mutex
	paths []string
	body  []map[string]any
}

func fakeActions(t *testing.T, log *reqLog, transferFail string, equipStatuses map[string]int) *Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		var m map[string]any
		_ = json.Unmarshal(b, &m)
		log.mu.Lock()
		log.paths = append(log.paths, r.Method+" "+r.URL.Path)
		log.body = append(log.body, m)
		log.mu.Unlock()
		switch {
		case strings.HasSuffix(r.URL.Path, "/TransferItem/"):
			if id, _ := m["itemId"].(string); id == transferFail {
				_, _ = w.Write([]byte(`{"ErrorCode":1656,"Message":"DestinyNoRoomInDestination"}`))
				return
			}
			_, _ = w.Write([]byte(`{"ErrorCode":1,"Message":"Ok","Response":1}`))
		case strings.HasSuffix(r.URL.Path, "/EquipItems/"):
			var results []map[string]any
			for _, id := range m["itemIds"].([]any) {
				st := 1
				if v, ok := equipStatuses[id.(string)]; ok {
					st = v
				}
				results = append(results, map[string]any{"itemInstanceId": id, "equipStatus": st})
			}
			out, _ := json.Marshal(map[string]any{"ErrorCode": 1, "Message": "Ok", "Response": map[string]any{"equipResults": results}})
			_, _ = w.Write(out)
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
		}
	}))
	t.Cleanup(srv.Close)
	return &Client{key: "k", http: srv.Client(), lim: &limiter{max: 1000, window: time.Second}, base: srv.URL}
}

func TestRunEquipOrderAndBodies(t *testing.T) {
	var log reqLog
	c := fakeActions(t, &log, "", map[string]int{"22": 1623})
	plan, err := planEquip(equipFixture(), "C1", "titan", []string{"20", "21", "22"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	res, err := c.runEquip(context.Background(), 2, plan)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"POST /Destiny2/Actions/Items/TransferItem/", "POST /Destiny2/Actions/Items/TransferItem/", "POST /Destiny2/Actions/Items/EquipItems/"}
	if strings.Join(log.paths, "|") != strings.Join(want, "|") {
		t.Fatalf("calls: %v", log.paths)
	}
	tb := log.body[0]
	if tb["itemId"] != "20" || tb["characterId"] != "C1" || tb["transferToVault"] != false || tb["membershipType"] != 2.0 || tb["stackSize"] != 1.0 {
		t.Fatalf("transfer body: %v", tb)
	}
	eb := log.body[2]
	if ids, _ := json.Marshal(eb["itemIds"]); string(ids) != `["20","21","22"]` || eb["characterId"] != "C1" {
		t.Fatalf("equip body: %v", eb)
	}
	if !res.Executed || len(res.Transferred) != 2 || len(res.EquipResults) != 3 {
		t.Fatalf("result: %+v", res)
	}
	// Item 22 reports a non-success status and is flagged.
	bad := 0
	for _, o := range res.EquipResults {
		if !o.OK {
			bad++
			if o.Name != "Ferropotent Greaves" || o.Status != 1623 {
				t.Errorf("outcome: %+v", o)
			}
		}
	}
	if bad != 1 || len(res.Notes) != 1 {
		t.Fatalf("expected one flagged piece: %+v", res)
	}
}

func TestRunEquipStopsWhenTransferFails(t *testing.T) {
	var log reqLog
	c := fakeActions(t, &log, "21", nil)
	plan, _ := planEquip(equipFixture(), "C1", "titan", []string{"20", "21"}, nil)
	res, err := c.runEquip(context.Background(), 2, plan)
	if err != nil {
		t.Fatal(err)
	}
	if res.Executed || len(res.Transferred) != 1 || len(res.Notes) != 1 || !strings.Contains(res.Notes[0], "Pyrogale") {
		t.Fatalf("result: %+v", res)
	}
	for _, p := range log.paths {
		if strings.HasSuffix(p, "/EquipItems/") {
			t.Fatal("must not equip after a failed transfer")
		}
	}
}

func TestDefaultClass(t *testing.T) {
	t.Setenv("BUNGIE_DEFAULT_CLASS", " Titan ")
	if defaultClass() != "titan" {
		t.Error("should normalise")
	}
	t.Setenv("BUNGIE_DEFAULT_CLASS", "banana")
	if defaultClass() != "" {
		t.Error("invalid value should be ignored")
	}
	t.Setenv("BUNGIE_DEFAULT_CLASS", "")
	if defaultClass() != "" {
		t.Error("unset should be empty")
	}
}

func TestPlanEquipVaultFirstValidation(t *testing.T) {
	plan, err := planEquip(equipFixture(), "C1", "titan", []string{"20"}, []string{"22"})
	if err != nil || len(plan.toVault) != 1 || plan.toVault[0].InstanceID != "22" || len(plan.SendToVault) != 1 {
		t.Fatalf("vault plan: %+v %v", plan, err)
	}
	cases := []struct {
		name  string
		ids   []string
		vault []string
		want  string
	}{
		{"equipped piece", []string{"20"}, []string{"11"}, "equipped"},
		{"already in vault", []string{"20"}, []string{"21"}, "not in that character"},
		{"other character", []string{"20"}, []string{"31"}, "not in that character"},
		{"unknown", []string{"20"}, []string{"999"}, "not an armor piece"},
		{"also being equipped", []string{"22"}, []string{"22"}, "also in item_ids"},
	}
	for _, c := range cases {
		if _, err := planEquip(equipFixture(), "C1", "titan", c.ids, c.vault); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: err=%v, want %q", c.name, err, c.want)
		}
	}
}

func TestRunEquipSendsToVaultBeforeTransfers(t *testing.T) {
	var log reqLog
	c := fakeActions(t, &log, "", nil)
	plan, err := planEquip(equipFixture(), "C1", "titan", []string{"20"}, []string{"22"})
	if err != nil {
		t.Fatal(err)
	}
	res, err := c.runEquip(context.Background(), 2, plan)
	if err != nil {
		t.Fatal(err)
	}
	if len(log.paths) != 3 || !strings.HasSuffix(log.paths[0], "/TransferItem/") || !strings.HasSuffix(log.paths[2], "/EquipItems/") {
		t.Fatalf("calls: %v", log.paths)
	}
	if log.body[0]["itemId"] != "22" || log.body[0]["transferToVault"] != true {
		t.Fatalf("first call must send item 22 to the vault: %v", log.body[0])
	}
	if log.body[1]["itemId"] != "20" || log.body[1]["transferToVault"] != false {
		t.Fatalf("second call must bring item 20 out: %v", log.body[1])
	}
	if len(res.SentToVault) != 1 || !res.Executed {
		t.Fatalf("result: %+v", res)
	}
}

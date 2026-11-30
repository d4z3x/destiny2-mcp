package main

// list_armor: one call that returns every armor piece (vault, character inventories, equipped) with
// its six stats, filtered and sorted server-side. Item names/classes/slots come from Bungie's manifest
// (DestinyInventoryItemDefinition), reduced to an armor-only index and cached on disk.

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

const (
	siteURL        = "https://www.bungie.net"
	contentPrefix  = "/common/destiny2_content/json/"
	armorItemType  = 2
	indexFreshness = 24 * time.Hour
)

// Classic stat names. In-game (Armor 3.0) these read: mobility=Weapons, resilience=Health,
// recovery=Class, discipline=Grenade, intellect=Super, strength=Melee.
var statNames = []struct{ name, hash string }{
	{"mobility", "2996146975"}, {"resilience", "392767087"}, {"recovery", "1943323491"},
	{"discipline", "1735777505"}, {"intellect", "144602215"}, {"strength", "4244567218"},
}

var slotNames = map[int]string{26: "helmet", 27: "gauntlets", 28: "chest", 29: "legs", 30: "class_item"}
var classNames = map[int]string{0: "titan", 1: "hunter", 2: "warlock"}

type armorDef struct {
	Name  string `json:"n"`
	Class int    `json:"c"`
	Slot  int    `json:"s"`
	Tier  string `json:"t"`
}

// indexFormat is bumped when the cached index gains fields, so an older cache is rebuilt.
const indexFormat = 5

type armorIndex struct {
	Format    int                  `json:"format"`
	Version   string               `json:"version"`
	Built     time.Time            `json:"built"`
	Items     map[uint32]armorDef  `json:"items"`
	Weapons   map[uint32]weaponDef `json:"weapons,omitempty"`
	Perks     map[uint32]uint32    `json:"perks,omitempty"`      // plug hash -> equivalence class (same name + category)
	PerkNames map[uint32]string    `json:"perk_names,omitempty"` // equivalence class -> perk name
	PerkCats  map[uint32]string    `json:"perk_cats,omitempty"`  // equivalence class -> plug category (the slot)
}

func cacheFile() string {
	dir := os.Getenv("BUNGIE_CACHE_DIR")
	if dir == "" {
		if d, err := os.UserCacheDir(); err == nil {
			dir = filepath.Join(d, "destiny2-mcp")
		} else {
			dir = filepath.Join(os.TempDir(), "destiny2-mcp")
		}
	}
	return filepath.Join(dir, "armor-index.json")
}

func loadArmorIndex(path string) *armorIndex {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var ix armorIndex
	if json.Unmarshal(b, &ix) != nil || len(ix.Items) == 0 || ix.Format < indexFormat {
		return nil
	}
	return &ix
}

func saveArmorIndex(path string, ix *armorIndex) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	b, _ := json.Marshal(ix)
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// armorIndex returns the cached armor index, rebuilding it from the manifest when the game's
// manifest version changed (checked at most once per 24h) or when refresh is set.
func (c *Client) armorIndex(ctx context.Context, refresh bool) (*armorIndex, error) {
	c.idxMu.Lock()
	defer c.idxMu.Unlock()
	path := cacheFile()
	if c.idx == nil && !refresh {
		c.idx = loadArmorIndex(path)
	}
	if c.idx != nil && !refresh && time.Since(c.idx.Built) < indexFreshness {
		return c.idx, nil
	}
	data, err := c.raw(ctx, "/Destiny2/Manifest/", nil, nil)
	if err != nil {
		if c.idx != nil {
			return c.idx, nil // stale beats nothing
		}
		return nil, err
	}
	var mf struct {
		Response struct {
			Version string `json:"version"`
			Paths   map[string]struct {
				Items        string `json:"DestinyInventoryItemDefinition"`
				Collectibles string `json:"DestinyCollectibleDefinition"`
			} `json:"jsonWorldComponentContentPaths"`
		} `json:"Response"`
	}
	if err := json.Unmarshal(data, &mf); err != nil {
		return nil, fmt.Errorf("manifest: %w", err)
	}
	if c.idx != nil && !refresh && c.idx.Version == mf.Response.Version {
		c.idx.Built = time.Now()
		_ = saveArmorIndex(path, c.idx)
		return c.idx, nil
	}
	p := mf.Response.Paths["en"].Items
	if !strings.HasPrefix(p, contentPrefix) || strings.Contains(p, "..") {
		return nil, fmt.Errorf("manifest: unexpected item definition path %q", p)
	}
	req, err := http.NewRequestWithContext(ctx, "GET", siteURL+p, nil)
	if err != nil {
		return nil, err
	}
	dl := &http.Client{Timeout: 10 * time.Minute}
	resp, err := dl.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("manifest download: HTTP %d", resp.StatusCode)
	}
	parsed, err := parseItemIndex(io.LimitReader(resp.Body, 1<<30))
	if err != nil {
		return nil, fmt.Errorf("manifest parse: %w", err)
	}
	if len(parsed.Armor) == 0 {
		return nil, fmt.Errorf("manifest parse: no armor found")
	}
	// Drop sources live in the (much smaller) collectible definitions. Best effort: without them weapons just
	// have no source text.
	if cp := mf.Response.Paths["en"].Collectibles; strings.HasPrefix(cp, contentPrefix) && !strings.Contains(cp, "..") {
		if src, err := c.fetchCollectibleSources(ctx, cp); err != nil {
			fmt.Fprintln(os.Stderr, "warning: drop sources unavailable:", err)
		} else {
			for h, w := range parsed.Weapons {
				if s := src[w.Coll]; s != "" {
					w.Source = s
				}
				w.Coll = 0
				parsed.Weapons[h] = w
			}
		}
	}
	c.idx = &armorIndex{Format: indexFormat, Version: mf.Response.Version, Built: time.Now(),
		Items: parsed.Armor, Weapons: parsed.Weapons, Perks: parsed.Perks, PerkNames: parsed.PerkNames, PerkCats: parsed.PerkCats}
	if err := saveArmorIndex(path, c.idx); err != nil {
		fmt.Fprintln(os.Stderr, "warning: cannot cache armor index:", err)
	}
	return c.idx, nil
}

func (c *Client) fetchCollectibleSources(ctx context.Context, path string) (map[uint32]string, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", siteURL+path, nil)
	if err != nil {
		return nil, err
	}
	resp, err := (&http.Client{Timeout: 5 * time.Minute}).Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return parseCollectibleSources(io.LimitReader(resp.Body, 512<<20))
}

// ---- profile parsing and filtering (pure, unit-tested) ----

type invItem struct {
	ItemHash   uint32 `json:"itemHash"`
	InstanceID string `json:"itemInstanceId"`
	BucketHash uint32 `json:"bucketHash"`
}
type itemList struct {
	Items []invItem `json:"items"`
}

type profileResp struct {
	Response struct {
		ProfileInventory struct {
			Privacy int      `json:"privacy"`
			Data    itemList `json:"data"`
		} `json:"profileInventory"`
		CharacterInventories struct {
			Privacy int                 `json:"privacy"`
			Data    map[string]itemList `json:"data"`
		} `json:"characterInventories"`
		CharacterEquipment struct {
			Data map[string]itemList `json:"data"`
		} `json:"characterEquipment"`
		Characters struct {
			Data map[string]struct {
				ClassType int `json:"classType"`
			} `json:"data"`
		} `json:"characters"`
		ItemComponents struct {
			Instances struct {
				Data map[string]struct {
					PrimaryStat *struct {
						Value int `json:"value"`
					} `json:"primaryStat"`
				} `json:"data"`
			} `json:"instances"`
			Stats struct {
				Data map[string]struct {
					Stats map[string]struct {
						Value int `json:"value"`
					} `json:"stats"`
				} `json:"data"`
			} `json:"stats"`
			Sockets struct {
				Data map[string]struct {
					Sockets []struct {
						PlugHash uint32 `json:"plugHash"`
					} `json:"sockets"`
				} `json:"data"`
			} `json:"sockets"`
			ReusablePlugs struct {
				Data map[string]struct {
					Plugs map[string][]struct {
						PlugItemHash uint32 `json:"plugItemHash"`
					} `json:"plugs"`
				} `json:"data"`
			} `json:"reusablePlugs"`
		} `json:"itemComponents"`
	} `json:"Response"`
}

type armorQuery struct {
	Class, Slot, Tier, SortBy string
	Min                       map[string]int // stat name or "total"
	Limit                     int
}

type armorPiece struct {
	Name       string         `json:"name"`
	Class      string         `json:"class"`
	Slot       string         `json:"slot"`
	Tier       string         `json:"tier"`
	Location   string         `json:"location"`
	Power      int            `json:"power,omitempty"`
	InstanceID string         `json:"instanceId"`
	Stats      map[string]int `json:"stats"`
	Total      int            `json:"total"`

	// Used by equip_armor; not part of the JSON output.
	ItemHash   uint32 `json:"-"`
	CharID     string `json:"-"` // "" = vault
	Equipped   bool   `json:"-"`
	Postmaster bool   `json:"-"` // in the Postmaster (Lost Items); can't be equipped until pulled out
}

type armorResult struct {
	TotalArmor int          `json:"total_armor"`
	Matching   int          `json:"matching"`
	Returned   int          `json:"returned"`
	Notes      []string     `json:"notes,omitempty"`
	Items      []armorPiece `json:"items"`
}

// gatherArmor returns every armor piece that has stats (de-duplicated), plus privacy notes.
func gatherArmor(p *profileResp, idx map[uint32]armorDef) ([]armorPiece, []string) {
	r := &p.Response
	all := listSources(p)

	var notes []string
	if len(r.ProfileInventory.Data.Items) == 0 && r.ProfileInventory.Privacy == 2 {
		notes = append(notes, "vault is private: sign in with `destiny2-mcp auth` to include it")
	}
	if len(r.CharacterInventories.Data) == 0 && r.CharacterInventories.Privacy == 2 {
		notes = append(notes, "character inventories are private: sign in with `destiny2-mcp auth` to include them")
	}

	seen := map[string]bool{}
	var pieces []armorPiece
	for _, s := range all {
		def, ok := idx[s.it.ItemHash]
		if !ok || s.it.InstanceID == "" || seen[s.it.InstanceID] {
			continue
		}
		sb, ok := r.ItemComponents.Stats.Data[s.it.InstanceID]
		if !ok {
			continue
		}
		seen[s.it.InstanceID] = true
		pc := armorPiece{Name: def.Name, Tier: def.Tier, Location: s.loc, InstanceID: s.it.InstanceID,
			Stats: map[string]int{}, Class: "any", Slot: slotNames[def.Slot],
			ItemHash: s.it.ItemHash, CharID: s.cid, Equipped: s.equipped, Postmaster: s.postmaster}
		if n, ok := classNames[def.Class]; ok {
			pc.Class = n
		}
		for _, st := range statNames {
			v := sb.Stats[st.hash].Value
			pc.Stats[st.name] = v
			pc.Total += v
		}
		if in, ok := r.ItemComponents.Instances.Data[s.it.InstanceID]; ok && in.PrimaryStat != nil {
			pc.Power = in.PrimaryStat.Value
		}
		pieces = append(pieces, pc)
	}
	return pieces, notes
}

func collectArmor(p *profileResp, idx map[uint32]armorDef, q armorQuery) armorResult {
	pieces, notes := gatherArmor(p, idx)
	res := armorResult{TotalArmor: len(pieces), Notes: notes}
	var out []armorPiece
	for _, pc := range pieces {
		if q.Class != "" && pc.Class != q.Class && pc.Class != "any" {
			continue
		}
		if q.Slot != "" && pc.Slot != q.Slot {
			continue
		}
		if q.Tier != "" && !strings.EqualFold(pc.Tier, q.Tier) {
			continue
		}
		pass := true
		for name, min := range q.Min {
			v := pc.Total
			if name != "total" {
				v = pc.Stats[name]
			}
			if v < min {
				pass = false
				break
			}
		}
		if pass {
			out = append(out, pc)
		}
	}
	key := q.SortBy
	if key == "" {
		key = "total"
	}
	val := func(p armorPiece) int {
		if key == "total" {
			return p.Total
		}
		return p.Stats[key]
	}
	sort.SliceStable(out, func(i, j int) bool {
		if vi, vj := val(out[i]), val(out[j]); vi != vj {
			return vi > vj
		}
		if out[i].Total != out[j].Total {
			return out[i].Total > out[j].Total
		}
		return out[i].Name < out[j].Name
	})
	res.Matching = len(out)
	lim := q.Limit
	if lim <= 0 {
		lim = 25
	}
	if lim > 200 {
		lim = 200
	}
	if len(out) > lim {
		out = out[:lim]
	}
	res.Items = out
	res.Returned = len(out)
	return res
}

func (c *Client) listArmor(ctx context.Context, mt int64, mid string, q armorQuery, refresh bool, extraNotes ...string) (string, error) {
	idx, err := c.armorIndex(ctx, refresh)
	if err != nil {
		return "", err
	}
	p, err := c.fetchProfileForArmor(ctx, mt, mid)
	if err != nil {
		return "", err
	}
	res := collectArmor(p, idx.Items, q)
	res.Notes = append(extraNotes, res.Notes...)
	return marshalCompact(res), nil
}

// fetchProfileForArmor loads vault, character inventories, equipment, characters, instances and stats.
func (c *Client) fetchProfileForArmor(ctx context.Context, mt int64, mid string) (*profileResp, error) {
	return c.fetchProfile(ctx, mt, mid, "102,200,201,205,300,304")
}

// fetchProfile loads the given profile components (comma-separated) into profileResp.
func (c *Client) fetchProfile(ctx context.Context, mt int64, mid, components string) (*profileResp, error) {
	data, err := c.raw(ctx, fmt.Sprintf("/Destiny2/%d/Profile/%s/", mt, mid),
		url.Values{"components": {components}}, nil)
	if err != nil {
		return nil, err
	}
	var p profileResp
	if err := json.Unmarshal(data, &p); err != nil {
		return nil, fmt.Errorf("profile: %w", err)
	}
	return &p, nil
}

func marshalCompact(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func armorTool(c *Client) (mcp.Tool, server.ToolHandlerFunc) {
	opts := []mcp.ToolOption{
		mcp.WithDescription("List a player's armor (vault, character inventories and equipped) with its six stats, filtered and sorted server-side. " +
			"Vault and unequipped gear require OAuth sign-in (see get_auth_status). Stat names are the classic ones; in-game (Armor 3.0) they are: " +
			"mobility=Weapons, resilience=Health, recovery=Class, discipline=Grenade, intellect=Super, strength=Melee. Use this instead of many get_destiny_item calls."),
		optMT, optMID,
		mcp.WithString("class", mcp.Enum("titan", "hunter", "warlock", "all"), mcp.Description("Only this class's armor (class-agnostic pieces always match). Defaults to the server's configured main class if one is set; use 'all' for every class")),
		mcp.WithString("slot", mcp.Enum("helmet", "gauntlets", "chest", "legs", "class_item"), mcp.Description("Only this armor slot")),
		mcp.WithString("tier", mcp.Description("Rarity, e.g. Legendary or Exotic")),
		mcp.WithString("sort_by", mcp.Description("'total' (default) or a stat name: mobility, resilience, recovery, discipline, intellect, strength")),
		mcp.WithNumber("limit", mcp.Description("Max pieces to return (default 25, max 200)")),
		mcp.WithBoolean("refresh", mcp.Description("Force re-download of the item definitions (normally cached for 24h)")),
		mcp.WithNumber("min_total", mcp.Description("Minimum total of the six stats")),
	}
	for _, st := range statNames {
		opts = append(opts, mcp.WithNumber("min_"+st.name, mcp.Description("Minimum "+st.name)))
	}
	h := func(ctx context.Context, r mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		a := args(r.GetArguments())
		fail := func(err error) (*mcp.CallToolResult, error) { return mcp.NewToolResultError(err.Error()), nil }
		redirect := c.redirectPrimary(ctx, a)
		mt, mid, _, err := acct(a, false)
		if err != nil {
			return fail(err)
		}
		q := armorQuery{Min: map[string]int{}}
		str := func(k string) string { s, _ := a[k].(string); return strings.ToLower(strings.TrimSpace(s)) }
		q.Class, q.Slot, q.Tier, q.SortBy = str("class"), str("slot"), str("tier"), str("sort_by")
		if q.Class == "" {
			q.Class = defaultClass() // BUNGIE_DEFAULT_CLASS; pass class "all" to see every class
		}
		if q.Class == "all" {
			q.Class = ""
		}
		if q.Class != "" && q.Class != "titan" && q.Class != "hunter" && q.Class != "warlock" {
			return fail(fmt.Errorf("class must be titan, hunter, warlock or all"))
		}
		okSlot := q.Slot == ""
		for _, n := range slotNames {
			okSlot = okSlot || n == q.Slot
		}
		if !okSlot {
			return fail(fmt.Errorf("slot must be helmet, gauntlets, chest, legs or class_item"))
		}
		if q.SortBy != "" && q.SortBy != "total" {
			ok := false
			for _, st := range statNames {
				ok = ok || st.name == q.SortBy
			}
			if !ok {
				return fail(fmt.Errorf("sort_by must be total or one of the six stat names"))
			}
		}
		for _, name := range append([]string{"total"}, func() []string {
			var n []string
			for _, st := range statNames {
				n = append(n, st.name)
			}
			return n
		}()...) {
			v, ok, err := a.num("min_" + name)
			if err != nil {
				return fail(err)
			}
			if ok {
				q.Min[name] = int(v)
			}
		}
		if v, ok, err := a.num("limit"); err != nil {
			return fail(err)
		} else if ok {
			q.Limit = int(v)
		}
		refresh, _ := a["refresh"].(bool)
		var extra []string
		if redirect != "" {
			extra = append(extra, redirect)
		}
		out, err := c.listArmor(ctx, mt, mid, q, refresh, extra...)
		if err != nil {
			return fail(err)
		}
		return mcp.NewToolResultText(out), nil
	}
	return mcp.NewTool("list_armor", opts...), h
}

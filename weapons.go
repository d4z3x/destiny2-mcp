package main

// review_weapons: compare every owned weapon (vault, character inventories, Postmaster, equipped) with a
// DIM wish list and report which rolls are on the list ("god rolls") and which are not.
//
// Perks are compared by equivalence class (same name + category), so a base perk, its Enhanced version and
// older reissues all count as the same perk. A weapon's perks are everything in its sockets plus every
// option it can swap to, like DIM. Weapons the list doesn't cover are reported separately, since "not on the
// list" is not the same as "bad roll".

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

type weaponPiece struct {
	Name       string `json:"name"`
	Type       string `json:"type"`
	Tier       string `json:"tier"`
	Location   string `json:"location"`
	Power      int    `json:"power,omitempty"`
	InstanceID string `json:"instanceId"`
	Basis      string `json:"matched_by,omitempty"` // how the list was found: "hash" or "name"
	// Missing lists the perks the closest list roll has that this weapon lacks (only for not_god_roll).
	Missing []string `json:"closest_roll_missing,omitempty"`

	hash       uint32
	matched    *wlRule  // the list roll a god_roll copy satisfies
	active     []uint32 // plugs currently selected on the weapon
	allPlugs   []uint32 // selected plugs plus every option the weapon can swap to
	equipped   bool
	postmaster bool
	perks      map[uint64]bool
}

func perkKey(idx *armorIndex, h uint32) uint64 {
	if id, ok := idx.Perks[h]; ok {
		return uint64(id)
	}
	return 1<<40 | uint64(h) // unknown plug: compare by exact hash
}

// gatherWeapons lists every weapon with its perk set.
func gatherWeapons(p *profileResp, idx *armorIndex) []weaponPiece {
	ic := &p.Response.ItemComponents
	seen := map[string]bool{}
	var out []weaponPiece
	for _, s := range listSources(p) {
		def, ok := idx.Weapons[s.it.ItemHash]
		if !ok || s.it.InstanceID == "" || seen[s.it.InstanceID] {
			continue
		}
		seen[s.it.InstanceID] = true
		w := weaponPiece{Name: def.Name, Type: weaponTypeName(def.Sub), Tier: def.Tier, Location: s.loc,
			InstanceID: s.it.InstanceID, hash: s.it.ItemHash, equipped: s.equipped, postmaster: s.postmaster,
			perks: map[uint64]bool{}}
		if in, ok := ic.Instances.Data[s.it.InstanceID]; ok && in.PrimaryStat != nil {
			w.Power = in.PrimaryStat.Value
		}
		for _, sk := range ic.Sockets.Data[s.it.InstanceID].Sockets {
			if sk.PlugHash != 0 {
				w.active = append(w.active, sk.PlugHash)
				w.allPlugs = append(w.allPlugs, sk.PlugHash)
				w.perks[perkKey(idx, sk.PlugHash)] = true
			}
		}
		for _, plugs := range ic.ReusablePlugs.Data[s.it.InstanceID].Plugs {
			for _, pl := range plugs {
				if pl.PlugItemHash != 0 {
					w.allPlugs = append(w.allPlugs, pl.PlugItemHash)
					w.perks[perkKey(idx, pl.PlugItemHash)] = true
				}
			}
		}
		out = append(out, w)
	}
	return out
}

const (
	wvGod        = "god_roll"
	wvNotGod     = "not_god_roll"
	wvNotCovered = "not_covered"
)

// judgeWeapon decides one weapon's verdict. mode is 0 (any), tagPvE or tagPvP.
func judgeWeapon(w *weaponPiece, wl *wishlist, idx *armorIndex, byName map[string][]uint32, mode uint8) string {
	rules, basis := wl.rules[w.hash], "hash"
	if len(rules) == 0 {
		// Reissued weapons get new hashes; fall back to other weapons with the same name.
		def := idx.Weapons[w.hash]
		for _, h := range byName[def.Name] {
			if h != w.hash {
				rules = append(rules, wl.rules[h]...)
			}
		}
		basis = "name"
	}
	var applicable []wlRule
	for _, r := range rules {
		if mode == 0 || r.tags == 0 || r.tags&mode != 0 {
			applicable = append(applicable, r)
		}
	}
	if len(applicable) == 0 {
		return wvNotCovered
	}
	w.Basis = basis
	best := -1
	for _, r := range applicable {
		var missing []string
		for _, ph := range r.perks {
			if !w.perks[perkKey(idx, ph)] {
				missing = append(missing, perkName(idx, ph))
			}
		}
		if len(missing) == 0 {
			w.Missing = nil
			rr := r
			w.matched = &rr
			return wvGod
		}
		if best < 0 || len(missing) < best {
			best, w.Missing = len(missing), missing
		}
	}
	return wvNotGod
}

func perkName(idx *armorIndex, h uint32) string {
	if id, ok := idx.Perks[h]; ok {
		if n := idx.PerkNames[id]; n != "" {
			return n
		}
	}
	return fmt.Sprintf("perk %d", h)
}

type uncoveredGroup struct {
	Name      string   `json:"name"`
	Type      string   `json:"type"`
	Count     int      `json:"count"`
	Locations []string `json:"locations"`
}

type weaponReview struct {
	Wishlist map[string]any            `json:"wishlist"`
	Summary  map[string]int            `json:"summary"`
	ByPlace  map[string]map[string]int `json:"by_location"`
	// Equipped weapons are judged and listed separately, with their perks; they are not part of Summary or
	// the review lists, which are about what you might dismantle.
	EquippedSummary map[string]int   `json:"equipped_summary,omitempty"`
	Equipped        []weaponCopy     `json:"equipped,omitempty"`
	NotGod          []weaponPiece    `json:"not_god_roll,omitempty"`
	Uncovered       []uncoveredGroup `json:"not_covered,omitempty"`
	Notes           []string         `json:"notes,omitempty"`
}

func reviewWeaponPieces(weapons []weaponPiece, wl *wishlist, idx *armorIndex, mode uint8, limit int) weaponReview {
	if limit <= 0 {
		limit = 100
	}
	byName := map[string][]uint32{}
	for h, d := range idx.Weapons {
		if _, ok := wl.rules[h]; ok {
			byName[d.Name] = append(byName[d.Name], h)
		}
	}
	rev := weaponReview{Summary: map[string]int{}, ByPlace: map[string]map[string]int{}}
	groups := map[string]*uncoveredGroup{}
	for i := range weapons {
		w := &weapons[i]
		v := judgeWeapon(w, wl, idx, byName, mode)
		place := w.Location
		if rev.ByPlace[place] == nil {
			rev.ByPlace[place] = map[string]int{}
		}
		rev.ByPlace[place][v]++
		if w.equipped {
			if rev.EquippedSummary == nil {
				rev.EquippedSummary = map[string]int{}
			}
			rev.EquippedSummary[v]++
			rev.Equipped = append(rev.Equipped, describeCopy(w, v, idx))
			continue
		}
		rev.Summary[v]++
		switch v {
		case wvNotGod:
			rev.NotGod = append(rev.NotGod, *w)
		case wvNotCovered:
			g := groups[w.Name]
			if g == nil {
				g = &uncoveredGroup{Name: w.Name, Type: w.Type}
				groups[w.Name] = g
			}
			g.Count++
			g.Locations = append(g.Locations, w.Location)
		}
	}
	sort.Slice(rev.NotGod, func(i, j int) bool {
		a, b := rev.NotGod[i], rev.NotGod[j]
		if a.Name != b.Name {
			return a.Name < b.Name
		}
		return a.InstanceID < b.InstanceID
	})
	for _, g := range groups {
		sort.Strings(g.Locations)
		rev.Uncovered = append(rev.Uncovered, *g)
	}
	sort.Slice(rev.Uncovered, func(i, j int) bool { return rev.Uncovered[i].Name < rev.Uncovered[j].Name })
	if len(rev.NotGod) > limit {
		rev.Notes = append(rev.Notes, fmt.Sprintf("showing %d of %d not_god_roll weapons", limit, len(rev.NotGod)))
		rev.NotGod = rev.NotGod[:limit]
	}
	if len(rev.Uncovered) > limit {
		rev.Notes = append(rev.Notes, fmt.Sprintf("showing %d of %d weapon names the list doesn't cover", limit, len(rev.Uncovered)))
		rev.Uncovered = rev.Uncovered[:limit]
	}
	modeName := map[uint8]string{0: "any", tagPvE: "pve", tagPvP: "pvp"}[mode]
	rev.Wishlist = map[string]any{"rolls": wl.lines, "weapons": len(wl.rules), "mode": modeName}
	rev.Notes = append(rev.Notes,
		"Read-only: nothing was moved, locked or deleted. Equipped weapons are judged and listed under `equipped` (with their perks); they are not counted in `summary` or the review lists.",
		"On a god_roll weapon, active_is_god_roll=false means the roll is available among its options but not currently selected.",
		"not_god_roll = the list covers this weapon but not this roll. not_covered = the list has no entry, which does not mean the roll is bad.",
		"matched_by=name means the list entry was found by weapon name (a reissue with a different hash), so treat that verdict as lower confidence.",
		"DIM does this natively with a wish list loaded: search `is:weapon -is:wishlist -is:wishlistunknown` (not on list) or `is:wishlistunknown` (not covered).")
	return rev
}

func (c *Client) reviewWeapons(ctx context.Context, mt int64, mid string, mode uint8, limit int, weapon string, refresh, refreshList bool, extra ...string) (string, error) {
	idx, err := c.armorIndex(ctx, refresh)
	if err != nil {
		return "", err
	}
	if len(idx.Weapons) == 0 {
		return "", fmt.Errorf("the item index has no weapons; retry with refresh=true")
	}
	wl, src, err := c.loadWishlist(ctx, refreshList)
	if err != nil {
		return "", err
	}
	p, err := c.fetchProfile(ctx, mt, mid, "102,200,201,205,300,305,310")
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(weapon) != "" {
		look := lookupWeaponCopies(gatherWeapons(p, idx), wl, idx, mode, weapon)
		look.Wishlist["source"] = src
		look.Notes = append(extra, look.Notes...)
		if len(p.Response.ProfileInventory.Data.Items) == 0 && p.Response.ProfileInventory.Privacy == 2 {
			look.Notes = append(look.Notes, "vault is private: sign in with `destiny2-mcp auth` to include it")
		}
		return marshalCompact(look), nil
	}
	rev := reviewWeaponPieces(gatherWeapons(p, idx), wl, idx, mode, limit)
	rev.Wishlist["source"] = src
	rev.Notes = append(extra, rev.Notes...)
	if len(p.Response.ProfileInventory.Data.Items) == 0 && p.Response.ProfileInventory.Privacy == 2 {
		rev.Notes = append(rev.Notes, "vault is private: sign in with `destiny2-mcp auth` to include it")
	}
	return marshalCompact(rev), nil
}

func reviewWeaponsTool(c *Client) (mcp.Tool, server.ToolHandlerFunc) {
	t := mcp.NewTool("review_weapons",
		mcp.WithDescription("Compare every weapon (vault, character inventories, Postmaster, equipped) with a DIM wish list of community god rolls "+
			"(default: Choosy Voltron; override with BUNGIE_WISHLIST_URL) and report which rolls are not god rolls, for the user to review. "+
			"Read-only: it never moves, locks or deletes anything. 'not_god_roll' = the list covers the weapon but not this roll; "+
			"'not_covered' = the list has no entry for the weapon (not necessarily bad). Equipped weapons are not judged."),
		optMT, optMID,
		mcp.WithString("mode", mcp.Enum("any", "pve", "pvp"), mcp.Description("Count only PvE or PvP rolls as god rolls (default any)")),
		mcp.WithString("weapon", mcp.Description("Only look at this weapon (e.g. \"Pluperfect\"): judges every owned copy, equipped ones included, and shows each copy's perks, the list roll it satisfies or the perks it lacks. Partial names work.")),
		mcp.WithNumber("limit", mcp.Description("Max weapons listed per category (default 100)")),
		mcp.WithBoolean("refresh", mcp.Description("Force re-download of the item definitions")),
		mcp.WithBoolean("refresh_wishlist", mcp.Description("Force re-download of the wish list (normally cached 24h)")),
	)
	h := func(ctx context.Context, r mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		a := args(r.GetArguments())
		fail := func(err error) (*mcp.CallToolResult, error) { return mcp.NewToolResultError(err.Error()), nil }
		var extra []string
		if n := c.redirectPrimary(ctx, a); n != "" {
			extra = append(extra, n)
		}
		mt, mid, _, err := acct(a, false)
		if err != nil {
			return fail(err)
		}
		var mode uint8
		switch m, _ := a["mode"].(string); strings.ToLower(strings.TrimSpace(m)) {
		case "", "any":
		case "pve":
			mode = tagPvE
		case "pvp":
			mode = tagPvP
		default:
			return fail(fmt.Errorf("mode must be any, pve or pvp"))
		}
		limit := 0
		if v, ok, err := a.num("limit"); err != nil {
			return fail(err)
		} else if ok {
			limit = int(v)
		}
		refresh, _ := a["refresh"].(bool)
		refreshList, _ := a["refresh_wishlist"].(bool)
		weapon, _ := a["weapon"].(string)
		out, err := c.reviewWeapons(ctx, mt, mid, mode, limit, weapon, refresh, refreshList, extra...)
		if err != nil {
			return fail(err)
		}
		return mcp.NewToolResultText(out), nil
	}
	return t, h
}

package main

// find_god_rolls: look up the community god rolls for a weapon by name. Unlike review_weapons this needs no
// account, vault or sign-in: it reads only the DIM wish list and the weapon definitions.

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

type godRoll struct {
	Perks []string `json:"perks"`
	Tags  []string `json:"tags,omitempty"` // pve / pvp; empty = recommended for both
	Notes string   `json:"notes,omitempty"`
}

type slotOptions struct {
	Slot  string   `json:"slot"`
	Perks []string `json:"perks"` // most frequently listed first
}

// slotLabel turns a plug category identifier into a readable slot name.
func slotLabel(cat string) string {
	switch cat {
	case "frames":
		return "trait"
	case "origins":
		return "origin trait"
	case "":
		return "other"
	}
	return strings.TrimSuffix(cat, "s")
}

var slotRank = map[string]int{"barrel": 1, "blade": 1, "bowstring": 1, "tube": 1, "magazine": 2, "battery": 2, "arrow": 2,
	"scope": 3, "guard": 3, "grip": 3, "haft": 3, "stock": 4, "trait": 5, "origin trait": 6}

// slotsOf groups the perks of the given rolls by slot. rollSlots[i][j] is the slot of rolls[i].Perks[j].
func slotsOf(rolls []godRoll, rollSlots [][]string) []slotOptions {
	count := map[string]map[string]int{}
	for i, r := range rolls {
		for j, p := range r.Perks {
			s := rollSlots[i][j]
			if count[s] == nil {
				count[s] = map[string]int{}
			}
			count[s][p]++
		}
	}
	var out []slotOptions
	for s, perks := range count {
		o := slotOptions{Slot: s}
		for p := range perks {
			o.Perks = append(o.Perks, p)
		}
		sort.Slice(o.Perks, func(a, b int) bool {
			if na, nb := perks[o.Perks[a]], perks[o.Perks[b]]; na != nb {
				return na > nb
			}
			return o.Perks[a] < o.Perks[b]
		})
		out = append(out, o)
	}
	rank := func(s string) int {
		if r, ok := slotRank[s]; ok {
			return r
		}
		return 9
	}
	sort.Slice(out, func(a, b int) bool {
		if ra, rb := rank(out[a].Slot), rank(out[b].Slot); ra != rb {
			return ra < rb
		}
		return out[a].Slot < out[b].Slot
	})
	return out
}

type godRollWeapon struct {
	Name       string   `json:"name"`
	Type       string   `json:"type"`
	Tier       string   `json:"tier,omitempty"`
	DropsFrom  []string `json:"drops_from,omitempty"` // activity / destination text from the game's collection data
	TotalRolls int      `json:"total_rolls"`
	// Highlighted: perks from rolls the list author annotated with notes (the curated picks), per slot.
	Highlighted  []slotOptions `json:"highlighted,omitempty"`
	BySlot       []slotOptions `json:"by_slot,omitempty"` // every perk the list accepts per slot, over all rolls
	Rolls        []godRoll     `json:"god_rolls,omitempty"`
	NotCovered   bool          `json:"not_covered,omitempty"`
	HashesMerged int           `json:"versions,omitempty"` // reissues of the weapon that share this name
}

type godRollResult struct {
	Query    string          `json:"query"`
	Mode     string          `json:"mode"`
	Matches  []godRollWeapon `json:"matches"`
	Wishlist map[string]any  `json:"wishlist"`
	Notes    []string        `json:"notes,omitempty"`
}

func tagNames(t uint8) []string {
	var out []string
	if t&tagPvE != 0 {
		out = append(out, "pve")
	}
	if t&tagPvP != 0 {
		out = append(out, "pvp")
	}
	return out
}

// matchWeaponNames returns the weapon names matching the query: exact (case-insensitive) if any,
// otherwise every name containing all of the query's words.
func matchWeaponNames(idx *armorIndex, query string) []string {
	names := map[string]bool{}
	for _, d := range idx.Weapons {
		if d.Name != "" {
			names[d.Name] = true
		}
	}
	return matchNames(names, query)
}

// matchNames applies the same matching to any set of weapon names.
func matchNames(names map[string]bool, query string) []string {
	q := strings.ToLower(strings.TrimSpace(query))
	var exact, partial []string
	words := strings.Fields(q)
	for n := range names {
		ln := strings.ToLower(n)
		if ln == q {
			exact = append(exact, n)
			continue
		}
		all := len(words) > 0
		for _, w := range words {
			if !strings.Contains(ln, w) {
				all = false
				break
			}
		}
		if all {
			partial = append(partial, n)
		}
	}
	out := partial
	if len(exact) > 0 {
		out = exact
	}
	sort.Strings(out)
	return out
}

// findGodRolls collects the wish-list rolls for every weapon matching query. Reissues of a weapon (same name,
// different hash) are merged and identical rolls are collapsed.
func findGodRolls(wl *wishlist, idx *armorIndex, query string, mode uint8, maxWeapons, maxRolls int) godRollResult {
	if maxWeapons <= 0 {
		maxWeapons = 5
	}
	if maxRolls <= 0 {
		maxRolls = 10
	}
	res := godRollResult{Query: query, Mode: map[uint8]string{0: "any", tagPvE: "pve", tagPvP: "pvp"}[mode], Matches: []godRollWeapon{}}
	names := matchWeaponNames(idx, query)
	if len(names) > maxWeapons {
		res.Notes = append(res.Notes, fmt.Sprintf("%d weapons match %q; showing the first %d, so use a more exact name to narrow it", len(names), query, maxWeapons))
		names = names[:maxWeapons]
	}
	byName := map[string][]uint32{}
	for h, d := range idx.Weapons {
		byName[d.Name] = append(byName[d.Name], h)
	}
	for _, n := range names {
		hashes := byName[n]
		sort.Slice(hashes, func(i, j int) bool { return hashes[i] < hashes[j] })
		w := godRollWeapon{Name: n}
		seen := map[string]int{}
		var rollSlots [][]string // slot of each perk, parallel to w.Rolls
		for _, h := range hashes {
			d := idx.Weapons[h]
			if w.Type == "" || d.Tier == "Legendary" {
				w.Type, w.Tier = weaponTypeName(d.Sub), d.Tier
			}
			if d.Source != "" && !slices.Contains(w.DropsFrom, d.Source) {
				w.DropsFrom = append(w.DropsFrom, d.Source)
			}
			rules := wl.rules[h]
			if len(rules) > 0 {
				w.HashesMerged++
			}
			for _, r := range rules {
				if mode != 0 && r.tags != 0 && r.tags&mode == 0 {
					continue
				}
				var perks, slots []string
				for _, p := range r.perks {
					perks = append(perks, perkName(idx, p))
					slots = append(slots, slotLabel(idx.PerkCats[idx.Perks[p]]))
				}
				key := strings.Join(perks, "|") + "#" + fmt.Sprint(r.tags)
				if i, dup := seen[key]; dup {
					if w.Rolls[i].Notes == "" {
						w.Rolls[i].Notes = r.notes
					}
					continue
				}
				seen[key] = len(w.Rolls)
				rollSlots = append(rollSlots, slots)
				w.Rolls = append(w.Rolls, godRoll{Perks: perks, Tags: tagNames(r.tags), Notes: r.notes})
			}
		}
		w.TotalRolls = len(w.Rolls)
		w.NotCovered = w.TotalRolls == 0
		w.BySlot = slotsOf(w.Rolls, rollSlots)
		var noted []godRoll
		var notedSlots [][]string
		for i, r := range w.Rolls {
			if r.Notes != "" {
				noted, notedSlots = append(noted, r), append(notedSlots, rollSlots[i])
			}
		}
		if len(noted) > 0 && len(noted) < len(w.Rolls) {
			w.Highlighted = slotsOf(noted, notedSlots)
		}
		// Author-annotated rolls are the curated picks; list them before the (often combinatorial) rest.
		sort.SliceStable(w.Rolls, func(i, j int) bool { return w.Rolls[i].Notes != "" && w.Rolls[j].Notes == "" })
		if w.TotalRolls > maxRolls {
			res.Notes = append(res.Notes, fmt.Sprintf("%s: showing %d of %d rolls", n, maxRolls, w.TotalRolls))
			w.Rolls = w.Rolls[:maxRolls]
		}
		if w.HashesMerged < 2 {
			w.HashesMerged = 0
		}
		res.Matches = append(res.Matches, w)
	}
	if len(res.Matches) == 0 {
		res.Notes = append(res.Notes, fmt.Sprintf("no weapon named like %q in the item definitions; check the spelling", query))
	}
	res.Wishlist = map[string]any{"rolls": wl.lines, "weapons": len(wl.rules)}
	res.Notes = append(res.Notes,
		"god_rolls are alternatives: a copy needs ALL perks of at least one roll. Perk names ignore Enhanced vs. base.",
		"by_slot groups every perk the list accepts by slot (barrel, magazine, trait...). Big lists like Choosy Voltron enumerate nearly every combination, so by_slot mostly says what is acceptable, not what is best. When any rolls carry author notes, `highlighted` holds the perks from just those curated rolls and god_rolls lists them first. The game does not separate trait column 1 from 2, so both are 'trait'. Wish lists do not cover masterworks.",
		"not_covered = the wish list has no entry for this weapon, which does not mean it is bad.",
		"drops_from is the game's own source text for the weapon; it is absent for weapons the game gives no source for (e.g. world drops, some reissues).")
	return res
}

func (c *Client) findGodRolls(ctx context.Context, query string, mode uint8, maxWeapons, maxRolls int, refresh, refreshList bool) (string, error) {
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
	res := findGodRolls(wl, idx, query, mode, maxWeapons, maxRolls)
	res.Wishlist["source"] = src
	return marshalCompact(res), nil
}

func findGodRollsTool(c *Client) (mcp.Tool, server.ToolHandlerFunc) {
	t := mcp.NewTool("find_god_rolls",
		mcp.WithDescription("Look up the community god rolls for a weapon by name (e.g. \"Fatebringer\"), from a DIM wish list "+
			"(default: Choosy Voltron; override with BUNGIE_WISHLIST_URL). Needs no account or sign-in and is read-only. "+
			"Returns each recommended perk combination, with PvE/PvP tags and the list author's notes when present, "+
			"plus where the weapon drops from (activity, raid, vendor, destination...) as `drops_from` when the game says. "+
			"Name matching is case-insensitive; a partial name returns every weapon containing all the words."),
		mcp.WithString("weapon", mcp.Required(), mcp.Description("Weapon name, e.g. \"Fatebringer\" or \"the last word\"")),
		mcp.WithString("mode", mcp.Enum("any", "pve", "pvp"), mcp.Description("Only rolls recommended for PvE or PvP (untagged rolls always count; default any)")),
		mcp.WithNumber("max_weapons", mcp.Description("Max matching weapons returned (default 5)")),
		mcp.WithNumber("max_rolls", mcp.Description("Max rolls returned per weapon (default 10)")),
		mcp.WithBoolean("refresh", mcp.Description("Force re-download of the item definitions")),
		mcp.WithBoolean("refresh_wishlist", mcp.Description("Force re-download of the wish list (normally cached 24h)")),
	)
	h := func(ctx context.Context, r mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		a := args(r.GetArguments())
		fail := func(err error) (*mcp.CallToolResult, error) { return mcp.NewToolResultError(err.Error()), nil }
		q, err := a.str("weapon")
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
		var lim [2]int
		for i, k := range []string{"max_weapons", "max_rolls"} {
			v, ok, err := a.num(k)
			if err != nil {
				return fail(err)
			}
			if ok {
				lim[i] = int(v)
			}
		}
		refresh, _ := a["refresh"].(bool)
		refreshList, _ := a["refresh_wishlist"].(bool)
		out, err := c.findGodRolls(ctx, q, mode, lim[0], lim[1], refresh, refreshList)
		if err != nil {
			return fail(err)
		}
		return mcp.NewToolResultText(out), nil
	}
	return t, h
}

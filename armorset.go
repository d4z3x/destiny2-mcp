package main

// best_armor_set: pick one piece per slot so the character's summed stats meet targets, then rank the
// results by a priority list of stats. Character stat = sum of the five pieces' stats (each piece's stats
// already include its socketed mods/tuning; subclass fragments and aspects are NOT included).

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

var setSlots = []string{"helmet", "gauntlets", "chest", "legs", "class_item"}

const (
	maxPlainPerSlot  = 25 // after dominance pruning, keep the best N non-exotics per slot
	maxExoticPerSlot = 15
)

type setQuery struct {
	Class         string
	Min           map[string]int // character-level stat targets
	Maximize      []string       // priority order: stat names or "total"
	ExcludeExotic bool
	RequireExotic string // substring of an exotic's name that must be in the set
	Limit         int
}

type armorSet struct {
	Stats  map[string]int `json:"stats"`
	Total  int            `json:"total"`
	Exotic string         `json:"exotic,omitempty"`
	Pieces []armorPiece   `json:"pieces"`
}

type setResult struct {
	Candidates   map[string]int `json:"candidates_per_slot"`
	FeasibleSets int            `json:"feasible_sets"`
	UpperBound   map[string]int `json:"upper_bound_per_stat,omitempty"`
	Notes        []string       `json:"notes,omitempty"`
	Sets         []armorSet     `json:"sets"`
}

func statVec(p armorPiece) (v [6]int) {
	for i, st := range statNames {
		v[i] = p.Stats[st.name]
	}
	return
}

func dominates(a, b armorPiece) bool {
	av, bv := statVec(a), statVec(b)
	for i := range av {
		if av[i] < bv[i] {
			return false
		}
	}
	return true
}

func statIndex(name string) int {
	for i, st := range statNames {
		if st.name == name {
			return i
		}
	}
	return -1
}

// pruneSlot removes pieces that are no better than another piece in every stat (same exotic-ness and
// same required-exotic match), then caps the list so the search stays small.
func pruneSlot(in []armorPiece, req string) []armorPiece {
	isReq := func(p armorPiece) bool {
		return req != "" && p.Tier == "Exotic" && strings.Contains(strings.ToLower(p.Name), req)
	}
	sort.SliceStable(in, func(i, j int) bool { return in[i].Total > in[j].Total })
	var kept []armorPiece
	for _, p := range in {
		dom := false
		for _, k := range kept {
			if (k.Tier == "Exotic") == (p.Tier == "Exotic") && isReq(k) == isReq(p) && dominates(k, p) {
				dom = true
				break
			}
		}
		if !dom {
			kept = append(kept, p)
		}
	}
	var out []armorPiece
	plain, exo := 0, 0
	for _, p := range kept {
		switch {
		case isReq(p):
			out = append(out, p)
		case p.Tier == "Exotic":
			if exo < maxExoticPerSlot {
				out = append(out, p)
				exo++
			}
		default:
			if plain < maxPlainPerSlot {
				out = append(out, p)
				plain++
			}
		}
	}
	return out
}

func bestSets(pieces []armorPiece, q setQuery) setResult {
	req := strings.ToLower(strings.TrimSpace(q.RequireExotic))
	bySlot := map[string][]armorPiece{}
	for _, p := range pieces {
		if p.Class != q.Class && p.Class != "any" {
			continue
		}
		if q.ExcludeExotic && p.Tier == "Exotic" {
			continue
		}
		bySlot[p.Slot] = append(bySlot[p.Slot], p)
	}
	res := setResult{Candidates: map[string]int{}}
	var cands [5][]armorPiece
	for i, s := range setSlots {
		cands[i] = pruneSlot(bySlot[s], req)
		res.Candidates[s] = len(cands[i])
		if len(cands[i]) == 0 {
			res.Notes = append(res.Notes, "no "+s+" available for "+q.Class)
		}
	}
	if len(res.Notes) > 0 {
		return res
	}

	// Per-slot stat vectors, suffix maxima for pruning, and the (ignoring exotic rule) upper bound.
	var vec [5][][6]int
	var slotMax [5][6]int
	for i := range cands {
		for _, p := range cands[i] {
			v := statVec(p)
			vec[i] = append(vec[i], v)
			for s := range v {
				if v[s] > slotMax[i][s] {
					slotMax[i][s] = v[s]
				}
			}
		}
	}
	var suf [6][6]int // suf[d][s] = max achievable from slots d..4
	for d := 4; d >= 0; d-- {
		for s := 0; s < 6; s++ {
			suf[d][s] = suf[d+1][s] + slotMax[d][s]
		}
	}
	res.UpperBound = map[string]int{}
	for s, st := range statNames {
		res.UpperBound[st.name] = suf[0][s]
	}

	var target [6]int
	for name, v := range q.Min {
		if i := statIndex(name); i >= 0 {
			target[i] = v
		}
	}
	prio := q.Maximize
	if len(prio) == 0 {
		prio = []string{"total"}
	}
	score := func(v [6]int) []int {
		out := make([]int, 0, len(prio)+1)
		tot := 0
		for _, x := range v {
			tot += x
		}
		for _, name := range prio {
			if name == "total" {
				out = append(out, tot)
			} else if i := statIndex(name); i >= 0 {
				out = append(out, v[i])
			}
		}
		return append(out, tot)
	}
	better := func(a, b []int) bool {
		for i := range a {
			if a[i] != b[i] {
				return a[i] > b[i]
			}
		}
		return false
	}
	lim := q.Limit
	if lim <= 0 {
		lim = 3
	}
	if lim > 10 {
		lim = 10
	}
	type best struct {
		picks [5]int
		sc    []int
	}
	var top []best

	isExo := func(i, j int) bool { return cands[i][j].Tier == "Exotic" }
	isReq := func(i, j int) bool {
		return req != "" && isExo(i, j) && strings.Contains(strings.ToLower(cands[i][j].Name), req)
	}
	var picks [5]int
	var dfs func(d int, cur [6]int, exotics int, haveReq bool)
	dfs = func(d int, cur [6]int, exotics int, haveReq bool) {
		for s := 0; s < 6; s++ {
			if cur[s]+suf[d][s] < target[s] {
				return
			}
		}
		if d == 5 {
			if req != "" && !haveReq {
				return
			}
			res.FeasibleSets++
			sc := score(cur)
			if len(top) == lim && !better(sc, top[len(top)-1].sc) {
				return
			}
			b := best{picks: picks, sc: sc}
			pos := sort.Search(len(top), func(i int) bool { return better(sc, top[i].sc) })
			top = append(top, best{})
			copy(top[pos+1:], top[pos:])
			top[pos] = b
			if len(top) > lim {
				top = top[:lim]
			}
			return
		}
		for j := range cands[d] {
			ex := exotics
			// One exotic among helmet/gauntlets/chest/legs; an exotic class item is allowed in addition.
			if d < 4 && isExo(d, j) {
				ex++
				if ex > 1 {
					continue
				}
			}
			next := cur
			for s := 0; s < 6; s++ {
				next[s] += vec[d][j][s]
			}
			picks[d] = j
			dfs(d+1, next, ex, haveReq || isReq(d, j))
		}
	}
	dfs(0, [6]int{}, 0, false)

	for _, b := range top {
		set := armorSet{Stats: map[string]int{}}
		var sum [6]int
		for d := 0; d < 5; d++ {
			p := cands[d][b.picks[d]]
			set.Pieces = append(set.Pieces, p)
			if p.Tier == "Exotic" && set.Exotic == "" {
				set.Exotic = p.Name
			}
			v := vec[d][b.picks[d]]
			for s := range v {
				sum[s] += v[s]
			}
		}
		for s, st := range statNames {
			set.Stats[st.name] = sum[s]
			set.Total += sum[s]
		}
		res.Sets = append(res.Sets, set)
	}
	if len(res.Sets) == 0 {
		res.Notes = append(res.Notes, "no combination meets all the targets; upper_bound_per_stat shows the best possible per stat ignoring the one-exotic rule")
	}
	return res
}

func (c *Client) bestArmorSet(ctx context.Context, mt int64, mid string, q setQuery, refresh bool, extraNotes ...string) (string, error) {
	idx, err := c.armorIndex(ctx, refresh)
	if err != nil {
		return "", err
	}
	p, err := c.fetchProfileForArmor(ctx, mt, mid)
	if err != nil {
		return "", err
	}
	pieces, notes := gatherArmor(p, idx.Items)
	res := bestSets(pieces, q)
	res.Notes = append(append(extraNotes, notes...), res.Notes...)
	return marshalCompact(res), nil
}

func armorSetTool(c *Client) (mcp.Tool, server.ToolHandlerFunc) {
	opts := []mcp.ToolOption{
		mcp.WithDescription("Find the best 5-piece armor loadout (helmet, gauntlets, chest, legs, class item) for a class. Character stats are the SUM of the " +
			"five pieces, so min_<stat> here is a character-level target (e.g. min_resilience=100 means the five pieces together reach 100). " +
			"Each piece typically has 0-40 per stat. At most one exotic among helmet/gauntlets/chest/legs. Stats include each piece's current mods; " +
			"subclass fragments are not counted. Ranks results by 'maximize' (stat names in priority order) after meeting every target. " +
			"Stat names: mobility=Weapons, resilience=Health, recovery=Class, discipline=Grenade, intellect=Super, strength=Melee (in-game Armor 3.0 names)."),
		optMT, optMID,
		mcp.WithString("class", mcp.Enum("titan", "hunter", "warlock"), mcp.Description("Defaults to the server's configured main class if one is set")),
		mcp.WithString("maximize", mcp.Description("Comma-separated stats in priority order, e.g. 'resilience,recovery'; 'total' allowed. Default: total")),
		mcp.WithBoolean("exclude_exotic", mcp.Description("Use only legendary armor")),
		mcp.WithString("require_exotic", mcp.Description("Name (or part of it) of an exotic that must be in the set, e.g. 'Wormgod'")),
		mcp.WithNumber("limit", mcp.Description("Number of sets to return (default 3, max 10)")),
		mcp.WithBoolean("refresh", mcp.Description("Force re-download of the item definitions")),
	}
	for _, st := range statNames {
		opts = append(opts, mcp.WithNumber("min_"+st.name, mcp.Description("Character-level minimum for "+st.name+" (sum of the five pieces)")))
	}
	h := func(ctx context.Context, r mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		a := args(r.GetArguments())
		fail := func(err error) (*mcp.CallToolResult, error) { return mcp.NewToolResultError(err.Error()), nil }
		redirect := c.redirectPrimary(ctx, a)
		mt, mid, _, err := acct(a, false)
		if err != nil {
			return fail(err)
		}
		str := func(k string) string { s, _ := a[k].(string); return strings.TrimSpace(s) }
		q := setQuery{Class: strings.ToLower(str("class")), Min: map[string]int{}, RequireExotic: str("require_exotic")}
		if q.Class == "" {
			q.Class = defaultClass()
		}
		if q.Class != "titan" && q.Class != "hunter" && q.Class != "warlock" {
			return fail(fmt.Errorf("class is required: titan, hunter or warlock"))
		}
		for _, n := range strings.Split(str("maximize"), ",") {
			n = strings.ToLower(strings.TrimSpace(n))
			if n == "" {
				continue
			}
			if n != "total" && statIndex(n) < 0 {
				return fail(fmt.Errorf("maximize: unknown stat %q", n))
			}
			q.Maximize = append(q.Maximize, n)
		}
		q.ExcludeExotic, _ = a["exclude_exotic"].(bool)
		for _, st := range statNames {
			v, ok, err := a.num("min_" + st.name)
			if err != nil {
				return fail(err)
			}
			if ok {
				q.Min[st.name] = int(v)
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
		out, err := c.bestArmorSet(ctx, mt, mid, q, refresh, extra...)
		if err != nil {
			return fail(err)
		}
		return mcp.NewToolResultText(out), nil
	}
	return mcp.NewTool("best_armor_set", opts...), h
}

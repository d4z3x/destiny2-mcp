package main

// review_armor: sort every armor piece into keep / spare / dominated, per class.
//   dominated: another piece in the same slot is at least as good in all six stats (and different).
//              Exotics are only compared with the same exotic; non-exotics only with non-exotics.
//   keep:      appears in a best set for at least one stat goal, or is equipped.
//   spare:     not beaten by anything, but not in any best set either.
// This looks at stats only. It does not know about armor set bonuses, tuning or looks.

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

type armorVerdict int

const (
	verdictDominated armorVerdict = iota
	verdictSpare
	verdictKeep
)

type reviewItem struct {
	armorPiece
	Reason   string `json:"reason"`
	BeatenBy string `json:"beaten_by,omitempty"`
}

type classSummary struct {
	Total     int `json:"total"`
	Keep      int `json:"keep"`
	Spare     int `json:"spare"`
	Dominated int `json:"dominated"`
}

type armorReview struct {
	Summary   map[string]classSummary `json:"summary"`
	Dominated []reviewItem            `json:"dominated,omitempty"`
	Spare     []reviewItem            `json:"spare,omitempty"`
	Notes     []string                `json:"notes,omitempty"`
}

// preference orders equivalent pieces: which one to keep when two are identical or tied.
func preference(p armorPiece) int {
	s := p.Power
	switch {
	case p.Equipped:
		s += 100000
	case p.Postmaster:
		// lowest: it can't even be used until pulled out
	case p.CharID != "":
		s += 20000
	default: // vault
		s += 10000
	}
	return s
}

// beats reports whether q makes p redundant.
func beats(q, p armorPiece) bool {
	if q.InstanceID == p.InstanceID || q.Slot != p.Slot {
		return false
	}
	if (q.Tier == "Exotic") != (p.Tier == "Exotic") {
		return false
	}
	if p.Tier == "Exotic" && q.Name != p.Name {
		return false
	}
	qv, pv := statVec(q), statVec(p)
	identical := true
	for i := range qv {
		if qv[i] < pv[i] {
			return false
		}
		if qv[i] != pv[i] {
			identical = false
		}
	}
	if !identical {
		return true
	}
	// Same stats: keep the preferred copy (equipped, then on a character, then vault, then Postmaster).
	if pq, pp := preference(q), preference(p); pq != pp {
		return pq > pp
	}
	return q.InstanceID < p.InstanceID
}

// statCeiling is the most each stat could reach: the best piece per slot summed over the five slots
// (ignoring the exotic limit). It is an upper bound used to start the single-stat search.
func statCeiling(pieces []armorPiece, class string) map[string]int {
	best := map[string]map[string]int{}
	for _, p := range pieces {
		if p.Class != class && p.Class != "any" {
			continue
		}
		m := best[p.Slot]
		if m == nil {
			m = map[string]int{}
			best[p.Slot] = m
		}
		for _, st := range statNames {
			if v := p.Stats[st.name]; v > m[st.name] {
				m[st.name] = v
			}
		}
	}
	out := map[string]int{}
	for _, st := range statNames {
		for _, slot := range setSlots {
			out[st.name] += best[slot][st.name]
		}
	}
	return out
}

// usedInBestSets returns the instance IDs that appear in a top set for any stat goal of the given class.
func usedInBestSets(pieces []armorPiece, class string) map[string]bool {
	used := map[string]bool{}
	add := func(r setResult) {
		for _, s := range r.Sets {
			for _, p := range s.Pieces {
				used[p.InstanceID] = true
			}
		}
	}
	names := make([]string, len(statNames))
	for i, st := range statNames {
		names[i] = st.name
	}
	// Every combination of three stats at 100+.
	for a := 0; a < 6; a++ {
		for b := a + 1; b < 6; b++ {
			for c := b + 1; c < 6; c++ {
				q := setQuery{Class: class, Limit: 3, Maximize: []string{names[a], names[b], names[c]},
					Min: map[string]int{names[a]: 100, names[b]: 100, names[c]: 100}}
				add(bestSets(pieces, q))
			}
		}
	}
	// Each single stat as high as possible: start from the theoretical ceiling and lower the target until
	// something fits (keeps the search pruned).
	ceiling := statCeiling(pieces, class)
	for _, n := range names {
		for t := ceiling[n]; t > 0; t -= 10 {
			r := bestSets(pieces, setQuery{Class: class, Limit: 3, Maximize: []string{n}, Min: map[string]int{n: t}})
			if len(r.Sets) > 0 {
				add(r)
				break
			}
		}
	}
	return used
}

func reviewArmorPieces(pieces []armorPiece, classFilter string, limit int) armorReview {
	if limit <= 0 {
		limit = 60
	}
	rev := armorReview{Summary: map[string]classSummary{}}
	verdict := map[string]armorVerdict{}
	reason := map[string]string{}
	beatenBy := map[string]string{}
	seen := map[string]armorPiece{}

	classes := []string{"titan", "hunter", "warlock"}
	if classFilter != "" {
		classes = []string{classFilter}
	}
	for _, cls := range classes {
		var mine []armorPiece
		for _, p := range pieces {
			if p.Class == cls || p.Class == "any" {
				mine = append(mine, p)
			}
		}
		if len(mine) == 0 {
			continue
		}
		used := usedInBestSets(mine, cls)
		for _, p := range mine {
			seen[p.InstanceID] = p
			v, why, by := verdictSpare, "not beaten, but not in any best set", ""
			switch {
			case p.Equipped:
				v, why = verdictKeep, "equipped"
			default:
				for _, q := range mine {
					if beats(q, p) {
						v, why, by = verdictDominated, "another piece is at least as good in every stat", fmt.Sprintf("%s (%s, power %d, id %s)", q.Name, q.Location, q.Power, q.InstanceID)
						break
					}
				}
				if v != verdictDominated && used[p.InstanceID] {
					v, why = verdictKeep, "part of a best set for at least one stat goal"
				}
			}
			// A class-agnostic piece is evaluated once per class; keep the most favourable verdict.
			if old, ok := verdict[p.InstanceID]; !ok || v > old {
				verdict[p.InstanceID], reason[p.InstanceID], beatenBy[p.InstanceID] = v, why, by
			}
		}
	}

	for id, p := range seen {
		key := p.Class
		s := rev.Summary[key]
		s.Total++
		switch verdict[id] {
		case verdictKeep:
			s.Keep++
		case verdictSpare:
			s.Spare++
		default:
			s.Dominated++
		}
		rev.Summary[key] = s
		item := reviewItem{armorPiece: p, Reason: reason[id], BeatenBy: beatenBy[id]}
		switch verdict[id] {
		case verdictDominated:
			rev.Dominated = append(rev.Dominated, item)
		case verdictSpare:
			rev.Spare = append(rev.Spare, item)
		}
	}
	order := func(items []reviewItem) {
		sort.Slice(items, func(i, j int) bool {
			a, b := items[i], items[j]
			if a.Class != b.Class {
				return a.Class < b.Class
			}
			if a.Slot != b.Slot {
				return a.Slot < b.Slot
			}
			if a.Total != b.Total {
				return a.Total < b.Total
			}
			return a.InstanceID < b.InstanceID
		})
	}
	order(rev.Dominated)
	order(rev.Spare)
	if len(rev.Dominated) > limit {
		rev.Notes = append(rev.Notes, fmt.Sprintf("showing %d of %d dominated pieces", limit, len(rev.Dominated)))
		rev.Dominated = rev.Dominated[:limit]
	}
	if len(rev.Spare) > limit {
		rev.Notes = append(rev.Notes, fmt.Sprintf("showing %d of %d spare pieces", limit, len(rev.Spare)))
		rev.Spare = rev.Spare[:limit]
	}
	rev.Notes = append(rev.Notes,
		"Stats only: armor set bonuses, tuning and cosmetics are not considered, so check before dismantling.",
		"Nothing was changed. Dominated pieces are the safest to review first; spare pieces are a judgment call.")
	return rev
}

func (c *Client) reviewArmor(ctx context.Context, mt int64, mid, class string, limit int, refresh bool, extra ...string) (string, error) {
	idx, err := c.armorIndex(ctx, refresh)
	if err != nil {
		return "", err
	}
	p, err := c.fetchProfileForArmor(ctx, mt, mid)
	if err != nil {
		return "", err
	}
	pieces, notes := gatherArmor(p, idx.Items)
	rev := reviewArmorPieces(pieces, class, limit)
	rev.Notes = append(append(extra, notes...), rev.Notes...)
	return marshalCompact(rev), nil
}

func reviewArmorTool(c *Client) (mcp.Tool, server.ToolHandlerFunc) {
	t := mcp.NewTool("review_armor",
		mcp.WithDescription("Review all armor (vault, character inventories, Postmaster, equipped) and sort it per class into keep / spare / dominated. "+
			"'dominated' pieces are beaten in every stat by another piece (exotics only against the same exotic): the safest to dismantle. "+
			"'spare' pieces are not beaten but are not in any best loadout for any stat goal: review them. Equipped pieces are always kept. "+
			"Stats only (ignores set bonuses and tuning). Read-only: it never moves or deletes anything."),
		optMT, optMID,
		mcp.WithString("class", mcp.Enum("titan", "hunter", "warlock", "all"), mcp.Description("Class to review; defaults to the configured main class, 'all' for every class")),
		mcp.WithNumber("limit", mcp.Description("Max pieces listed per category (default 60)")),
		mcp.WithBoolean("refresh", mcp.Description("Force re-download of the item definitions")),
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
		class, _ := a["class"].(string)
		class = strings.ToLower(strings.TrimSpace(class))
		if class == "" {
			class = defaultClass()
		}
		if class == "all" {
			class = ""
		}
		if class != "" && class != "titan" && class != "hunter" && class != "warlock" {
			return fail(fmt.Errorf("class must be titan, hunter, warlock or all"))
		}
		limit := 0
		if v, ok, err := a.num("limit"); err != nil {
			return fail(err)
		} else if ok {
			limit = int(v)
		}
		refresh, _ := a["refresh"].(bool)
		out, err := c.reviewArmor(ctx, mt, mid, class, limit, refresh, extra...)
		if err != nil {
			return fail(err)
		}
		return mcp.NewToolResultText(out), nil
	}
	return t, h
}

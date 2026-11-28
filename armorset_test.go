package main

import (
	"fmt"
	"math/rand"
	"strings"
	"testing"
)

func mk(slot, name, tier, class string, v [6]int) armorPiece {
	p := armorPiece{Name: name, Slot: slot, Tier: tier, Class: class, Stats: map[string]int{}, InstanceID: name}
	for i, st := range statNames {
		p.Stats[st.name] = v[i]
		p.Total += v[i]
	}
	return p
}

// brute force: best (lexicographic on prio then total) valid set, or ok=false.
func bruteBest(pieces []armorPiece, q setQuery) (best []int, ok bool) {
	by := map[string][]armorPiece{}
	for _, p := range pieces {
		if (p.Class == q.Class || p.Class == "any") && !(q.ExcludeExotic && p.Tier == "Exotic") {
			by[p.Slot] = append(by[p.Slot], p)
		}
	}
	prio := q.Maximize
	if len(prio) == 0 {
		prio = []string{"total"}
	}
	req := strings.ToLower(q.RequireExotic)
	var rec func(d int, sum [6]int, picked []armorPiece)
	rec = func(d int, sum [6]int, picked []armorPiece) {
		if d == 5 {
			for name, m := range q.Min {
				if sum[statIndex(name)] < m {
					return
				}
			}
			if req != "" {
				found := false
				for _, p := range picked {
					found = found || (p.Tier == "Exotic" && strings.Contains(strings.ToLower(p.Name), req))
				}
				if !found {
					return
				}
			}
			tot := 0
			for _, x := range sum {
				tot += x
			}
			var sc []int
			for _, n := range prio {
				if n == "total" {
					sc = append(sc, tot)
				} else {
					sc = append(sc, sum[statIndex(n)])
				}
			}
			sc = append(sc, tot)
			if !ok || func() bool {
				for i := range sc {
					if sc[i] != best[i] {
						return sc[i] > best[i]
					}
				}
				return false
			}() {
				best, ok = sc, true
			}
			return
		}
		for _, p := range by[setSlots[d]] {
			exo := 0
			for _, x := range picked[:min(len(picked), 4)] {
				if x.Tier == "Exotic" {
					exo++
				}
			}
			if d < 4 && p.Tier == "Exotic" && exo >= 1 {
				continue
			}
			v := statVec(p)
			n := sum
			for i := range n {
				n[i] += v[i]
			}
			rec(d+1, n, append(append([]armorPiece{}, picked...), p))
		}
	}
	rec(0, [6]int{}, nil)
	return
}

func setScore(s armorSet, prio []string) []int {
	if len(prio) == 0 {
		prio = []string{"total"}
	}
	var sc []int
	for _, n := range prio {
		if n == "total" {
			sc = append(sc, s.Total)
		} else {
			sc = append(sc, s.Stats[n])
		}
	}
	return append(sc, s.Total)
}

func TestBestSetsMatchesBruteForce(t *testing.T) {
	rng := rand.New(rand.NewSource(7))
	prios := [][]string{nil, {"resilience", "recovery"}, {"intellect"}}
	for trial := 0; trial < 60; trial++ {
		var pieces []armorPiece
		for _, slot := range setSlots {
			for i := 0; i < 2+rng.Intn(5); i++ {
				tier := "Legendary"
				if rng.Intn(4) == 0 {
					tier = "Exotic"
				}
				cls := "titan"
				if rng.Intn(6) == 0 {
					cls = "hunter"
				}
				var v [6]int
				for k := range v {
					v[k] = rng.Intn(41)
				}
				pieces = append(pieces, mk(slot, fmt.Sprintf("%s-%d-%d", slot, trial, i), tier, cls, v))
			}
		}
		q := setQuery{Class: "titan", Min: map[string]int{}, Maximize: prios[trial%len(prios)], Limit: 1}
		if trial%3 == 0 {
			q.Min["resilience"] = 60 + rng.Intn(60)
		}
		if trial%4 == 0 {
			q.ExcludeExotic = true
		}
		want, wantOK := bruteBest(pieces, q)
		got := bestSets(pieces, q)
		if wantOK != (len(got.Sets) == 1) {
			t.Fatalf("trial %d: feasibility mismatch want=%v got=%d (%v)", trial, wantOK, len(got.Sets), got.Notes)
		}
		if !wantOK {
			continue
		}
		gs := setScore(got.Sets[0], q.Maximize)
		for i := range want {
			if gs[i] != want[i] {
				t.Fatalf("trial %d: score want %v got %v", trial, want, gs)
			}
		}
		// Hard constraints on the returned set.
		s := got.Sets[0]
		exo := 0
		for i, p := range s.Pieces {
			if p.Slot != setSlots[i] || (p.Class != "titan" && p.Class != "any") {
				t.Fatalf("trial %d: bad piece %+v", trial, p)
			}
			if i < 4 && p.Tier == "Exotic" {
				exo++
			}
		}
		if exo > 1 {
			t.Fatalf("trial %d: %d exotics", trial, exo)
		}
		for name, m := range q.Min {
			if s.Stats[name] < m {
				t.Fatalf("trial %d: %s=%d < %d", trial, name, s.Stats[name], m)
			}
		}
	}
}

func TestBestSetsRequireExoticAndInfeasible(t *testing.T) {
	var pieces []armorPiece
	for _, slot := range setSlots {
		pieces = append(pieces, mk(slot, "Plain "+slot, "Legendary", "titan", [6]int{20, 20, 20, 20, 20, 20}))
	}
	pieces = append(pieces,
		mk("gauntlets", "Wormgod Caress", "Exotic", "titan", [6]int{5, 30, 5, 5, 5, 5}),
		mk("helmet", "Other Exotic Helm", "Exotic", "titan", [6]int{40, 40, 40, 40, 40, 40}))

	r := bestSets(pieces, setQuery{Class: "titan", RequireExotic: "wormgod", Limit: 3})
	if len(r.Sets) != 1 || r.Sets[0].Exotic != "Wormgod Caress" {
		t.Fatalf("require exotic: %+v", r)
	}
	// Both exotics together are not allowed, and the plain set cannot reach 120.
	r = bestSets(pieces, setQuery{Class: "titan", Min: map[string]int{"resilience": 150}})
	if len(r.Sets) != 0 || len(r.Notes) == 0 || r.UpperBound["resilience"] != 40+30+20+20+20 {
		t.Fatalf("infeasible: %+v", r)
	}
	// Missing slot is reported.
	r = bestSets(pieces[:3], setQuery{Class: "titan"})
	if len(r.Sets) != 0 || len(r.Notes) == 0 {
		t.Fatalf("missing slot: %+v", r)
	}
}

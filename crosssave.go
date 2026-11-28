package main

// Cross-save redirect: with cross-save, only one platform profile (the "primary") holds the real gear and
// progress; the others are empty shadows. If a caller passes a shadow profile, switch to the primary.

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
)

// Whole-account tools that should always read the cross-save primary profile.
var redirectTools = map[string]bool{
	"get_destiny_profile":   true,
	"get_destiny_character": true,
	"get_destiny_item":      true,
}

// defaultClass is the player's main class from BUNGIE_DEFAULT_CLASS (titan, hunter or warlock), used when
// a call doesn't say which class it means. Empty when unset or invalid.
func defaultClass() string {
	c := strings.ToLower(strings.TrimSpace(os.Getenv("BUNGIE_DEFAULT_CLASS")))
	if c == "titan" || c == "hunter" || c == "warlock" {
		return c
	}
	return ""
}

type primaryInfo struct {
	MT  int64
	MID string
}

func (c *Client) apiBase() string {
	if c.base != "" {
		return c.base
	}
	return baseURL
}

// primaryMembership returns the cross-save primary for the given profile. It fails open: on any error,
// or when the profile isn't overridden, the input is returned unchanged.
func (c *Client) primaryMembership(ctx context.Context, mt int64, mid string) (int64, string, bool) {
	key := fmt.Sprintf("%d:%s", mt, mid)
	c.primMu.Lock()
	p, ok := c.primary[key]
	c.primMu.Unlock()
	if !ok {
		data, err := c.raw(ctx, fmt.Sprintf("/Destiny2/%d/Profile/%s/LinkedProfiles/", mt, mid), nil, nil)
		if err != nil {
			return mt, mid, false
		}
		var lp struct {
			Response struct {
				Profiles []struct {
					MembershipType     int64  `json:"membershipType"`
					MembershipID       string `json:"membershipId"`
					CrossSaveOverride  int64  `json:"crossSaveOverride"`
					IsCrossSavePrimary bool   `json:"isCrossSavePrimary"`
					IsOverridden       bool   `json:"isOverridden"`
				} `json:"profiles"`
			} `json:"Response"`
		}
		if json.Unmarshal(data, &lp) != nil {
			return mt, mid, false
		}
		p = primaryInfo{mt, mid}
		for _, self := range lp.Response.Profiles {
			if self.MembershipType != mt || self.MembershipID != mid || !self.IsOverridden {
				continue
			}
			for _, cand := range lp.Response.Profiles {
				if cand.IsCrossSavePrimary || (self.CrossSaveOverride != 0 && cand.MembershipType == self.CrossSaveOverride) {
					p = primaryInfo{cand.MembershipType, cand.MembershipID}
					break
				}
			}
		}
		c.primMu.Lock()
		if c.primary == nil {
			c.primary = map[string]primaryInfo{}
		}
		c.primary[key] = p
		c.primMu.Unlock()
	}
	return p.MT, p.MID, p.MT != mt || p.MID != mid
}

// redirectPrimary rewrites a's membershipType/membershipId to the cross-save primary when needed and
// returns a human-readable note ("" when nothing changed or the arguments are invalid).
func (c *Client) redirectPrimary(ctx context.Context, a args) string {
	mt, ok, err := a.num("membershipType")
	if err != nil || !ok {
		return ""
	}
	mid, err := a.id("membershipId")
	if err != nil {
		return ""
	}
	pmt, pmid, changed := c.primaryMembership(ctx, mt, mid)
	if !changed {
		return ""
	}
	a["membershipType"] = float64(pmt)
	a["membershipId"] = pmid
	note := fmt.Sprintf("membership %d/%s is a cross-save shadow profile; used the primary %d/%s instead", mt, mid, pmt, pmid)
	fmt.Fprintln(os.Stderr, note)
	return note
}

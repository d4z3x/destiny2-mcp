package main

import "sort"

// postmasterBucket is the "Lost Items" bucket (the Postmaster). Items in it show up in a character's
// inventory component but can't be used or equipped until pulled out in game.
const postmasterBucket uint32 = 215593132

// invSource is one owned item and where it sits.
type invSource struct {
	it         invItem
	loc        string // "vault", "<class> inventory", "<class> postmaster", "<class> equipped"
	cid        string // owning character, "" for the vault
	equipped   bool
	postmaster bool
}

// listSources enumerates the vault, every character's inventory (split into inventory and Postmaster)
// and everything equipped, in a stable order.
func listSources(p *profileResp) []invSource {
	r := &p.Response
	var all []invSource
	for _, it := range r.ProfileInventory.Data.Items {
		all = append(all, invSource{it: it, loc: "vault"})
	}
	cls := func(cid string) string {
		if c, ok := r.Characters.Data[cid]; ok {
			if n, ok := classNames[c.ClassType]; ok {
				return n
			}
		}
		return "character " + cid
	}
	cids := make([]string, 0, len(r.CharacterInventories.Data))
	for cid := range r.CharacterInventories.Data {
		cids = append(cids, cid)
	}
	sort.Strings(cids)
	for _, cid := range cids {
		for _, it := range r.CharacterInventories.Data[cid].Items {
			if it.BucketHash == postmasterBucket {
				all = append(all, invSource{it: it, loc: cls(cid) + " postmaster", cid: cid, postmaster: true})
				continue
			}
			all = append(all, invSource{it: it, loc: cls(cid) + " inventory", cid: cid})
		}
	}
	cids = cids[:0]
	for cid := range r.CharacterEquipment.Data {
		cids = append(cids, cid)
	}
	sort.Strings(cids)
	for _, cid := range cids {
		for _, it := range r.CharacterEquipment.Data[cid].Items {
			all = append(all, invSource{it: it, loc: cls(cid) + " equipped", cid: cid, equipped: true})
		}
	}
	return all
}

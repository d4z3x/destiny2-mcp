package main

import (
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"strings"
)

const weaponItemType = 3

type weaponDef struct {
	Name string `json:"n"`
	Sub  int    `json:"s"` // DestinyItemSubType
	Tier string `json:"t"`
	// Source is where the weapon drops from, e.g. "Vault of Glass raid." (from its collectible entry, falling
	// back to the item's own displaySource). Coll is only used while building the index.
	Source string `json:"src,omitempty"`
	Coll   uint32 `json:"coll,omitempty"`
}

// cleanSource strips the "Source: " prefix Bungie puts in front of drop-location text.
func cleanSource(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.Index(s, ":"); i >= 0 && i < 12 && strings.EqualFold(strings.TrimSpace(s[:i]), "source") {
		s = strings.TrimSpace(s[i+1:])
	}
	return s
}

// parseCollectibleSources maps collectible hash -> drop-source text from DestinyCollectibleDefinition.
func parseCollectibleSources(r io.Reader) (map[uint32]string, error) {
	dec := json.NewDecoder(r)
	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		return nil, fmt.Errorf("collectible definitions: expected a JSON object")
	}
	out := map[uint32]string{}
	for dec.More() {
		kt, err := dec.Token()
		if err != nil {
			return nil, err
		}
		var d struct {
			SourceString string `json:"sourceString"`
		}
		if err := dec.Decode(&d); err != nil {
			return nil, err
		}
		h, err := strconv.ParseUint(kt.(string), 10, 32)
		if s := cleanSource(d.SourceString); err == nil && s != "" {
			out[uint32(h)] = s
		}
	}
	return out, nil
}

var weaponTypeNames = map[int]string{
	6: "auto rifle", 7: "shotgun", 8: "machine gun", 9: "hand cannon", 10: "rocket launcher",
	11: "fusion rifle", 12: "sniper rifle", 13: "pulse rifle", 14: "scout rifle", 17: "sidearm",
	18: "sword", 22: "linear fusion rifle", 23: "grenade launcher", 24: "submachine gun",
	25: "trace rifle", 31: "bow", 33: "glaive",
}

func weaponTypeName(sub int) string {
	if n, ok := weaponTypeNames[sub]; ok {
		return n
	}
	return "weapon"
}

// itemIndex is what we keep from the full item definition file.
type itemIndex struct {
	Armor   map[uint32]armorDef
	Weapons map[uint32]weaponDef
	// Perks maps a plug hash to an equivalence class id. Plugs with the same name and category share a
	// class, so a base perk, its Enhanced version and older reissues all compare equal.
	Perks map[uint32]uint32
	// PerkNames maps an equivalence class id to the perk name, to explain matches in plain words.
	PerkNames map[uint32]string
	// PerkCats maps an equivalence class id to its plug category (barrels, magazines, frames...), i.e. the slot.
	PerkCats map[uint32]string
}

// ignoredPlugCategories are plugs that are never weapon perks; skipping them keeps the cache small.
func ignoredPlugCategory(cat string) bool {
	switch {
	case cat == "", strings.Contains(cat, "."):
		return true
	case strings.HasPrefix(cat, "armor_skins"), strings.HasPrefix(cat, "holofoil"):
		return true
	}
	switch cat {
	case "emote", "shader", "hologram", "mementos", "armor_stats", "artifact_perks", "catalysts":
		return true
	}
	return false
}

// parseItemIndex streams the (very large) item definition file, keeping armor, weapons and perk plugs.
func parseItemIndex(r io.Reader) (*itemIndex, error) {
	dec := json.NewDecoder(r)
	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		return nil, fmt.Errorf("item definitions: expected a JSON object")
	}
	out := &itemIndex{Armor: map[uint32]armorDef{}, Weapons: map[uint32]weaponDef{}, Perks: map[uint32]uint32{}, PerkNames: map[uint32]string{}, PerkCats: map[uint32]string{}}
	classes := map[string]uint32{}
	for dec.More() {
		kt, err := dec.Token()
		if err != nil {
			return nil, err
		}
		key, _ := kt.(string)
		var d struct {
			DisplayProperties struct {
				Name string `json:"name"`
			} `json:"displayProperties"`
			DisplaySource   string `json:"displaySource"`
			CollectibleHash uint32 `json:"collectibleHash"`
			ItemType        int    `json:"itemType"`
			ItemSubType     int    `json:"itemSubType"`
			ClassType       int    `json:"classType"`
			Inventory       struct {
				TierTypeName string `json:"tierTypeName"`
			} `json:"inventory"`
			Plug *struct {
				PlugCategoryIdentifier string `json:"plugCategoryIdentifier"`
			} `json:"plug"`
		}
		if err := dec.Decode(&d); err != nil {
			return nil, err
		}
		h, err := strconv.ParseUint(key, 10, 32)
		if err != nil {
			continue
		}
		name := d.DisplayProperties.Name
		switch {
		case d.ItemType == armorItemType:
			out.Armor[uint32(h)] = armorDef{Name: name, Class: d.ClassType, Slot: d.ItemSubType, Tier: d.Inventory.TierTypeName}
		case d.ItemType == weaponItemType:
			out.Weapons[uint32(h)] = weaponDef{Name: name, Sub: d.ItemSubType, Tier: d.Inventory.TierTypeName,
				Source: cleanSource(d.DisplaySource), Coll: d.CollectibleHash}
		case d.Plug != nil && name != "" && !ignoredPlugCategory(d.Plug.PlugCategoryIdentifier):
			k := name + "|" + d.Plug.PlugCategoryIdentifier
			id, ok := classes[k]
			if !ok {
				id = uint32(len(classes) + 1)
				out.PerkNames[id] = name
				out.PerkCats[id] = d.Plug.PlugCategoryIdentifier
				classes[k] = id
			}
			out.Perks[uint32(h)] = id
		}
	}
	return out, nil
}

// parseArmorIndex returns just the armor part (kept for callers and tests that only need armor).
func parseArmorIndex(r io.Reader) (map[uint32]armorDef, error) {
	ix, err := parseItemIndex(r)
	if err != nil {
		return nil, err
	}
	return ix.Armor, nil
}

package main

// equip_armor: move armor from the vault to a character and equip it. This is the only tool that changes
// anything in the game. It plans first (a dry run, the default) and only acts with confirm=true. It needs
// the "Move or equip Destiny gear" scope on the Bungie app and a signed-in token.

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

type equipPlan struct {
	CharacterID     string         `json:"characterId"`
	Class           string         `json:"class"`
	Equip           []armorPiece   `json:"will_equip"`
	AlreadyEquipped []string       `json:"already_equipped,omitempty"`
	SendToVault     []string       `json:"will_send_to_vault_first,omitempty"`
	Transfers       []string       `json:"will_move_from_vault,omitempty"`
	Replacing       []armorPiece   `json:"currently_equipped_being_replaced,omitempty"`
	UndoItemIDs     []string       `json:"undo_item_ids,omitempty"`
	FinalStats      map[string]int `json:"resulting_stats"`
	FinalPower      int            `json:"resulting_avg_power"`

	toVault    []armorPiece
	toTransfer []armorPiece
	toEquip    []armorPiece
}

type equipResult struct {
	Executed     bool           `json:"executed"`
	Plan         *equipPlan     `json:"plan"`
	SentToVault  []string       `json:"sent_to_vault,omitempty"`
	Transferred  []string       `json:"transferred,omitempty"`
	EquipResults []equipOutcome `json:"equip_results,omitempty"`
	Notes        []string       `json:"notes,omitempty"`
}

type equipOutcome struct {
	Name   string `json:"name"`
	OK     bool   `json:"ok"`
	Status int    `json:"status"`
}

// planEquip validates a requested loadout and works out which pieces must move and equip.
// pieces is every armor piece the player owns; charID/class describe the target character.
// vaultIDs are pieces currently on the character (unequipped) to send to the vault first, to make room.
func planEquip(pieces []armorPiece, charID, class string, ids, vaultIDs []string) (*equipPlan, error) {
	if len(ids) == 0 || len(ids) > 5 {
		return nil, fmt.Errorf("item_ids must contain 1 to 5 armor instance IDs")
	}
	if len(vaultIDs) > 10 {
		return nil, fmt.Errorf("vault_item_ids may list at most 10 pieces")
	}
	byID := map[string]armorPiece{}
	for _, p := range pieces {
		byID[p.InstanceID] = p
	}
	plan := &equipPlan{CharacterID: charID, Class: class}
	slotWant := map[string]armorPiece{}
	for _, id := range ids {
		p, ok := byID[id]
		if !ok {
			return nil, fmt.Errorf("item %s is not an armor piece in this account", id)
		}
		if p.Postmaster {
			return nil, fmt.Errorf("%s is in the Postmaster; pull it out in game first", p.Name)
		}
		if p.Class != class && p.Class != "any" {
			return nil, fmt.Errorf("%s is %s armor, not %s", p.Name, p.Class, class)
		}
		if p.CharID != "" && p.CharID != charID {
			return nil, fmt.Errorf("%s is on a different character (%s); move it to the vault first", p.Name, p.Location)
		}
		if prev, dup := slotWant[p.Slot]; dup {
			return nil, fmt.Errorf("%s and %s are both %s pieces", prev.Name, p.Name, p.Slot)
		}
		slotWant[p.Slot] = p
	}

	requested := map[string]bool{}
	for _, id := range ids {
		requested[id] = true
	}
	seenVault := map[string]bool{}
	for _, id := range vaultIDs {
		p, ok := byID[id]
		switch {
		case !ok:
			return nil, fmt.Errorf("vault_item_ids: %s is not an armor piece in this account", id)
		case p.Postmaster:
			return nil, fmt.Errorf("vault_item_ids: %s is in the Postmaster; pull it out in game first", p.Name)
		case p.CharID != charID:
			return nil, fmt.Errorf("vault_item_ids: %s is not in that character's inventory (%s)", p.Name, p.Location)
		case p.Equipped:
			return nil, fmt.Errorf("vault_item_ids: %s is equipped and cannot be sent to the vault", p.Name)
		case requested[id]:
			return nil, fmt.Errorf("vault_item_ids: %s is also in item_ids", p.Name)
		case seenVault[id]:
			continue
		}
		seenVault[id] = true
		plan.SendToVault = append(plan.SendToVault, p.Name)
		plan.toVault = append(plan.toVault, p)
	}

	// What the character wears now, per slot.
	cur := map[string]armorPiece{}
	for _, p := range pieces {
		if p.Equipped && p.CharID == charID {
			cur[p.Slot] = p
		}
	}
	// Final loadout = requested pieces + whatever stays equipped in the other slots.
	final := map[string]armorPiece{}
	for s, p := range cur {
		final[s] = p
	}
	for s, p := range slotWant {
		final[s] = p
	}
	exotics := 0
	for _, s := range setSlots[:4] {
		if final[s].Tier == "Exotic" {
			exotics++
		}
	}
	if exotics > 1 {
		return nil, fmt.Errorf("that loadout would have %d exotics among helmet/gauntlets/chest/legs; only one is allowed", exotics)
	}

	for _, s := range setSlots {
		want, ok := slotWant[s]
		if !ok {
			continue
		}
		if want.Equipped && want.CharID == charID {
			plan.AlreadyEquipped = append(plan.AlreadyEquipped, want.Name)
			continue
		}
		plan.Equip = append(plan.Equip, want)
		plan.toEquip = append(plan.toEquip, want)
		if want.CharID == "" {
			plan.Transfers = append(plan.Transfers, want.Name)
			plan.toTransfer = append(plan.toTransfer, want)
		}
		if old, ok := cur[s]; ok {
			plan.Replacing = append(plan.Replacing, old)
			plan.UndoItemIDs = append(plan.UndoItemIDs, old.InstanceID)
		}
	}

	plan.FinalStats = map[string]int{}
	power, n := 0, 0
	for _, s := range setSlots {
		p, ok := final[s]
		if !ok {
			continue
		}
		for name, v := range p.Stats {
			plan.FinalStats[name] += v
		}
		power += p.Power
		n++
	}
	if n > 0 {
		plan.FinalPower = power / n
	}
	return plan, nil
}

type equipStatusResp struct {
	Response struct {
		EquipResults []struct {
			ItemInstanceID string `json:"itemInstanceId"`
			EquipStatus    int    `json:"equipStatus"`
		} `json:"equipResults"`
	} `json:"Response"`
}

// runEquip performs the plan: vault -> character transfers, then one bulk equip.
func (c *Client) runEquip(ctx context.Context, mt int64, plan *equipPlan) (*equipResult, error) {
	res := &equipResult{Plan: plan}
	for _, p := range plan.toVault {
		_, err := c.raw(ctx, "/Destiny2/Actions/Items/TransferItem/", nil, map[string]any{
			"itemReferenceHash": p.ItemHash, "stackSize": 1, "transferToVault": true,
			"itemId": p.InstanceID, "characterId": plan.CharacterID, "membershipType": mt,
		})
		if err != nil {
			res.Notes = append(res.Notes, fmt.Sprintf("stopped: could not send %s to the vault: %v", p.Name, err))
			return res, nil
		}
		res.SentToVault = append(res.SentToVault, p.Name)
	}
	for _, p := range plan.toTransfer {
		_, err := c.raw(ctx, "/Destiny2/Actions/Items/TransferItem/", nil, map[string]any{
			"itemReferenceHash": p.ItemHash, "stackSize": 1, "transferToVault": false,
			"itemId": p.InstanceID, "characterId": plan.CharacterID, "membershipType": mt,
		})
		if err != nil {
			res.Notes = append(res.Notes, fmt.Sprintf("stopped: could not move %s from the vault: %v", p.Name, err))
			return res, nil
		}
		res.Transferred = append(res.Transferred, p.Name)
	}
	if len(plan.toEquip) == 0 {
		res.Executed = true
		res.Notes = append(res.Notes, "nothing to equip; the requested pieces are already equipped")
		return res, nil
	}
	ids := make([]string, len(plan.toEquip))
	names := map[string]string{}
	for i, p := range plan.toEquip {
		ids[i] = p.InstanceID
		names[p.InstanceID] = p.Name
	}
	data, err := c.raw(ctx, "/Destiny2/Actions/Items/EquipItems/", nil, map[string]any{
		"itemIds": ids, "characterId": plan.CharacterID, "membershipType": mt,
	})
	if err != nil {
		res.Notes = append(res.Notes, fmt.Sprintf("equip failed: %v (moved pieces stay in the character's inventory)", err))
		return res, nil
	}
	var er equipStatusResp
	if err := json.Unmarshal(data, &er); err != nil {
		return res, fmt.Errorf("equip response: %w", err)
	}
	res.Executed = true
	for _, r := range er.Response.EquipResults {
		res.EquipResults = append(res.EquipResults, equipOutcome{Name: names[r.ItemInstanceID], OK: r.EquipStatus == 1, Status: r.EquipStatus})
		if r.EquipStatus != 1 {
			res.Notes = append(res.Notes, fmt.Sprintf("%s was not equipped (Bungie status %d)", names[r.ItemInstanceID], r.EquipStatus))
		}
	}
	return res, nil
}

func (c *Client) equipArmor(ctx context.Context, mt int64, mid, charID, class string, ids, vaultIDs []string, confirm bool, notes []string) (string, error) {
	idx, err := c.armorIndex(ctx, false)
	if err != nil {
		return "", err
	}
	p, err := c.fetchProfileForArmor(ctx, mt, mid)
	if err != nil {
		return "", err
	}
	// Resolve the character.
	var cids []string
	for cid := range p.Response.Characters.Data {
		cids = append(cids, cid)
	}
	sort.Strings(cids)
	found := ""
	for _, cid := range cids {
		cn := classNames[p.Response.Characters.Data[cid].ClassType]
		if (charID != "" && cid == charID) || (charID == "" && cn == class) {
			found, class = cid, cn
			break
		}
	}
	if found == "" {
		return "", fmt.Errorf("no matching character on this account (character_id=%q class=%q)", charID, class)
	}
	pieces, _ := gatherArmor(p, idx.Items)
	plan, err := planEquip(pieces, found, class, ids, vaultIDs)
	if err != nil {
		return "", err
	}
	if !confirm {
		b := marshalCompact(&equipResult{Executed: false, Plan: plan, Notes: append(notes,
			"DRY RUN: nothing was changed. Call again with confirm=true after the user approves this plan.")})
		return b, nil
	}
	if c.auth == nil {
		return "", fmt.Errorf("OAuth is not configured; equipping needs a signed-in Bungie token")
	}
	if tok, err := c.auth.Token(ctx); err != nil || tok == "" {
		return "", fmt.Errorf("not signed in to Bungie; run `destiny2-mcp auth` first")
	}
	res, err := c.runEquip(ctx, mt, plan)
	if err != nil {
		return "", err
	}
	res.Notes = append(notes, res.Notes...)
	return marshalCompact(res), nil
}

func equipTool(c *Client) (mcp.Tool, server.ToolHandlerFunc) {
	t := mcp.NewTool("equip_armor",
		mcp.WithDescription("CHANGES THE GAME STATE. Equip armor on a character: moves any pieces out of the vault, then equips them. "+
			"Default is a dry run that returns the plan (what moves, what is replaced, resulting stats and power, and the item IDs to undo). "+
			"Only set confirm=true AFTER the user has explicitly approved that exact plan. Requires OAuth with the move/equip scope; "+
			"fails while the character is in an activity. Take item_ids from list_armor or best_armor_set (instanceId)."),
		optMT, optMID,
		mcp.WithArray("item_ids", mcp.Required(), mcp.WithStringItems(), mcp.Description("Armor instance IDs to equip, at most one per slot")),
		mcp.WithString("class", mcp.Enum("titan", "hunter", "warlock"), mcp.Description("Target character's class (or give character_id)")),
		mcp.WithString("character_id", mcp.Description("Target character ID (alternative to class)")),
		mcp.WithArray("vault_item_ids", mcp.WithStringItems(), mcp.Description("Optional: unequipped pieces on this character to send to the vault first, to make room when a slot is full")),
		mcp.WithBoolean("confirm", mcp.Description("false (default) = dry run; true = actually move and equip")),
	)
	h := func(ctx context.Context, r mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		a := args(r.GetArguments())
		fail := func(err error) (*mcp.CallToolResult, error) { return mcp.NewToolResultError(err.Error()), nil }
		var notes []string
		if n := c.redirectPrimary(ctx, a); n != "" {
			notes = append(notes, n)
		}
		mt, mid, _, err := acct(a, false)
		if err != nil {
			return fail(err)
		}
		raw, _ := a["item_ids"].([]any)
		var ids []string
		for _, v := range raw {
			s, _ := v.(string)
			s = strings.TrimSpace(s)
			if !idRe.MatchString(s) {
				return fail(fmt.Errorf("item_ids must be numeric instance IDs"))
			}
			ids = append(ids, s)
		}
		class := strings.ToLower(strings.TrimSpace(fmt.Sprint(a["class"])))
		if class == "<nil>" {
			class = ""
		}
		charID := ""
		if v, ok := a["character_id"].(string); ok && strings.TrimSpace(v) != "" {
			if !idRe.MatchString(strings.TrimSpace(v)) {
				return fail(fmt.Errorf("character_id must be numeric"))
			}
			charID = strings.TrimSpace(v)
		}
		if class == "" && charID == "" {
			class = defaultClass()
		}
		if class == "" && charID == "" {
			return fail(fmt.Errorf("give either class or character_id"))
		}
		if class != "" && class != "titan" && class != "hunter" && class != "warlock" {
			return fail(fmt.Errorf("class must be titan, hunter or warlock"))
		}
		confirm, _ := a["confirm"].(bool)
		var vaultIDs []string
		rawV, _ := a["vault_item_ids"].([]any)
		for _, v := range rawV {
			s, _ := v.(string)
			s = strings.TrimSpace(s)
			if !idRe.MatchString(s) {
				return fail(fmt.Errorf("vault_item_ids must be numeric instance IDs"))
			}
			vaultIDs = append(vaultIDs, s)
		}
		out, err := c.equipArmor(ctx, mt, mid, charID, class, ids, vaultIDs, confirm, notes)
		if err != nil {
			return fail(err)
		}
		return mcp.NewToolResultText(out), nil
	}
	return t, h
}

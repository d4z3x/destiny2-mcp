# destiny2-mcp

MCP server for the Bungie.net Destiny 2 API, read-only except `equip_armor` (18 API tools plus `get_auth_status`, `list_armor`, `best_armor_set`, `review_armor`, `review_weapons`, `find_god_rolls` and `equip_armor`: profiles, characters, items, Bungie Name search, activity
history, manifest definitions, milestones, vendors, historical stats, leaderboards, clans, PGCR).

Go port of [DevNvll/destiny-mcp](https://github.com/DevNvll/destiny-mcp) (MIT; see [LICENSE](LICENSE)). stdio only, so no WebSocket listener.
All ID/path arguments are validated and escaped, and requests are rate-limited to 25 per 10s. The only outbound
traffic is to `www.bungie.net` (the API, plus the public manifest file used by the armor/weapon tools) and, only for `review_weapons`, the wish list URL.

Env: `BUNGIE_API_KEY` (required, free at https://www.bungie.net/en/Application)

`destiny2-mcp --version` prints the version (release builds report their tag; local builds report `dev`).

## Install

```sh
go install github.com/d4z3x/destiny2-mcp@latest      # or: go build -o destiny2-mcp .
```

Add it to an MCP client (Claude Desktop / Claude Code style config):

```json
{
  "mcpServers": {
    "destiny2": {
      "command": "destiny2-mcp",
      "env": { "BUNGIE_API_KEY": "your-key", "BUNGIE_DEFAULT_CLASS": "titan" }
    }
  }
}
```

## Optional: OAuth (vault and inventories)

Without OAuth only public data works. Your vault (component 102) and character inventories (201) are private and
need you to sign in once. Equipped gear (205) is public.

1. On your app at bungie.net/en/Application: set **OAuth Client Type** to *Confidential*, add an **https Redirect
   URL** (it doesn't need to serve anything), and tick **Read your Destiny 2 information**.
2. Set `BUNGIE_CLIENT_ID`, `BUNGIE_CLIENT_SECRET` and, optionally, `BUNGIE_TOKEN_FILE`
   (default `~/.destiny2-mcp-token.json`, written with mode 0600) in the server's env.
3. Run `destiny2-mcp auth` to get a sign-in URL, approve it in a browser, then run
   `destiny2-mcp auth '<full URL your browser ends up on>'` to save the token.

The server refreshes the access token automatically (refresh tokens last about 90 days; after that re-run
`auth`). The `get_auth_status` tool reports whether you're signed in, and never returns a token. The scope is
read-only: nothing can move or equip items.

Build: `go build -o destiny2-mcp .`

## list_armor

One call returns every armor piece (vault, character inventories, equipped) with its six stats, location and power,
filtered and sorted server-side: `class`, `slot`, `tier`, `min_total`, `min_<stat>`, `sort_by`, `limit`. Item names,
classes and slots come from Bungie's manifest; the armor-only index is cached under `BUNGIE_CACHE_DIR`
(default: the user cache dir) and rebuilt when the game's manifest version changes (checked at most daily, or with
`refresh`). The first call after install downloads the manifest once. Vault and unequipped gear need OAuth.
Stat names are the classic ones; in-game (Armor 3.0) they read mobility=Weapons, resilience=Health,
recovery=Class, discipline=Grenade, intellect=Super, strength=Melee.

## best_armor_set

Finds the best five-piece loadout (one per slot) for a class. A character's stat is the sum of its five pieces, so
`min_<stat>` here is a character-level target (e.g. `min_resilience=100`); results are ranked by `maximize`
(stats in priority order). At most one exotic among helmet/gauntlets/chest/legs (an exotic class item is allowed in
addition); `exclude_exotic` and `require_exotic` (name substring) are supported. Each piece's stats include its
current mods; subclass fragments are not counted. If the targets can't be met together it reports the per-stat upper
bound. The search prunes dominated pieces and caps candidates per slot, and is tested against brute force.

## Cross-save redirect

With cross-save only one platform profile (the primary) holds the real gear; the others are empty shadows. If
`list_armor`, `best_armor_set`, `get_destiny_profile`, `get_destiny_character` or `get_destiny_item` is given a
shadow profile, the server looks up the primary via `LinkedProfiles` (cached per process), uses it instead, and
says so in the result `notes` (armor tools) or on stderr (the others). It fails open: if the lookup errors, the
original profile is used. The other tools are untouched.

## equip_armor (changes the game)

Moves armor out of the vault to a character and equips it. It is the only tool that changes anything. It needs the
"Move or equip Destiny gear" scope on your Bungie app and a signed-in token. The default is a **dry run** that
returns the plan: what moves, what gets replaced, the resulting stats and average power, and the item IDs that undo
it. Nothing happens until it is called again with `confirm=true`, which a client should only do after the user has
approved that exact plan. It validates the request first (right class, one piece per slot, at most one exotic among
helmet/gauntlets/chest/legs, nothing on a different character) and stops before equipping if a transfer fails.
Bungie refuses equips while the character is in an activity. If a slot on the character is full, pass
`vault_item_ids` (unequipped pieces on that character) and they are sent to the vault first; the dry run lists them.

## Default class

Set `BUNGIE_DEFAULT_CLASS` (`titan`, `hunter` or `warlock`) and `list_armor`, `best_armor_set` and `equip_armor`
use it when a call doesn't name a class. `list_armor` accepts `class: "all"` to see every class.

## Cleaning out your vault: review_weapons and review_armor

Both are read-only. They cover the vault, every character's inventory, the **Postmaster** and equipped gear, and
never move, lock or delete anything. (Neither the Bungie API nor DIM can dismantle for you; you do that in game.)

**review_weapons** compares your weapons with a DIM wish list of community god rolls. The default list is
[Choosy Voltron](https://github.com/48klocs/dim-wish-list-sources); set `BUNGIE_WISHLIST_URL` to any DIM wish list
URL or local file to use another (this adds raw.githubusercontent.com as a host the server contacts; the list is
cached on disk for 24h). It reports each weapon as `god_roll`, `not_god_roll` or `not_covered` (the list has no
entry, which doesn't mean the roll is bad), and for every `not_god_roll` it names the perks the closest list roll
has that yours lacks. `mode` can be `pve` or `pvp`. Perks are compared by name and category, so Enhanced and base
versions count as the same perk. Pass `weapon` (e.g. `"Pluperfect"`; partial names work) to check just that
weapon: every owned copy, equipped ones included, with its location, power, selected perks (`active_perks`), all
perks it can swap to, the list roll it satisfies (`matched_roll`, `matched_notes`, `active_is_god_roll`) or the
perks the closest roll has that it lacks; weapons reissued under a new hash are matched by name and flagged
`matched_by: name` (lower confidence). Equipped weapons are judged too and listed separately under `equipped`, with
their active and available perks; they are kept out of the summary and review lists, which are about what you might
dismantle. On a `god_roll` weapon, `active_is_god_roll: false` means the roll is among its options but not selected.

**find_god_rolls** looks up the god rolls for one weapon by name (`weapon: "Fatebringer"`), from the same wish list,
with no account or sign-in needed. Each roll in the result is a set of perk names (a copy needs all of them), with
PvE/PvP tags and the list author's notes when present. Matching is case-insensitive; a partial name returns every
weapon containing all the words. `by_slot` groups every perk the list accepts by slot (barrel, magazine,
trait...). Big lists enumerate nearly every combination, so when some rolls carry author notes, `highlighted` gives
the perks from just those curated rolls and `god_rolls` lists them first. The game doesn't separate trait column 1 from 2,
so both show as `trait`, and wish lists don't cover masterworks. It also reports `drops_from`, the game's own source text for the weapon (raid,
activity, vendor, destination...), taken from the manifest's collectible definitions (one extra, small download when
the item index is rebuilt); weapons the game gives no source for simply omit it. `mode` (`pve`/`pvp`), `max_weapons` and `max_rolls` narrow the output.

**review_armor** sorts armor per class into `keep`, `spare` and `dominated`. A piece is *dominated* when another
piece in the same slot is at least as good in all six stats (exotics are only compared with the same exotic); the
listing shows what beats it, with its Power. *Keep* means it appears in a best set for some stat goal (every
combination of three stats at 100, plus each stat on its own) or is equipped; *spare* is everything else. It looks at
stats only, so armor set bonuses and tuning are not considered.

**In DIM itself:** once a wish list is loaded (Settings → Wish List), `is:weapon -is:wishlist -is:wishlistunknown`
finds weapons the list covers where your roll isn't on it, and `is:wishlistunknown` finds weapons the list doesn't cover.

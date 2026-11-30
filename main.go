// destiny2-mcp: read-only MCP server for the Bungie.net Destiny 2 API.
// Go port of github.com/DevNvll/destiny-mcp (stdio only; no WebSocket mode).
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

const baseURL = "https://www.bungie.net/Platform"

var (
	idRe   = regexp.MustCompile(`^[0-9]{1,24}$`)
	nameRe = regexp.MustCompile(`^[A-Za-z0-9_]{1,64}$`)
)

// limiter is a sliding-window rate limiter (Bungie allows ~25 req / 10s).
type limiter struct {
	mu     sync.Mutex
	max    int
	window time.Duration
	hits   []time.Time
}

func (l *limiter) wait(ctx context.Context) error {
	for {
		l.mu.Lock()
		now := time.Now()
		keep := l.hits[:0]
		for _, t := range l.hits {
			if now.Sub(t) < l.window {
				keep = append(keep, t)
			}
		}
		l.hits = keep
		if len(l.hits) < l.max {
			l.hits = append(l.hits, now)
			l.mu.Unlock()
			return nil
		}
		d := l.window - now.Sub(l.hits[0])
		l.mu.Unlock()
		select {
		case <-time.After(d):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

type Client struct {
	key  string
	http *http.Client
	lim  *limiter
	auth *tokenSource // nil = public (API-key-only) mode

	idxMu sync.Mutex
	idx   *armorIndex // lazily loaded/built by list_armor

	base string // API base URL; empty means the real Bungie API (tests override it)

	primMu  sync.Mutex
	primary map[string]primaryInfo // cross-save lookups, keyed "type:id"

	wlMu  sync.Mutex
	wl    *wishlist // parsed wish list for review_weapons
	wlSrc string
	wlAt  time.Time
}

// call performs a GET (body == nil) or a JSON POST (body != nil) and returns indented JSON.
func (c *Client) call(ctx context.Context, path string, q url.Values, body any) (string, error) {
	data, err := c.raw(ctx, path, q, body)
	if err != nil {
		return "", err
	}
	var out any
	_ = json.Unmarshal(data, &out)
	pretty, _ := json.MarshalIndent(out, "", "  ")
	return string(pretty), nil
}

// raw performs the request and returns the verified response body untouched.
func (c *Client) raw(ctx context.Context, path string, q url.Values, body any) ([]byte, error) {
	if err := c.lim.wait(ctx); err != nil {
		return nil, err
	}
	u := c.apiBase() + path
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	method, rdr := "GET", io.Reader(nil)
	if body != nil {
		b, _ := json.Marshal(body)
		method, rdr = "POST", bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, u, rdr)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("X-API-Key", c.key)
	if c.auth != nil {
		tok, err := c.auth.Token(ctx)
		if err != nil {
			return nil, err
		}
		if tok != "" {
			req.Header.Set("Authorization", "Bearer "+tok)
		}
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 96<<20))
	if resp.StatusCode == 429 {
		return nil, fmt.Errorf("rate limit exceeded, wait before making more requests")
	}
	var env struct {
		ErrorCode int    `json:"ErrorCode"`
		Message   string `json:"Message"`
	}
	parseErr := json.Unmarshal(data, &env)
	if resp.StatusCode == 401 {
		return nil, fmt.Errorf("Bungie rejected the credentials (HTTP 401): %s; re-run `destiny2-mcp auth` if you use OAuth", env.Message)
	}
	// Bungie reports some client errors (e.g. invalid API key) as HTTP 500 with a JSON body.
	if parseErr != nil || env.ErrorCode == 0 {
		if resp.StatusCode >= 500 {
			return nil, fmt.Errorf("Bungie API server error (%d), try again later", resp.StatusCode)
		}
		return nil, fmt.Errorf("bungie: HTTP %d, unparseable response", resp.StatusCode)
	}
	if env.ErrorCode != 1 {
		return nil, fmt.Errorf("Bungie API error: %s", env.Message)
	}
	return data, nil
}

// ---- argument helpers (all path-bound values are validated, then escaped) ----

type args map[string]any

func (a args) id(k string) (string, error) {
	var s string
	switch v := a[k].(type) {
	case string:
		s = v
	case float64:
		s = strconv.FormatFloat(v, 'f', -1, 64)
	}
	if !idRe.MatchString(s) {
		return "", fmt.Errorf("%s must be a numeric ID", k)
	}
	return s, nil
}

func (a args) num(k string) (int64, bool, error) {
	v, ok := a[k]
	if !ok || v == nil {
		return 0, false, nil
	}
	f, ok := v.(float64)
	if !ok || f != float64(int64(f)) {
		return 0, false, fmt.Errorf("%s must be an integer", k)
	}
	return int64(f), true, nil
}

func (a args) reqNum(k string) (int64, error) {
	n, ok, err := a.num(k)
	if err != nil {
		return 0, err
	}
	if !ok {
		return 0, fmt.Errorf("%s is required", k)
	}
	return n, nil
}

func (a args) nums(k string, def []int64) ([]int64, error) {
	v, ok := a[k]
	if !ok || v == nil {
		return def, nil
	}
	arr, ok := v.([]any)
	if !ok {
		return nil, fmt.Errorf("%s must be an array of integers", k)
	}
	out := make([]int64, 0, len(arr))
	for _, e := range arr {
		f, ok := e.(float64)
		if !ok || f != float64(int64(f)) {
			return nil, fmt.Errorf("%s must be an array of integers", k)
		}
		out = append(out, int64(f))
	}
	return out, nil
}

func join(n []int64) string {
	s := make([]string, len(n))
	for i, v := range n {
		s[i] = strconv.FormatInt(v, 10)
	}
	return strings.Join(s, ",")
}

func (a args) str(k string) (string, error) {
	s, _ := a[k].(string)
	if strings.TrimSpace(s) == "" {
		return "", fmt.Errorf("%s is required", k)
	}
	return s, nil
}

// handler builds the request path and query from validated args.
type handler func(a args) (path string, q url.Values, err error)

// acct validates the common /{membershipType}/.../{membershipId} prefix.
func acct(a args, withChar bool) (mt int64, mid, cid string, err error) {
	if mt, err = a.reqNum("membershipType"); err != nil {
		return
	}
	if mid, err = a.id("membershipId"); err != nil {
		return
	}
	if withChar {
		cid, err = a.id("characterId")
	}
	return
}

type tool struct {
	t mcp.Tool
	h handler
}

var (
	optMT  = mcp.WithNumber("membershipType", mcp.Required(), mcp.Description("Platform membership type (1=Xbox, 2=PSN, 3=Steam, 4=Blizzard, 5=Stadia, 6=Epic, 254=BungieNext)"))
	optMID = mcp.WithString("membershipId", mcp.Required(), mcp.Description("Platform-specific membership ID"))
	optCID = mcp.WithString("characterId", mcp.Required(), mcp.Description("Character ID"))
)

func comps(desc string) mcp.ToolOption {
	return mcp.WithArray("components", mcp.WithNumberItems(), mcp.Description(desc))
}

func tools() []tool {
	return []tool{
		{mcp.NewTool("get_destiny_profile", mcp.WithDescription("Get Destiny 2 profile information for a player"), optMT, optMID,
			comps("Component types (100=Profiles, 200=Characters, 201=CharacterInventories, ...). Default [100,200]")),
			func(a args) (string, url.Values, error) {
				mt, mid, _, err := acct(a, false)
				if err != nil {
					return "", nil, err
				}
				c, err := a.nums("components", []int64{100, 200})
				return fmt.Sprintf("/Destiny2/%d/Profile/%s/", mt, mid), url.Values{"components": {join(c)}}, err
			}},
		{mcp.NewTool("get_destiny_character", mcp.WithDescription("Get detailed information about a specific Destiny 2 character"), optMT, optMID, optCID,
			comps("Component types to include. Default [200]")),
			func(a args) (string, url.Values, error) {
				mt, mid, cid, err := acct(a, true)
				if err != nil {
					return "", nil, err
				}
				c, err := a.nums("components", []int64{200})
				return fmt.Sprintf("/Destiny2/%d/Profile/%s/Character/%s/", mt, mid, cid), url.Values{"components": {join(c)}}, err
			}},
		{mcp.NewTool("get_destiny_item", mcp.WithDescription("Get detailed information about a specific Destiny 2 item"), optMT, optMID,
			mcp.WithString("itemInstanceId", mcp.Required(), mcp.Description("Item instance ID")),
			comps("Component types to include. Default [300]")),
			func(a args) (string, url.Values, error) {
				mt, mid, _, err := acct(a, false)
				if err != nil {
					return "", nil, err
				}
				iid, err := a.id("itemInstanceId")
				if err != nil {
					return "", nil, err
				}
				c, err := a.nums("components", []int64{300})
				return fmt.Sprintf("/Destiny2/%d/Profile/%s/Item/%s/", mt, mid, iid), url.Values{"components": {join(c)}}, err
			}},
		{mcp.NewTool("get_activity_history", mcp.WithDescription("Get activity history for a Destiny 2 character"), optMT, optMID, optCID,
			mcp.WithNumber("count", mcp.Description("Number of activities to return (default 25)")),
			mcp.WithNumber("mode", mcp.Description("Activity mode filter (optional)")),
			mcp.WithNumber("page", mcp.Description("Page number for pagination (optional)"))),
			func(a args) (string, url.Values, error) {
				mt, mid, cid, err := acct(a, true)
				if err != nil {
					return "", nil, err
				}
				q := url.Values{}
				cnt, ok, err := a.num("count")
				if err != nil {
					return "", nil, err
				}
				if !ok {
					cnt = 25
				}
				q.Set("count", strconv.FormatInt(cnt, 10))
				for _, k := range []string{"mode", "page"} {
					n, ok, err := a.num(k)
					if err != nil {
						return "", nil, err
					}
					if ok {
						q.Set(k, strconv.FormatInt(n, 10))
					}
				}
				return fmt.Sprintf("/Destiny2/%d/Account/%s/Character/%s/Stats/Activities/", mt, mid, cid), q, nil
			}},
		{mcp.NewTool("get_destiny_manifest", mcp.WithDescription("Get the Destiny 2 manifest containing game definitions and metadata")),
			func(a args) (string, url.Values, error) { return "/Destiny2/Manifest/", nil, nil }},
		{mcp.NewTool("get_linked_profiles", mcp.WithDescription("Get linked profiles for a Destiny 2 player across platforms"), optMT, optMID),
			func(a args) (string, url.Values, error) {
				mt, mid, _, err := acct(a, false)
				return fmt.Sprintf("/Destiny2/%d/Profile/%s/LinkedProfiles/", mt, mid), nil, err
			}},
		{mcp.NewTool("get_destiny_entity_definition", mcp.WithDescription("Get definition data for a specific Destiny 2 entity (weapons, armor, etc.)"),
			mcp.WithString("entityType", mcp.Required(), mcp.Description("Entity type (DestinyInventoryItemDefinition, DestinyActivityDefinition, etc.)")),
			mcp.WithNumber("hashIdentifier", mcp.Required(), mcp.Description("Hash identifier for the entity"))),
			func(a args) (string, url.Values, error) {
				et, _ := a["entityType"].(string)
				if !nameRe.MatchString(et) {
					return "", nil, fmt.Errorf("entityType must be alphanumeric (e.g. DestinyInventoryItemDefinition)")
				}
				h, err := a.reqNum("hashIdentifier")
				return fmt.Sprintf("/Destiny2/Manifest/%s/%d/", et, h), nil, err
			}},
		{mcp.NewTool("get_public_milestones", mcp.WithDescription("Get current public milestones available to all players")),
			func(a args) (string, url.Values, error) { return "/Destiny2/Milestones/", nil, nil }},
		{mcp.NewTool("get_public_milestone_content", mcp.WithDescription("Get detailed content for a specific milestone"),
			mcp.WithNumber("milestoneHash", mcp.Required(), mcp.Description("Milestone hash identifier"))),
			func(a args) (string, url.Values, error) {
				h, err := a.reqNum("milestoneHash")
				return fmt.Sprintf("/Destiny2/Milestones/%d/Content/", h), nil, err
			}},
		{mcp.NewTool("get_public_vendors", mcp.WithDescription("Get public vendor information and their current inventories"),
			comps("Vendor component types (400=Vendors, 401=VendorCategories, 402=VendorSales). Default [400,401,402]")),
			func(a args) (string, url.Values, error) {
				c, err := a.nums("components", []int64{400, 401, 402})
				return "/Destiny2/Vendors/", url.Values{"components": {join(c)}}, err
			}},
		{mcp.NewTool("get_historical_stats", mcp.WithDescription("Get historical game statistics for a character"), optMT, optMID, optCID,
			mcp.WithNumber("periodType", mcp.Description("Period type (0=None, 1=Daily, 2=Weekly, 3=Monthly)")),
			mcp.WithArray("modes", mcp.WithNumberItems(), mcp.Description("Game mode filters")),
			mcp.WithArray("groups", mcp.WithNumberItems(), mcp.Description("Stat group filters"))),
			func(a args) (string, url.Values, error) {
				mt, mid, cid, err := acct(a, true)
				if err != nil {
					return "", nil, err
				}
				q := url.Values{}
				p, ok, err := a.num("periodType")
				if err != nil {
					return "", nil, err
				}
				if ok {
					q.Set("periodType", strconv.FormatInt(p, 10))
				}
				for _, k := range []string{"modes", "groups"} {
					n, err := a.nums(k, nil)
					if err != nil {
						return "", nil, err
					}
					if len(n) > 0 {
						q.Set(k, join(n))
					}
				}
				return fmt.Sprintf("/Destiny2/%d/Account/%s/Character/%s/Stats/", mt, mid, cid), q, nil
			}},
		{mcp.NewTool("get_leaderboards", mcp.WithDescription("Get leaderboard data for a player"), optMT, optMID,
			mcp.WithNumber("maxtop", mcp.Description("Maximum number of top entries to return")),
			mcp.WithString("modes", mcp.Description("Game modes to include")),
			mcp.WithString("statid", mcp.Description("Stat ID to query"))),
			func(a args) (string, url.Values, error) {
				mt, mid, _, err := acct(a, false)
				if err != nil {
					return "", nil, err
				}
				q := url.Values{}
				n, ok, err := a.num("maxtop")
				if err != nil {
					return "", nil, err
				}
				if ok {
					q.Set("maxtop", strconv.FormatInt(n, 10))
				}
				for _, k := range []string{"modes", "statid"} {
					if s, _ := a[k].(string); s != "" {
						q.Set(k, s)
					}
				}
				return fmt.Sprintf("/Destiny2/Stats/Leaderboards/%d/%s/", mt, mid), q, nil
			}},
		{mcp.NewTool("search_destiny_player_by_bungie_name", mcp.WithDescription("Search for a Destiny player using their Bungie Name and discriminator"),
			mcp.WithNumber("membershipType", mcp.Required(), mcp.Description("Platform membership type")),
			mcp.WithString("displayName", mcp.Required(), mcp.Description("Bungie display name")),
			mcp.WithNumber("displayNameCode", mcp.Required(), mcp.Description("Bungie name code (discriminator)"))),
			func(a args) (string, url.Values, error) {
				mt, err := a.reqNum("membershipType")
				if err != nil {
					return "", nil, err
				}
				n, err := a.str("displayName")
				if err != nil {
					return "", nil, err
				}
				code, err := a.reqNum("displayNameCode")
				// Bungie requires a POST with a JSON body for this endpoint; main() converts these values.
				return fmt.Sprintf("/Destiny2/SearchDestinyPlayerByBungieName/%d/", mt),
					url.Values{"displayName": {n}, "displayNameCode": {strconv.FormatInt(code, 10)}}, err
			}},
		{mcp.NewTool("get_clan_weekly_reward_state", mcp.WithDescription("Get weekly reward state for a clan"),
			mcp.WithString("groupId", mcp.Required(), mcp.Description("Clan group ID"))),
			func(a args) (string, url.Values, error) {
				g, err := a.id("groupId")
				return fmt.Sprintf("/Destiny2/Clan/%s/WeeklyRewardState/", g), nil, err
			}},
		{mcp.NewTool("get_clan_banner_source", mcp.WithDescription("Get the dictionary of available clan banner options")),
			func(a args) (string, url.Values, error) { return "/Destiny2/Clan/ClanBannerDictionary/", nil, nil }},
		{mcp.NewTool("get_aggregate_activity_stats", mcp.WithDescription("Get aggregate activity statistics for a character"), optMT, optMID, optCID),
			func(a args) (string, url.Values, error) {
				mt, mid, cid, err := acct(a, true)
				return fmt.Sprintf("/Destiny2/%d/Account/%s/Character/%s/Stats/AggregateActivityStats/", mt, mid, cid), nil, err
			}},
		{mcp.NewTool("get_unique_weapon_history", mcp.WithDescription("Get unique weapon usage history for a character"), optMT, optMID, optCID),
			func(a args) (string, url.Values, error) {
				mt, mid, cid, err := acct(a, true)
				return fmt.Sprintf("/Destiny2/%d/Account/%s/Character/%s/Stats/UniqueWeapons/", mt, mid, cid), nil, err
			}},
		{mcp.NewTool("get_post_game_carnage_report", mcp.WithDescription("Get detailed Post-Game Carnage Report (PGCR) for a specific activity instance, including all participants, stats and loadouts"),
			mcp.WithString("activityId", mcp.Required(), mcp.Description("Activity instance ID (instanceId from activity history)"))),
			func(a args) (string, url.Values, error) {
				id, err := a.id("activityId")
				return fmt.Sprintf("/Destiny2/Stats/PostGameCarnageReport/%s/", id), nil, err
			}},
	}
}

func main() {
	if versionRequested(os.Args[1:]) {
		fmt.Println(versionLine())
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "auth" {
		os.Exit(runAuth(os.Args[2:]))
	}
	key := os.Getenv("BUNGIE_API_KEY")
	if key == "" {
		log.Fatal("BUNGIE_API_KEY is required (https://www.bungie.net/en/Application)")
	}
	ts := newTokenSource(key)
	c := &Client{key: key, http: &http.Client{Timeout: 30 * time.Second}, lim: &limiter{max: 25, window: 10 * time.Second}, auth: ts}
	s := server.NewMCPServer("destiny2-mcp", buildVersion(), server.WithToolCapabilities(false))

	s.AddTool(armorTool(c))
	s.AddTool(armorSetTool(c))
	s.AddTool(equipTool(c))
	s.AddTool(reviewArmorTool(c))
	s.AddTool(reviewWeaponsTool(c))
	s.AddTool(findGodRollsTool(c))
	// Warm the armor index in the background so the first list_armor call is fast.
	go func() { _, _ = c.armorIndex(context.Background(), false) }()

	s.AddTool(mcp.NewTool("get_auth_status",
		mcp.WithDescription("Report whether the server is signed in to Bungie via OAuth. Vault and character inventory components (102, 201) only work when signed in.")),
		func(ctx context.Context, r mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			b, _ := json.MarshalIndent(ts.Status(), "", "  ")
			return mcp.NewToolResultText(string(b)), nil
		})

	for _, t := range tools() {
		h, name := t.h, t.t.Name
		s.AddTool(t.t, func(ctx context.Context, r mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			a := args(r.GetArguments())
			if redirectTools[name] {
				c.redirectPrimary(ctx, a)
			}
			path, q, err := h(a)
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			var body any
			if name == "search_destiny_player_by_bungie_name" {
				code, _ := strconv.Atoi(q.Get("displayNameCode"))
				body = map[string]any{"displayName": q.Get("displayName"), "displayNameCode": code}
				q = nil
			}
			out, err := c.call(ctx, path, q, body)
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			return mcp.NewToolResultText(out), nil
		})
	}
	if err := server.ServeStdio(s); err != nil {
		log.Fatal(err)
	}
}

package main

// DIM-format wish lists ("god roll" lists). A line looks like
//   dimwishlist:item=437854391&perks=1840239774,732557052#notes:text|tags:pve,mkb
// meaning: this weapon with all of these perks is a wanted roll.

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const defaultWishlistURL = "https://raw.githubusercontent.com/48klocs/dim-wish-list-sources/master/choosy_voltron.txt"

const (
	tagPvE uint8 = 1 << iota
	tagPvP
)

const wishlistFreshness = 24 * time.Hour

type wlRule struct {
	perks []uint32 // raw perk hashes as written in the list
	tags  uint8    // 0 = no PvE/PvP tag (counts for both)
	notes string   // free text after "#notes:", if any
}

type wishlist struct {
	rules map[uint32][]wlRule
	lines int
}

// parseWishlist reads a DIM wish list. Wildcard items (negative hash) and "trash" perks (negative hash)
// are skipped: this tool only looks for wanted rolls.
func parseWishlist(r io.Reader) (*wishlist, error) {
	wl := &wishlist{rules: map[uint32][]wlRule{}}
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 1<<20), 8<<20)
	for sc.Scan() {
		line := sc.Text()
		if !strings.HasPrefix(line, "dimwishlist:") {
			continue
		}
		body := line[len("dimwishlist:"):]
		var tags uint8
		if i := strings.Index(body, "|tags:"); i >= 0 {
			for _, t := range strings.Split(strings.ToLower(body[i+len("|tags:"):]), ",") {
				switch strings.TrimSpace(t) {
				case "pve":
					tags |= tagPvE
				case "pvp":
					tags |= tagPvP
				}
			}
			body = body[:i]
		}
		var notes string
		if i := strings.Index(body, "#notes:"); i >= 0 {
			notes = strings.TrimSpace(body[i+len("#notes:"):])
		}
		if i := strings.Index(body, "#"); i >= 0 {
			body = body[:i]
		}
		var item uint32
		var perks []uint32
		ok, negative := false, false
		for _, kv := range strings.Split(body, "&") {
			k, v, found := strings.Cut(kv, "=")
			if !found {
				continue
			}
			switch k {
			case "item":
				n, err := strconv.ParseInt(v, 10, 64)
				if err != nil || n < 0 {
					negative = true
					continue
				}
				item, ok = uint32(n), true
			case "perks":
				for _, ps := range strings.Split(v, ",") {
					ps = strings.TrimSpace(ps)
					if ps == "" {
						continue
					}
					if strings.HasPrefix(ps, "-") {
						negative = true
						break
					}
					n, err := strconv.ParseUint(ps, 10, 32)
					if err != nil {
						negative = true
						break
					}
					perks = append(perks, uint32(n))
				}
			}
		}
		if !ok || negative {
			continue
		}
		wl.rules[item] = append(wl.rules[item], wlRule{perks: perks, tags: tags, notes: notes})
		wl.lines++
	}
	return wl, sc.Err()
}

func wishlistURL() string {
	if u := strings.TrimSpace(os.Getenv("BUNGIE_WISHLIST_URL")); u != "" {
		return u
	}
	return defaultWishlistURL
}

func wishlistCachePath(src string) string {
	sum := sha256.Sum256([]byte(src))
	return filepath.Join(filepath.Dir(cacheFile()), "wishlist-"+hex.EncodeToString(sum[:5])+".txt")
}

// loadWishlist returns the parsed wish list from BUNGIE_WISHLIST_URL (default: Choosy Voltron). Remote
// lists are cached on disk for 24h; a local file path is read directly. If a refresh fails, a stale cache is used.
func (c *Client) loadWishlist(ctx context.Context, refresh bool) (*wishlist, string, error) {
	src := wishlistURL()
	c.wlMu.Lock()
	defer c.wlMu.Unlock()
	if c.wl != nil && c.wlSrc == src && !refresh && time.Since(c.wlAt) < wishlistFreshness {
		return c.wl, src, nil
	}
	path := src
	if strings.HasPrefix(src, "http://") || strings.HasPrefix(src, "https://") {
		path = wishlistCachePath(src)
		fi, err := os.Stat(path)
		if err != nil || refresh || time.Since(fi.ModTime()) > wishlistFreshness {
			if derr := downloadTo(ctx, src, path); derr != nil && err != nil {
				return nil, src, fmt.Errorf("wish list download: %w", derr)
			}
		}
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, src, err
	}
	defer f.Close()
	wl, err := parseWishlist(f)
	if err != nil {
		return nil, src, fmt.Errorf("wish list parse: %w", err)
	}
	if wl.lines == 0 {
		return nil, src, fmt.Errorf("wish list %s contains no usable rolls", src)
	}
	c.wl, c.wlSrc, c.wlAt = wl, src, time.Now()
	return wl, src, nil
}

func downloadTo(ctx context.Context, src, path string) error {
	req, err := http.NewRequestWithContext(ctx, "GET", src, nil)
	if err != nil {
		return err
	}
	resp, err := (&http.Client{Timeout: 10 * time.Minute}).Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp := path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(f, io.LimitReader(resp.Body, 256<<20)); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

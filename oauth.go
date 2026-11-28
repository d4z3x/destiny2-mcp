package main

// Optional Bungie OAuth support. Without BUNGIE_CLIENT_ID/BUNGIE_CLIENT_SECRET and a saved token
// the server runs in public (API-key-only) mode. After `destiny2-mcp auth`, every request carries the
// player's bearer token so private components (vault 102, character inventories 201, ...) work.

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	authorizeURL = "https://www.bungie.net/en/OAuth/Authorize"
	tokenURL     = "https://www.bungie.net/platform/app/oauth/token/"
)

var errReauth = errors.New("Bungie authorization expired; re-run `destiny2-mcp auth` to sign in again")

type tokenFile struct {
	AccessToken    string    `json:"access_token"`
	RefreshToken   string    `json:"refresh_token"`
	AccessExpires  time.Time `json:"access_expires"`
	RefreshExpires time.Time `json:"refresh_expires"`
	MembershipID   string    `json:"membership_id"`
}

type tokenSource struct {
	mu       sync.Mutex
	clientID string
	secret   string
	apiKey   string
	path     string
	endpoint string
	http     *http.Client
	tok      *tokenFile
}

// newTokenSource returns nil when OAuth is not configured.
func newTokenSource(apiKey string) *tokenSource {
	id, secret := os.Getenv("BUNGIE_CLIENT_ID"), os.Getenv("BUNGIE_CLIENT_SECRET")
	if id == "" || secret == "" {
		return nil
	}
	path := os.Getenv("BUNGIE_TOKEN_FILE")
	if path == "" {
		home, _ := os.UserHomeDir()
		path = filepath.Join(home, ".destiny2-mcp-token.json")
	}
	return &tokenSource{clientID: id, secret: secret, apiKey: apiKey, path: path, endpoint: tokenURL,
		http: &http.Client{Timeout: 30 * time.Second}}
}

func (t *tokenSource) load() error {
	b, err := os.ReadFile(t.path)
	if err != nil {
		return err
	}
	var tf tokenFile
	if err := json.Unmarshal(b, &tf); err != nil {
		return fmt.Errorf("token file %s is corrupt: %w", t.path, err)
	}
	t.tok = &tf
	return nil
}

func (t *tokenSource) save() error {
	if err := os.MkdirAll(filepath.Dir(t.path), 0o700); err != nil {
		return err
	}
	b, _ := json.MarshalIndent(t.tok, "", "  ")
	tmp := t.path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, t.path)
}

// Token returns a valid access token, refreshing it if needed. ("", nil) means "not signed in":
// the caller proceeds with API-key-only access.
func (t *tokenSource) Token(ctx context.Context) (string, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.tok == nil {
		if err := t.load(); err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return "", nil
			}
			return "", err
		}
	}
	if time.Now().Before(t.tok.AccessExpires.Add(-60 * time.Second)) {
		return t.tok.AccessToken, nil
	}
	if !time.Now().Before(t.tok.RefreshExpires) {
		return "", errReauth
	}
	if err := t.exchange(ctx, url.Values{"grant_type": {"refresh_token"}, "refresh_token": {t.tok.RefreshToken}}); err != nil {
		return "", err
	}
	return t.tok.AccessToken, nil
}

// exchange posts to the token endpoint, stores and saves the result.
func (t *tokenSource) exchange(ctx context.Context, form url.Values) error {
	req, err := http.NewRequestWithContext(ctx, "POST", t.endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	req.SetBasicAuth(t.clientID, t.secret)
	req.Header.Set("X-API-Key", t.apiKey)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := t.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var r struct {
		AccessToken      string `json:"access_token"`
		ExpiresIn        int    `json:"expires_in"`
		RefreshToken     string `json:"refresh_token"`
		RefreshExpiresIn int    `json:"refresh_expires_in"`
		MembershipID     string `json:"membership_id"`
		Error            string `json:"error"`
		ErrorDescription string `json:"error_description"`
	}
	_ = json.Unmarshal(data, &r)
	if resp.StatusCode != 200 || r.AccessToken == "" {
		if form.Get("grant_type") == "refresh_token" && (r.Error == "invalid_grant" || resp.StatusCode == 400 || resp.StatusCode == 401) {
			return errReauth
		}
		return fmt.Errorf("bungie token endpoint: HTTP %d %s %s", resp.StatusCode, r.Error, r.ErrorDescription)
	}
	now := time.Now()
	t.tok = &tokenFile{
		AccessToken:    r.AccessToken,
		RefreshToken:   r.RefreshToken,
		AccessExpires:  now.Add(time.Duration(r.ExpiresIn) * time.Second),
		RefreshExpires: now.Add(time.Duration(r.RefreshExpiresIn) * time.Second),
		MembershipID:   r.MembershipID,
	}
	return t.save()
}

// AuthURL returns the sign-in URL and remembers the CSRF state next to the token file.
func (t *tokenSource) AuthURL() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	state := hex.EncodeToString(b)
	if err := os.MkdirAll(filepath.Dir(t.path), 0o700); err != nil {
		return "", err
	}
	if err := os.WriteFile(t.path+".state", []byte(state), 0o600); err != nil {
		return "", err
	}
	return authorizeURL + "?" + url.Values{"client_id": {t.clientID}, "response_type": {"code"}, "state": {state}}.Encode(), nil
}

// Authorize completes sign-in from the pasted redirect URL (or the bare code).
func (t *tokenSource) Authorize(ctx context.Context, input string) error {
	input = strings.Trim(strings.TrimSpace(input), `"'`)
	code, state := input, ""
	if strings.Contains(input, "code=") {
		q := input
		if u, err := url.Parse(input); err == nil && u.RawQuery != "" {
			q = u.RawQuery
		} else if _, after, ok := strings.Cut(input, "?"); ok {
			q = after
		}
		vals, err := url.ParseQuery(q)
		if err != nil {
			return fmt.Errorf("cannot parse redirect URL: %w", err)
		}
		code, state = vals.Get("code"), vals.Get("state")
	}
	if code == "" {
		return errors.New("no authorization code found in input")
	}
	if state != "" {
		want, err := os.ReadFile(t.path + ".state")
		if err != nil || strings.TrimSpace(string(want)) != state {
			return errors.New("state mismatch: run `destiny2-mcp auth` again to get a fresh sign-in URL")
		}
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if err := t.exchange(ctx, url.Values{"grant_type": {"authorization_code"}, "code": {code}}); err != nil {
		return err
	}
	_ = os.Remove(t.path + ".state")
	return nil
}

// Status describes the sign-in state without exposing any token.
func (t *tokenSource) Status() map[string]any {
	if t == nil {
		return map[string]any{"oauth_configured": false, "signed_in": false,
			"note": "set BUNGIE_CLIENT_ID and BUNGIE_CLIENT_SECRET, then run `destiny2-mcp auth`"}
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.tok == nil {
		_ = t.load()
	}
	if t.tok == nil {
		return map[string]any{"oauth_configured": true, "signed_in": false, "note": "run `destiny2-mcp auth` to sign in"}
	}
	signedIn := time.Now().Before(t.tok.RefreshExpires)
	st := map[string]any{"oauth_configured": true, "signed_in": signedIn, "bungie_membership_id": t.tok.MembershipID,
		"refresh_expires": t.tok.RefreshExpires.UTC().Format(time.RFC3339)}
	if !signedIn {
		st["note"] = "authorization expired; run `destiny2-mcp auth` to sign in again"
	}
	return st
}

// runAuth implements `destiny2-mcp auth [redirect-url-or-code]`.
func runAuth(args []string) int {
	ts := newTokenSource(os.Getenv("BUNGIE_API_KEY"))
	if ts == nil || ts.apiKey == "" {
		fmt.Fprintln(os.Stderr, "BUNGIE_API_KEY, BUNGIE_CLIENT_ID and BUNGIE_CLIENT_SECRET must be set")
		return 1
	}
	if len(args) == 0 {
		u, err := ts.AuthURL()
		if err != nil {
			fmt.Fprintln(os.Stderr, "error:", err)
			return 1
		}
		fmt.Println("1. Open this URL, sign in and approve:\n\n   " + u + "\n")
		fmt.Println("2. Your browser will be sent to your redirect URL (the page may not load; that's fine).")
		fmt.Println("   Copy the full address from the browser bar, then run:")
		fmt.Println()
		fmt.Println("   destiny2-mcp auth '<that full URL>'")
		return 0
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := ts.Authorize(ctx, strings.Join(args, " ")); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		return 1
	}
	fmt.Printf("Signed in. Token saved to %s (refresh valid until %s).\n", ts.path, ts.tok.RefreshExpires.UTC().Format("2006-01-02"))
	return 0
}

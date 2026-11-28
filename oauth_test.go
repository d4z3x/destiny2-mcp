package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// fakeBungie is a token endpoint that counts calls and rotates refresh tokens.
func fakeBungie(t *testing.T, calls *[]url.Values) *httptest.Server {
	t.Helper()
	n := 0
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		if u, p, ok := r.BasicAuth(); !ok || u != "cid" || p != "sec" {
			http.Error(w, `{"error":"invalid_client"}`, 401)
			return
		}
		if r.Header.Get("X-API-Key") != "apikey" {
			http.Error(w, `{"error":"no key"}`, 401)
			return
		}
		*calls = append(*calls, r.PostForm)
		if r.PostForm.Get("grant_type") == "refresh_token" && r.PostForm.Get("refresh_token") != "R1" && r.PostForm.Get("refresh_token") != "R2" {
			w.WriteHeader(400)
			_, _ = w.Write([]byte(`{"error":"invalid_grant"}`))
			return
		}
		n++
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token": "A" + string(rune('0'+n)), "expires_in": 3600,
			"refresh_token": "R" + string(rune('0'+n)), "refresh_expires_in": 7776000, "membership_id": "123",
		})
	}))
}

func newTS(t *testing.T, srv *httptest.Server) *tokenSource {
	t.Helper()
	return &tokenSource{clientID: "cid", secret: "sec", apiKey: "apikey", endpoint: srv.URL,
		path: filepath.Join(t.TempDir(), "sub", "tok.json"), http: srv.Client()}
}

func TestAuthorizeThenRefreshRotates(t *testing.T) {
	var calls []url.Values
	srv := fakeBungie(t, &calls)
	defer srv.Close()
	ts := newTS(t, srv)
	ctx := context.Background()

	// Not signed in yet: public mode, no error.
	if tok, err := ts.Token(ctx); tok != "" || err != nil {
		t.Fatalf("pre-auth: %q %v", tok, err)
	}

	u, err := ts.AuthURL()
	if err != nil || !strings.Contains(u, "client_id=cid") || !strings.Contains(u, "state=") {
		t.Fatalf("authurl: %q %v", u, err)
	}
	state, _ := os.ReadFile(ts.path + ".state")

	// Wrong state is rejected before any network call.
	if err := ts.Authorize(ctx, "https://x.example/cb?code=abc&state=nope"); err == nil || len(calls) != 0 {
		t.Fatalf("state mismatch should fail without calling bungie: %v calls=%d", err, len(calls))
	}
	if err := ts.Authorize(ctx, "https://x.example/cb?code=abc&state="+strings.TrimSpace(string(state))); err != nil {
		t.Fatal(err)
	}
	if calls[0].Get("grant_type") != "authorization_code" || calls[0].Get("code") != "abc" {
		t.Fatalf("exchange form: %v", calls[0])
	}
	if _, err := os.Stat(ts.path + ".state"); err == nil {
		t.Error("state file should be removed after sign-in")
	}
	if fi, _ := os.Stat(ts.path); fi.Mode().Perm() != 0o600 {
		t.Errorf("token file perms %v", fi.Mode().Perm())
	}

	// Fresh token is reused, no extra call.
	if tok, err := ts.Token(ctx); tok != "A1" || err != nil || len(calls) != 1 {
		t.Fatalf("reuse: %q %v calls=%d", tok, err, len(calls))
	}

	// Expired access token triggers refresh and the rotated refresh token is saved.
	ts.tok.AccessExpires = time.Now().Add(-time.Minute)
	if tok, err := ts.Token(ctx); tok != "A2" || err != nil {
		t.Fatalf("refresh: %q %v", tok, err)
	}
	if calls[1].Get("grant_type") != "refresh_token" || calls[1].Get("refresh_token") != "R1" {
		t.Fatalf("refresh form: %v", calls[1])
	}
	ts2 := &tokenSource{path: ts.path}
	if err := ts2.load(); err != nil || ts2.tok.RefreshToken != "R2" {
		t.Fatalf("persisted: %v %+v", err, ts2.tok)
	}

	// Expired refresh token means re-auth is required.
	ts.tok.AccessExpires = time.Now().Add(-time.Minute)
	ts.tok.RefreshExpires = time.Now().Add(-time.Minute)
	if _, err := ts.Token(ctx); err != errReauth {
		t.Fatalf("want errReauth, got %v", err)
	}
	st := ts.Status()
	if st["signed_in"] != false {
		t.Fatalf("status: %v", st)
	}
	for _, v := range st {
		if s, ok := v.(string); ok && (strings.Contains(s, "A2") || strings.Contains(s, "R2")) {
			t.Fatalf("status leaks token: %v", st)
		}
	}
}

func TestAuthorizeAcceptsBareCodeAndQueryOnly(t *testing.T) {
	var calls []url.Values
	srv := fakeBungie(t, &calls)
	defer srv.Close()
	ts := newTS(t, srv)
	for _, in := range []string{"abc123", "'abc123'", "?code=abc123", "code=abc123&state="} {
		calls = nil
		if err := ts.Authorize(context.Background(), in); err != nil || calls[0].Get("code") != "abc123" {
			t.Errorf("%q: err=%v calls=%v", in, err, calls)
		}
	}
	if err := ts.Authorize(context.Background(), "  "); err == nil {
		t.Error("empty input should fail")
	}
}

func TestStatusNilSource(t *testing.T) {
	var ts *tokenSource
	if st := ts.Status(); st["oauth_configured"] != false {
		t.Fatalf("%v", st)
	}
}

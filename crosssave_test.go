package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const linked = `{"ErrorCode":1,"Message":"Ok","Response":{"profiles":[
 {"membershipType":2,"membershipId":"222","crossSaveOverride":2,"isCrossSavePrimary":true,"isOverridden":false},
 {"membershipType":3,"membershipId":"333","crossSaveOverride":2,"isCrossSavePrimary":false,"isOverridden":true}]}}`

func testClient(t *testing.T, h http.HandlerFunc) (*Client, *httptest.Server) {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return &Client{key: "k", http: srv.Client(), lim: &limiter{max: 1000, window: time.Second}, base: srv.URL}, srv
}

func TestRedirectToCrossSavePrimary(t *testing.T) {
	var calls int32
	c, _ := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		if !strings.HasSuffix(r.URL.Path, "/LinkedProfiles/") {
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		_, _ = w.Write([]byte(linked))
	})
	ctx := context.Background()

	// Shadow (Steam) profile is redirected to the PSN primary.
	a := args{"membershipType": 3.0, "membershipId": "333", "class": "titan"}
	note := c.redirectPrimary(ctx, a)
	if a["membershipType"] != 2.0 || a["membershipId"] != "222" || !strings.Contains(note, "3/333") || !strings.Contains(note, "2/222") {
		t.Fatalf("redirect: %v note=%q", a, note)
	}
	if a["class"] != "titan" {
		t.Error("other args must be untouched")
	}

	// The primary itself is left alone; repeated lookups hit the cache, not the API.
	a2 := args{"membershipType": 2.0, "membershipId": "222"}
	if n := c.redirectPrimary(ctx, a2); n != "" || a2["membershipId"] != "222" {
		t.Fatalf("primary changed: %v %q", a2, n)
	}
	c.redirectPrimary(ctx, args{"membershipType": 3.0, "membershipId": "333"})
	c.redirectPrimary(ctx, args{"membershipType": 3.0, "membershipId": "333"})
	if got := atomic.LoadInt32(&calls); got != 2 { // one lookup per distinct profile
		t.Fatalf("api calls = %d, want 2", got)
	}
}

func TestRedirectFailsOpen(t *testing.T) {
	var calls int32
	c, _ := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		w.WriteHeader(500)
		_, _ = w.Write([]byte(`{"ErrorCode":2101,"Message":"bad key"}`))
	})
	a := args{"membershipType": 3.0, "membershipId": "333"}
	if n := c.redirectPrimary(context.Background(), a); n != "" || a["membershipId"] != "333" || a["membershipType"] != 3.0 {
		t.Fatalf("should leave args unchanged on error: %v %q", a, n)
	}
	// Errors are not cached: the next call tries again.
	c.redirectPrimary(context.Background(), a)
	if atomic.LoadInt32(&calls) != 2 {
		t.Fatalf("calls = %d, want 2", calls)
	}
	// Invalid arguments never reach the API.
	before := atomic.LoadInt32(&calls)
	c.redirectPrimary(context.Background(), args{"membershipType": 3.0, "membershipId": "../x"})
	c.redirectPrimary(context.Background(), args{"membershipId": "1"})
	if atomic.LoadInt32(&calls) != before {
		t.Error("invalid args should not call the API")
	}
}

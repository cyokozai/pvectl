package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cyokozai/pvectl/internal/config"
)

// A refused token is refused every time. The SDK treats a plain-text
// HTTP error as retryable and sleeps 1, 2 and 3 seconds between tries;
// for a 401 or 403 that only makes the user wait for the same answer.
func TestRejectedTokenIsNotRetried(t *testing.T) {
	s := newTestServer(t)
	c, err := New(context.Background(),
		config.Node{Server: s.URL()},
		config.User{Token: "ci@pam!pvectl=11111111-1111-1111-1111-111111111111"},
		Options{TaskTimeout: 10 * time.Second},
	)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}

	start := time.Now()
	_, err = c.ListNodes(context.Background())
	elapsed := time.Since(start)
	if err == nil {
		t.Fatal("ListNodes() error = nil with a wrong token")
	}
	got := countRequests(s, "GET /api2/json/nodes")
	t.Logf("401 on GET /nodes: %d request(s), %s elapsed, error: %v", got, elapsed.Round(time.Millisecond), err)

	if got != 1 {
		t.Errorf("GET /nodes sent %d times, want 1", got)
	}
	if elapsed > time.Second {
		t.Errorf("took %s to report a 401; a retry with sleeps happened", elapsed)
	}
}

// Only a refusal that repeating cannot change skips the retry. A 5xx
// still gets the SDK's three tries.
func TestRetryByStatus(t *testing.T) {
	cases := []struct {
		status   int
		body     string
		wantReqs int32
	}{
		{http.StatusUnauthorized, "401 No ticket", 1},
		{http.StatusForbidden, "403 Permission check failed (/, Sys.Audit)", 1},
		{http.StatusNotFound, "404 Not Found", 1},
		{http.StatusBadGateway, "502 Bad Gateway", 3},
	}
	for _, tc := range cases {
		t.Run(http.StatusText(tc.status), func(t *testing.T) {
			var reqs atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				reqs.Add(1)
				http.Error(w, tc.body, tc.status)
			}))
			t.Cleanup(srv.Close)

			c, err := New(context.Background(),
				config.Node{Server: srv.URL},
				config.User{Token: testToken},
				Options{TaskTimeout: 10 * time.Second},
			)
			if err != nil {
				t.Fatalf("New() error = %v", err)
			}
			start := time.Now()
			_, err = c.ListNodes(context.Background())
			t.Logf("%d: %d request(s), %s elapsed, error: %v",
				tc.status, reqs.Load(), time.Since(start).Round(time.Millisecond), err)
			if err == nil {
				t.Fatal("ListNodes() error = nil")
			}
			if got := reqs.Load(); got != tc.wantReqs {
				t.Errorf("sent %d requests, want %d", got, tc.wantReqs)
			}
		})
	}
}

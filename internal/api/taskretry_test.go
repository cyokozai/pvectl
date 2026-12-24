package api

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/cyokozai/pvectl/internal/config"
	"github.com/cyokozai/pvectl/test/pvefake"
)

// shortTaskReadBackoff keeps the number of repeats and drops the waits.
func shortTaskReadBackoff(t *testing.T) {
	t.Helper()
	saved := taskReadBackoff
	taskReadBackoff = make([]time.Duration, len(saved))
	for i := range taskReadBackoff {
		taskReadBackoff[i] = time.Millisecond
	}
	t.Cleanup(func() { taskReadBackoff = saved })
}

func countTaskReads(s *pvefake.Server) int {
	n := 0
	for _, r := range s.Requests() {
		if strings.HasPrefix(r, "GET ") && strings.Contains(r, "/tasks/") {
			n++
		}
	}
	return n
}

func startStoppedGuest(t *testing.T, s *pvefake.Server) error {
	t.Helper()
	c, err := New(context.Background(),
		config.Node{Server: s.URL()},
		config.User{Token: testToken},
		Options{TaskTimeout: 10 * time.Second},
	)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	return c.StartGuest(context.Background(), &GuestRef{VMID: 101, Node: "pve2", Type: "qemu"})
}

// One lost connection while waiting for an accepted task must not fail
// the command (#136).
func TestTaskWaitSurvivesADroppedStatusRead(t *testing.T) {
	shortTaskReadBackoff(t)
	s := newTestServer(t)
	s.DropTaskStatus(1)

	if err := startStoppedGuest(t, s); err != nil {
		t.Fatalf("StartGuest() error = %v", err)
	}
	if got := countTaskReads(s); got != 2 {
		t.Errorf("task status read %d times, want 2", got)
	}
	if got := countRequests(s, "POST /api2/json/nodes/pve2/qemu/101/status/start"); got != 1 {
		t.Errorf("start sent %d times, want 1", got)
	}
}

func TestTaskWaitGivesUpAfterRepeatedDrops(t *testing.T) {
	shortTaskReadBackoff(t)
	s := newTestServer(t)
	s.DropTaskStatus(100)

	err := startStoppedGuest(t, s)
	if err == nil {
		t.Fatal("StartGuest() error = nil")
	}
	for _, want := range []string{"outcome is unknown", "apply again", "EOF"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not mention %q", err, want)
		}
	}
	if got := countTaskReads(s); got != 4 {
		t.Errorf("task status read %d times, want 4", got)
	}
	if got := countRequests(s, "POST /api2/json/nodes/pve2/qemu/101/status/start"); got != 1 {
		t.Errorf("start sent %d times, want 1", got)
	}
}

// An answer from the server is final: only a failure in transit is
// repeated.
func TestTaskWaitDoesNotRepeatAnAnswer(t *testing.T) {
	cases := map[string]func(*pvefake.Server){
		"401":         func(s *pvefake.Server) { s.RefuseTaskStatus(http.StatusUnauthorized) },
		"403":         func(s *pvefake.Server) { s.RefuseTaskStatus(http.StatusForbidden) },
		"failed task": func(s *pvefake.Server) { s.FailNext("start", "start failed: QEMU exited") },
	}
	for name, script := range cases {
		t.Run(name, func(t *testing.T) {
			shortTaskReadBackoff(t)
			s := newTestServer(t)
			script(s)
			err := startStoppedGuest(t, s)
			if err == nil {
				t.Fatal("StartGuest() error = nil")
			}
			if strings.Contains(err.Error(), "outcome is unknown") {
				t.Errorf("error %q calls an answered task unknown", err)
			}
			if got := countTaskReads(s); got != 1 {
				t.Errorf("task status read %d times, want 1", got)
			}
		})
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

type failingBody struct{ err error }

func (b failingBody) Read([]byte) (int, error) { return 0, b.err }
func (failingBody) Close() error               { return nil }

// What is repeated is narrow: only the task status GET, and only when
// the connection is what failed.
func TestTaskReadTransportScope(t *testing.T) {
	const status = "http://pve/api2/json/nodes/pve1/tasks/UPID:pve1:1:2:3:qmstart:100:u@pam:/status"
	reset := &net.OpError{Op: "read", Net: "tcp", Err: syscall.ECONNRESET}
	fail := func(err error) roundTripFunc {
		return func(*http.Request) (*http.Response, error) { return nil, err }
	}
	cutBody := roundTripFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, Body: failingBody{io.ErrUnexpectedEOF}}, nil
	})

	cases := []struct {
		name, method, url string
		base              roundTripFunc
		want              int
	}{
		{"connection reset", http.MethodGet, status, fail(reset), 4},
		{"body cut short", http.MethodGet, status, cutBody, 4},
		{"bad certificate", http.MethodGet, status, fail(&tls.CertificateVerificationError{Err: errors.New("unknown authority")}), 1},
		{"DELETE of a task", http.MethodDelete, status, fail(io.EOF), 1},
		{"POST", http.MethodPost, "http://pve/api2/json/nodes/pve1/qemu/100/status/start", fail(io.EOF), 1},
		{"PUT", http.MethodPut, "http://pve/api2/json/nodes/pve1/qemu/100/config", fail(io.EOF), 1},
		{"other GET", http.MethodGet, "http://pve/api2/json/nodes/pve1/qemu/100/status/current", fail(io.EOF), 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			shortTaskReadBackoff(t)
			attempts := 0
			rt := &taskReadTransport{base: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				attempts++
				return tc.base(req)
			})}
			req, err := http.NewRequestWithContext(context.Background(), tc.method, tc.url, nil)
			if err != nil {
				t.Fatal(err)
			}
			resp, err := rt.RoundTrip(req)
			if resp != nil {
				_ = resp.Body.Close()
			}
			if attempts != tc.want {
				t.Errorf("%d attempts, want %d (error: %v)", attempts, tc.want, err)
			}
		})
	}
}

// A cancelled command stops waiting at once.
func TestTaskReadTransportStopsOnCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	attempts := 0
	rt := &taskReadTransport{base: roundTripFunc(func(*http.Request) (*http.Response, error) {
		attempts++
		cancel()
		return nil, io.EOF
	})}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		"http://pve/api2/json/nodes/pve1/tasks/UPID:pve1:1:/status", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := rt.RoundTrip(req)
	if resp != nil {
		_ = resp.Body.Close()
	}
	if err == nil || attempts != 1 {
		t.Errorf("error = %v after %d attempts, want an error after 1", err, attempts)
	}
}

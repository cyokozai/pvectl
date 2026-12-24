package api

import (
	"context"
	"net/http"
	"strings"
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

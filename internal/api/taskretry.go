package api

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"regexp"
	"time"

	"github.com/cyokozai/pvectl/internal/verbose"
)

// taskReadBackoff is the pause before each repeat of a task status read
// that failed in transit; its length is the number of repeats. Tests
// shorten it.
var taskReadBackoff = []time.Duration{500 * time.Millisecond, time.Second, 2 * time.Second}

var rxTaskStatusPath = regexp.MustCompile(`/nodes/[^/]+/tasks/[^/]+/status$`)

// taskReadTransport repeats a task status read that was lost on the way
// (#136).
//
// The SDK waits for an accepted task by polling its status and gives up
// on the first transport error, so one dropped connection failed a
// command whose work Proxmox VE was doing, or had done. The read changes
// nothing, so asking again is safe. Writes are never repeated, and an
// answer from the server, whatever its status, is passed on as it is.
type taskReadTransport struct {
	base http.RoundTripper
	log  *verbose.Logger
}

// withTaskReadRetry wraps client's transport in a taskReadTransport.
func withTaskReadRetry(client *http.Client, log *verbose.Logger) *http.Client {
	client.Transport = &taskReadTransport{base: client.Transport, log: log}
	return client
}

func (t *taskReadTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Method != http.MethodGet || !rxTaskStatusPath.MatchString(req.URL.Path) {
		return t.base.RoundTrip(req)
	}
	for attempt := 0; ; attempt++ {
		resp, err := t.read(req)
		if err == nil || !isTransient(err) || req.Context().Err() != nil {
			return resp, err
		}
		if attempt == len(taskReadBackoff) {
			return nil, fmt.Errorf("the task was accepted but its outcome is unknown, "+
				"the status read failed %d times (check the resource, or run apply again): %w",
				attempt+1, err)
		}
		t.log.Logf(verbose.LevelTask, "task status read failed, retrying in %s: %v", taskReadBackoff[attempt], err)
		select {
		case <-req.Context().Done():
			return nil, req.Context().Err()
		case <-time.After(taskReadBackoff[attempt]):
		}
	}
}

// read makes one attempt, body included: a connection lost halfway
// through the answer is as lost as one that never answered.
func (t *taskReadTransport) read(req *http.Request) (*http.Response, error) {
	resp, err := t.base.RoundTrip(req.Clone(req.Context()))
	if err != nil {
		return nil, err
	}
	body, err := drainBody(resp.Body)
	if err != nil {
		return nil, err
	}
	resp.Body = io.NopCloser(bytes.NewReader(body))
	return resp, nil
}

// isTransient reports whether err is a failure of the connection itself:
// closed early, reset, refused, unreachable or timed out. A certificate
// that does not verify, for one, is not.
func isTransient(err error) bool {
	var netErr net.Error
	return errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || errors.As(err, &netErr)
}

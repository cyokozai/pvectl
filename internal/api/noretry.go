package api

import (
	"bytes"
	"crypto/tls"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
)

// noRetryTransport keeps the SDK from retrying a refusal.
//
// proxmox-api-go decides whether a failed request is worth repeating
// from the response body alone: an HTTP error whose body is not a JSON
// object is "retryable", and GetJsonRetryable then sleeps 1, 2 and 3
// seconds across three attempts. Proxmox VE answers a bad token with a
// plain-text "401 No ticket" or "403 Permission check failed", which
// lands in that bucket — so a mistyped token costs six seconds and
// three requests to learn the same thing three times, and the typed SDK
// calls pvectl cannot bound itself do the same.
//
// For a 4xx that asking again cannot change, this transport turns the
// plain-text body into the JSON object the SDK already treats as final
// (an *proxmox.ApiError carrying the status code and text). 5xx answers,
// 408, 429 and connection failures are left exactly as they were, so
// their retry stays.
type noRetryTransport struct {
	base http.RoundTripper
}

// withoutRefusalRetry wraps client's transport, or, when client is nil,
// the transport the SDK would have built for itself (same TLS config,
// compression off, no proxy from the environment — see
// proxmox.NewSession).
func withoutRefusalRetry(client *http.Client, tlsConfig *tls.Config) *http.Client {
	if client == nil {
		client = &http.Client{Transport: &http.Transport{
			TLSClientConfig:    tlsConfig,
			DisableCompression: true,
			Proxy:              nil,
		}}
	}
	base := client.Transport
	if base == nil {
		base = http.DefaultTransport
	}
	client.Transport = &noRetryTransport{base: base}
	return client
}

func (t *noRetryTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := t.base.RoundTrip(req)
	if err != nil || !isFinalRefusal(resp.StatusCode) {
		return resp, err
	}
	body, readErr := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if readErr != nil {
		// Hand back what the SDK would have seen: a failed read is
		// retryable there.
		return nil, readErr
	}
	if !isJSONObject(body) {
		body = refusalBody(resp.Status)
		resp.Header.Set("Content-Type", "application/json")
	}
	resp.Body = io.NopCloser(bytes.NewReader(body))
	resp.ContentLength = int64(len(body))
	resp.Header.Set("Content-Length", strconv.Itoa(len(body)))
	return resp, nil
}

// isFinalRefusal reports whether a status is a client error that
// repeating the same request cannot turn into success. 408 and 429
// are the two 4xx answers that are about timing, not about the request.
func isFinalRefusal(status int) bool {
	return status >= 400 && status < 500 &&
		status != http.StatusRequestTimeout && status != http.StatusTooManyRequests
}

func isJSONObject(body []byte) bool {
	var obj map[string]any
	return len(body) > 1 && json.Unmarshal(body, &obj) == nil
}

// refusalBody builds the JSON object for a status line such as
// "401 No ticket": the text after the code becomes the message.
func refusalBody(status string) []byte {
	msg := status
	if i := strings.IndexByte(status, ' '); i >= 0 {
		msg = strings.TrimSpace(status[i+1:])
	}
	out, _ := json.Marshal(map[string]any{"message": msg})
	return out
}

package config

import (
	"encoding/hex"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/cyokozai/pvectl/internal/secretref"
)

// reservedHeaders are set by pvectl or by Go's HTTP stack; a configured
// value would break authentication or the request itself. Lowercase.
var reservedHeaders = map[string]bool{
	"authorization":       true,
	"cookie":              true,
	"csrfpreventiontoken": true,
	"host":                true,
	"content-type":        true,
	"content-length":      true,
	"transfer-encoding":   true,
	"connection":          true,
}

// validateTLS checks the certificate settings of a node (#81).
func (n Node) validateTLS(scheme string) []string {
	var errs []string
	hasTLS := n.CertificateAuthority != "" || n.TLSServerName != "" || len(n.PinnedSHA256) > 0
	if hasTLS && scheme == "http" {
		errs = append(errs, "certificateAuthority, tlsServerName and pinnedSHA256 need an https server")
	}
	if n.InsecureSkipTLSVerify && (n.CertificateAuthority != "" || len(n.PinnedSHA256) > 0) {
		errs = append(errs, "insecureSkipTLSVerify cannot be combined with certificateAuthority or pinnedSHA256; "+
			"they verify the certificate it switches off")
	}
	if n.CertificateAuthority != "" && !filepath.IsAbs(n.CertificateAuthority) {
		errs = append(errs, fmt.Sprintf("certificateAuthority must be an absolute path, got %q", n.CertificateAuthority))
	}
	for _, p := range n.PinnedSHA256 {
		if _, err := ParsePin(p); err != nil {
			errs = append(errs, "pinnedSHA256: "+err.Error())
		}
	}
	return errs
}

// ParsePin reads a SHA-256 fingerprint written as 64 hex digits, with
// or without colons between the bytes (openssl x509 -fingerprint
// -sha256 prints the colon form), in either case.
func ParsePin(s string) ([]byte, error) {
	raw := strings.ReplaceAll(strings.TrimSpace(s), ":", "")
	b, err := hex.DecodeString(raw)
	if err != nil || len(b) != 32 {
		return nil, fmt.Errorf("%q is not a SHA-256 fingerprint (64 hex digits, colons allowed)", s)
	}
	return b, nil
}

// validateHeaders checks the extra request headers of a node (#81).
func validateHeaders(headers []Header) []string {
	var errs []string
	seen := map[string]bool{}
	for _, h := range headers {
		if err := CheckHeaderName(h.Name); err != nil {
			errs = append(errs, err.Error())
			continue
		}
		lower := strings.ToLower(h.Name)
		if seen[lower] {
			errs = append(errs, fmt.Sprintf("duplicate header %q", h.Name))
		}
		seen[lower] = true
		if reservedHeaders[lower] {
			errs = append(errs, fmt.Sprintf("header %q is set by pvectl and cannot be configured", h.Name))
		}
		switch {
		case (h.Value == "") == (h.ValueFrom == ""):
			errs = append(errs, fmt.Sprintf("header %q: set value or valueFrom (exactly one)", h.Name))
		case h.ValueFrom != "":
			if err := secretref.Validate(h.ValueFrom); err != nil {
				errs = append(errs, fmt.Sprintf("header %q: valueFrom %v", h.Name, err))
			}
		default:
			if err := CheckHeaderValue(h.Value); err != nil {
				errs = append(errs, fmt.Sprintf("header %q: %v", h.Name, err))
			}
		}
	}
	return errs
}

// CheckHeaderName accepts an HTTP header name (an RFC 9110 token).
func CheckHeaderName(name string) error {
	if name == "" {
		return fmt.Errorf("a header name is required")
	}
	for _, r := range name {
		if r > 0x7e || r <= ' ' || strings.ContainsRune(`"(),/:;<=>?@[\]{}`, r) {
			return fmt.Errorf("%q is not a valid header name", name)
		}
	}
	return nil
}

// CheckHeaderValue rejects what cannot be sent: a line break would
// start a new header, and the API client takes the header list as one
// comma-separated string, so a comma would split the value.
func CheckHeaderValue(v string) error {
	if strings.ContainsAny(v, "\r\n") {
		return fmt.Errorf("the value contains a line break")
	}
	if strings.Contains(v, ",") {
		return fmt.Errorf("the value contains a comma, which cannot be sent")
	}
	return nil
}

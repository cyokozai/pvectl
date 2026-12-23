package config

import (
	"strings"
	"testing"
)

// validConfig returns a minimal fully-valid config for mutation in tests.
func validConfig() *Config {
	return &Config{
		APIVersion: "v1",
		Kind:       "Config",
		Users: []NamedUser{
			{Name: "admin@pam", User: User{Token: "admin@pam!ci=secret"}},
			{Name: "dev@pam", User: User{Username: "dev@pam", Password: "pass"}},
		},
		Nodes: []NamedNode{
			{Name: "prod", Node: Node{Server: "https://pve.example.com:8006"}},
		},
		Contexts: []NamedContext{
			{Name: "production", Context: Context{User: "admin@pam", Node: "prod"}},
			{Name: "development", Context: Context{User: "dev@pam", Node: "prod"}},
		},
		CurrentContext: "production",
	}
}

func TestValidate(t *testing.T) {
	tests := []struct {
		name    string
		mutate  func(*Config)
		wantErr string // substring; "" means valid
	}{
		{"valid config", func(c *Config) {}, ""},
		{"empty current-context is allowed", func(c *Config) { c.CurrentContext = "" }, ""},
		{"wrong apiVersion", func(c *Config) { c.APIVersion = "v2" }, "apiVersion"},
		{"wrong kind", func(c *Config) { c.Kind = "Cluster" }, "kind"},
		{"current-context not found", func(c *Config) { c.CurrentContext = "staging" }, `context "staging" not found`},
		{"context references missing user", func(c *Config) { c.Contexts[0].Context.User = "ghost" }, `user "ghost" not found`},
		{"context references missing node", func(c *Config) { c.Contexts[0].Context.Node = "ghost" }, `node "ghost" not found`},
		{"node server empty", func(c *Config) { c.Nodes[0].Node.Server = "" }, "server is required"},
		{"node server invalid url", func(c *Config) { c.Nodes[0].Node.Server = "://bad" }, "invalid server URL"},
		{"node server unsupported scheme", func(c *Config) { c.Nodes[0].Node.Server = "ftp://pve:8006" }, "http or https"},
		{"user with no credentials", func(c *Config) { c.Users[0].User = User{} }, "no authentication"},
		{"user with token and password", func(c *Config) {
			c.Users[0].User = User{Token: "t", Username: "u", Password: "p"}
		}, "both token and username/password"},
		{"duplicate context names", func(c *Config) { c.Contexts[1].Name = "production" }, "duplicate context"},
		{"duplicate node names", func(c *Config) {
			c.Nodes = append(c.Nodes, NamedNode{Name: "prod", Node: Node{Server: "https://x:8006"}})
		}, "duplicate node"},
		{"duplicate user names", func(c *Config) {
			c.Users = append(c.Users, NamedUser{Name: "admin@pam", User: User{Token: "t"}})
		}, "duplicate user"},
		// #81: CA file, pinning and headers.
		{"certificate authority, server name and pins", func(c *Config) {
			c.Nodes[0].Node.CertificateAuthority = "/etc/pvectl/pve-ca.pem"
			c.Nodes[0].Node.TLSServerName = "pve.internal"
			c.Nodes[0].Node.PinnedSHA256 = []string{
				strings.Repeat("ab", 32),
				strings.TrimSuffix(strings.Repeat("AB:", 32), ":"),
			}
		}, ""},
		{"headers with a value and a reference", func(c *Config) {
			c.Nodes[0].Node.Headers = []Header{
				{Name: "CF-Access-Client-Id", Value: "abc.access"},
				{Name: "CF-Access-Client-Secret", ValueFrom: "env:CF_ACCESS_CLIENT_SECRET"},
			}
		}, ""},
		{"headers on an http server", func(c *Config) {
			c.Nodes[0].Node.Server = "http://pve:8006"
			c.Nodes[0].Node.Headers = []Header{{Name: "X-Test", Value: "1"}}
		}, ""},
		{"insecure with a certificate authority", func(c *Config) {
			c.Nodes[0].Node.InsecureSkipTLSVerify = true
			c.Nodes[0].Node.CertificateAuthority = "/etc/ca.pem"
		}, "insecureSkipTLSVerify cannot be combined"},
		{"insecure with pins", func(c *Config) {
			c.Nodes[0].Node.InsecureSkipTLSVerify = true
			c.Nodes[0].Node.PinnedSHA256 = []string{strings.Repeat("ab", 32)}
		}, "insecureSkipTLSVerify cannot be combined"},
		{"relative certificate authority", func(c *Config) {
			c.Nodes[0].Node.CertificateAuthority = "ca.pem"
		}, "certificateAuthority must be an absolute path"},
		{"TLS settings on an http server", func(c *Config) {
			c.Nodes[0].Node.Server = "http://pve:8006"
			c.Nodes[0].Node.TLSServerName = "pve"
		}, "need an https server"},
		{"pin of the wrong length", func(c *Config) {
			c.Nodes[0].Node.PinnedSHA256 = []string{"abcd"}
		}, "pinnedSHA256"},
		{"pin that is not hex", func(c *Config) {
			c.Nodes[0].Node.PinnedSHA256 = []string{strings.Repeat("zz", 32)}
		}, "pinnedSHA256"},
		{"header without a name", func(c *Config) {
			c.Nodes[0].Node.Headers = []Header{{Value: "x"}}
		}, "header name"},
		{"header name with a space", func(c *Config) {
			c.Nodes[0].Node.Headers = []Header{{Name: "X Bad", Value: "x"}}
		}, "header name"},
		{"header with neither value nor valueFrom", func(c *Config) {
			c.Nodes[0].Node.Headers = []Header{{Name: "X-A"}}
		}, "set value or valueFrom"},
		{"header with both value and valueFrom", func(c *Config) {
			c.Nodes[0].Node.Headers = []Header{{Name: "X-A", Value: "x", ValueFrom: "env:A"}}
		}, "set value or valueFrom"},
		{"header with a bad reference", func(c *Config) {
			c.Nodes[0].Node.Headers = []Header{{Name: "X-A", ValueFrom: "A"}}
		}, "not a secret reference"},
		{"header value with a comma", func(c *Config) {
			c.Nodes[0].Node.Headers = []Header{{Name: "X-A", Value: "a,b"}}
		}, "comma"},
		{"header value with a newline", func(c *Config) {
			c.Nodes[0].Node.Headers = []Header{{Name: "X-A", Value: "a\r\nX-B: c"}}
		}, "line break"},
		{"header pvectl sets itself", func(c *Config) {
			c.Nodes[0].Node.Headers = []Header{{Name: "authorization", Value: "x"}}
		}, "set by pvectl"},
		{"duplicate header names", func(c *Config) {
			c.Nodes[0].Node.Headers = []Header{{Name: "X-A", Value: "1"}, {Name: "x-a", Value: "2"}}
		}, "duplicate header"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := validConfig()
			tt.mutate(cfg)
			err := cfg.Validate()
			if tt.wantErr == "" {
				if err != nil {
					t.Fatalf("Validate() error = %v, want nil", err)
				}
				return
			}
			if err == nil {
				t.Fatalf("Validate() error = nil, want substring %q", tt.wantErr)
			}
			if !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("Validate() error = %q, want substring %q", err.Error(), tt.wantErr)
			}
		})
	}
}

func TestResolve(t *testing.T) {
	t.Run("resolves named context", func(t *testing.T) {
		rc, err := validConfig().Resolve("development")
		if err != nil {
			t.Fatalf("Resolve() error = %v", err)
		}
		if rc.Name != "development" || rc.User.Username != "dev@pam" || rc.Node.Server != "https://pve.example.com:8006" {
			t.Errorf("Resolve() = %+v, want development context resolved", rc)
		}
	})

	t.Run("empty name falls back to current-context", func(t *testing.T) {
		rc, err := validConfig().Resolve("")
		if err != nil {
			t.Fatalf("Resolve() error = %v", err)
		}
		if rc.Name != "production" || rc.User.Token == "" {
			t.Errorf("Resolve() = %+v, want production context resolved", rc)
		}
	})

	t.Run("no current-context and no name", func(t *testing.T) {
		cfg := validConfig()
		cfg.CurrentContext = ""
		if _, err := cfg.Resolve(""); err == nil || !strings.Contains(err.Error(), "no current context") {
			t.Fatalf("Resolve() error = %v, want 'no current context'", err)
		}
	})

	t.Run("unknown context name", func(t *testing.T) {
		if _, err := validConfig().Resolve("staging"); err == nil || !strings.Contains(err.Error(), `"staging" not found`) {
			t.Fatalf("Resolve() error = %v, want not found", err)
		}
	})
}

package config

import (
	"fmt"
	"net/url"
	"strings"
)

// Validate checks the config for structural and referential integrity.
// All problems are reported at once, one per line. Each names the entry it is
// about, but quotes no other value, nor the names of other entries: it can be
// a secret written in the wrong field.
func (c *Config) Validate() error {
	var errs []string

	if c.APIVersion != "v1" {
		errs = append(errs, `unsupported apiVersion (expected "v1")`)
	}
	if c.Kind != "Config" {
		errs = append(errs, `unsupported kind (expected "Config")`)
	}

	users := map[string]bool{}
	for _, u := range c.Users {
		if users[u.Name] {
			errs = append(errs, fmt.Sprintf("duplicate user name %q", u.Name))
		}
		users[u.Name] = true

		hasToken := u.User.Token != ""
		hasPassword := u.User.Username != "" || u.User.Password != ""
		switch {
		case hasToken && hasPassword:
			errs = append(errs, fmt.Sprintf("user %q: both token and username/password are set; choose one", u.Name))
		case !hasToken && !hasPassword:
			errs = append(errs, fmt.Sprintf("user %q: no authentication method configured (set token or username/password)", u.Name))
		}
	}

	nodes := map[string]bool{}
	for _, n := range c.Nodes {
		if nodes[n.Name] {
			errs = append(errs, fmt.Sprintf("duplicate node name %q", n.Name))
		}
		nodes[n.Name] = true

		if n.Node.Server == "" {
			errs = append(errs, fmt.Sprintf("node %q: server is required", n.Name))
			continue
		}
		u, err := url.Parse(n.Node.Server)
		if err != nil || u.Host == "" {
			errs = append(errs, fmt.Sprintf("node %q: invalid server URL (expected one like https://pve.example.com:8006)", n.Name))
			continue
		}
		if u.Scheme != "http" && u.Scheme != "https" {
			errs = append(errs, fmt.Sprintf("node %q: server URL scheme must be http or https (expected a URL like https://pve.example.com:8006)", n.Name))
		}
	}

	contexts := map[string]bool{}
	for _, ctx := range c.Contexts {
		if contexts[ctx.Name] {
			errs = append(errs, fmt.Sprintf("duplicate context name %q", ctx.Name))
		}
		contexts[ctx.Name] = true

		if !users[ctx.Context.User] {
			errs = append(errs, fmt.Sprintf("context %q: user not found; its user must be the name of an entry in users", ctx.Name))
		}
		if !nodes[ctx.Context.Node] {
			errs = append(errs, fmt.Sprintf("context %q: node not found; its node must be the name of an entry in nodes", ctx.Name))
		}
	}

	if c.CurrentContext != "" && !contexts[c.CurrentContext] {
		errs = append(errs, "current-context: context not found; it must be the name of an entry in contexts")
	}

	if len(errs) > 0 {
		return fmt.Errorf("invalid config:\n  - %s", strings.Join(errs, "\n  - "))
	}
	return nil
}

// ResolvedContext is a context with its user and node references resolved.
type ResolvedContext struct {
	Name string
	Node Node
	User User
}

// Resolve returns the named context with its node and user resolved.
// An empty name falls back to current-context.
func (c *Config) Resolve(contextName string) (*ResolvedContext, error) {
	name := contextName
	if name == "" {
		name = c.CurrentContext
	}
	if name == "" {
		return nil, fmt.Errorf("no current context set; use --context or run \"pvectl config use-context <name>\"")
	}

	ctx := c.GetContext(name)
	if ctx == nil {
		return nil, fmt.Errorf("context %q not found (available: %s)", name, strings.Join(c.ContextNames(), ", "))
	}

	user := c.GetUser(ctx.Context.User)
	if user == nil {
		return nil, fmt.Errorf("context %q: user not found", name)
	}
	node := c.GetNode(ctx.Context.Node)
	if node == nil {
		return nil, fmt.Errorf("context %q: node not found", name)
	}

	return &ResolvedContext{Name: name, Node: node.Node, User: user.User}, nil
}

package cmd

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/cyokozai/pvectl/internal/api"
	"github.com/cyokozai/pvectl/internal/cliopt"
	"github.com/cyokozai/pvectl/internal/config"
)

// Terminal seams for config init. Tests swap them to script a keyboard.
var (
	// initIsTerminal reports whether stdin is a person at a terminal.
	// Only then does init ask questions; piped input must carry every
	// required value as a flag.
	initIsTerminal = func(in io.Reader) bool {
		f, ok := in.(*os.File)
		return ok && term.IsTerminal(int(f.Fd()))
	}
	// initReadSecret reads one line without echoing it. br is the
	// buffered reader the other questions share, for fallbacks that
	// read lines from it.
	initReadSecret = readSecretFromTerminal
)

// tokenEnv lets the token stay out of shell history and argv.
const tokenEnv = "PVECTL_TOKEN"

// verifyTimeout bounds the connection check so an unreachable host does
// not hang the wizard.
const verifyTimeout = 20 * time.Second

type configInitOptions struct {
	server      string
	token       string
	tokenStdin  bool
	insecure    bool
	name        string
	setCurrent  bool
	overwrite   bool
	skipVerify  bool
	insecureSet bool // --insecure-skip-tls-verify was given
	currentSet  bool // --set-current was given (true or false)
}

func newConfigInitCmd(f *cliopt.Factory) *cobra.Command {
	o := &configInitOptions{}
	cmd := &cobra.Command{
		Use:   "init",
		Short: "Create or add a context interactively",
		Long: `Create a connection context step by step: server URL, API token,
TLS verification and context name. The token is checked against the
server (GET /version) before anything is saved.

Every answer can also be given as a flag; values given as flags are not
asked again. The token is taken from --token, then --token-stdin, then
the PVECTL_TOKEN environment variable, and asked for (hidden) only when
none is set. When stdin is not a terminal, or with --token-stdin,
nothing is asked: --server and a token are then required.

The new node, user and context share the context name and are added to
the existing config file (--config, PVECTL_CONFIG, default
~/.pvectl/config). The file is replaced atomically with mode 0600.
Questions, warnings and hints go to stderr; stdout stays empty.`,
		Example: `  # Answer the questions (the token is not echoed)
  pvectl config init

  # Without questions: the token from the environment...
  PVECTL_TOKEN="$(cat ~/pve-token)" pvectl config init --server https://pve.example.com:8006 --name home

  # ...or from stdin
  pass show pve/token | pvectl config init --server https://pve.example.com:8006 --token-stdin`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			o.insecureSet = cmd.Flags().Changed("insecure-skip-tls-verify")
			o.currentSet = cmd.Flags().Changed("set-current")
			return runConfigInit(cmd, f, o)
		},
	}
	fl := cmd.Flags()
	fl.StringVar(&o.server, "server", "", "Proxmox VE URL, e.g. https://pve.example.com:8006")
	fl.StringVar(&o.token, "token", "",
		"API token user@realm!tokenid=secret; it stays in your shell history, prefer --token-stdin or PVECTL_TOKEN")
	fl.BoolVar(&o.tokenStdin, "token-stdin", false, "read the API token from the first line of stdin and ask nothing")
	fl.BoolVar(&o.insecure, "insecure-skip-tls-verify", false, "do not verify the server's TLS certificate")
	fl.StringVar(&o.name, "name", "", "context name (default: the server's host name)")
	fl.BoolVar(&o.setCurrent, "set-current", false, "make the new context the current context")
	fl.BoolVar(&o.overwrite, "overwrite", false, "replace an existing context, node or user of the same name")
	fl.BoolVar(&o.skipVerify, "skip-verify-connection", false, "save without checking the connection first")
	return cmd
}

// initPrompter asks questions on a terminal. Every method returns the
// first error from the input (including io.ErrUnexpectedEOF when the
// input ends before an answer).
type initPrompter struct {
	in  io.Reader
	br  *bufio.Reader
	out io.Writer
}

func (p *initPrompter) ask(question string, check func(string) error) (string, error) {
	for {
		fmt.Fprint(p.out, question)
		answer, err := readLine(p.br)
		if err != nil {
			return "", err
		}
		if check == nil {
			return answer, nil
		}
		if err := check(answer); err != nil {
			fmt.Fprintf(p.out, "  %v\n", err)
			continue
		}
		return answer, nil
	}
}

func (p *initPrompter) askSecret(question string, check func(string) error) (string, error) {
	for {
		fmt.Fprint(p.out, question)
		answer, err := initReadSecret(p.in, p.br)
		// The terminal swallowed the Enter key along with the echo.
		fmt.Fprintln(p.out)
		if err != nil {
			return "", err
		}
		if err := check(answer); err != nil {
			fmt.Fprintf(p.out, "  %v\n", err)
			continue
		}
		return answer, nil
	}
}

func (p *initPrompter) confirm(question string, def bool) (bool, error) {
	hint := "[y/N]"
	if def {
		hint = "[Y/n]"
	}
	for {
		answer, err := p.ask(fmt.Sprintf("%s %s: ", question, hint), nil)
		if err != nil {
			return false, err
		}
		switch strings.ToLower(answer) {
		case "":
			return def, nil
		case "y", "yes":
			return true, nil
		case "n", "no":
			return false, nil
		}
		fmt.Fprintln(p.out, "  Please answer yes or no.")
	}
}

// readLine returns one line without its line ending. Input that ends
// before a newline still counts as a line; input that has already ended
// is io.ErrUnexpectedEOF.
func readLine(br *bufio.Reader) (string, error) {
	line, err := br.ReadString('\n')
	if err != nil {
		if errors.Is(err, io.EOF) && line != "" {
			return strings.TrimSpace(line), nil
		}
		return "", wrapInputEOF(err)
	}
	return strings.TrimSpace(line), nil
}

// wrapInputEOF turns the end of input (Ctrl-D, a closed pipe) into one
// message, whichever reader saw it.
func wrapInputEOF(err error) error {
	if errors.Is(err, io.EOF) {
		return fmt.Errorf("input ended before all questions were answered: %w", io.ErrUnexpectedEOF)
	}
	return err
}

// readSecretFromTerminal reads a line with echo off. While echo is off a
// Ctrl-C would otherwise leave the terminal silent after pvectl exits,
// so SIGINT restores the terminal before exiting.
func readSecretFromTerminal(in io.Reader, br *bufio.Reader) (string, error) {
	f, ok := in.(*os.File)
	if !ok || !term.IsTerminal(int(f.Fd())) {
		return readLine(br)
	}
	fd := int(f.Fd())
	state, err := term.GetState(fd)
	if err != nil {
		return "", err
	}
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt)
	done := make(chan struct{})
	defer func() {
		signal.Stop(sig)
		close(done)
	}()
	go func() {
		select {
		case <-sig:
			_ = term.Restore(fd, state)
			fmt.Fprintln(os.Stderr)
			os.Exit(130)
		case <-done:
		}
	}()

	b, err := term.ReadPassword(fd)
	if err != nil {
		return "", wrapInputEOF(err)
	}
	return strings.TrimSpace(string(b)), nil
}

func runConfigInit(cmd *cobra.Command, f *cliopt.Factory, o *configInitOptions) error {
	out := cmd.ErrOrStderr()
	stdin := cmd.InOrStdin()
	if o.token != "" && o.tokenStdin {
		return errors.New("--token and --token-stdin cannot be used together")
	}
	interactive := !o.tokenStdin && initIsTerminal(stdin)
	p := &initPrompter{in: stdin, br: bufio.NewReader(stdin), out: out}

	path, err := f.ConfigFilePath()
	if err != nil {
		return err
	}

	// The existing file is checked before any question, so nobody types
	// a token only to learn the file cannot be written.
	cfg, newFile, err := loadForInit(path)
	if err != nil {
		return err
	}
	if !newFile {
		if err := warnUnkept(p, interactive, path); err != nil {
			return err
		}
	}
	warnOpenDir(out, filepath.Dir(path))

	// Flags are checked first, so a bad flag fails before any question.
	server := strings.TrimSuffix(strings.TrimSpace(o.server), "/")
	if server != "" {
		if err := checkServerURL(server); err != nil {
			return fmt.Errorf("--server: %w", err)
		}
	}
	token := o.token
	if token != "" {
		if err := api.ValidateToken(token); err != nil {
			return fmt.Errorf("--token: %w", err)
		}
	}
	if !interactive {
		var missing []string
		if server == "" {
			missing = append(missing, "--server")
		}
		if token == "" && !o.tokenStdin && os.Getenv(tokenEnv) == "" {
			missing = append(missing, "a token (--token-stdin, "+tokenEnv+" or --token)")
		}
		if len(missing) > 0 {
			return fmt.Errorf("nothing can be asked (stdin is not a terminal, or --token-stdin is set); pass %s",
				strings.Join(missing, " and "))
		}
	}
	if o.tokenStdin {
		line, err := readLine(p.br)
		if err != nil || line == "" {
			return errors.New("--token-stdin: no token on stdin")
		}
		if err := api.ValidateToken(line); err != nil {
			return fmt.Errorf("--token-stdin: %w", err)
		}
		token = line
	}
	if token == "" {
		if env := os.Getenv(tokenEnv); env != "" {
			if err := api.ValidateToken(env); err != nil {
				return fmt.Errorf("%s: %w", tokenEnv, err)
			}
			token = env
		}
	}

	if server == "" {
		answer, err := p.ask("Proxmox VE server URL (e.g. https://pve.example.com:8006): ", checkServerURL)
		if err != nil {
			return err
		}
		server = strings.TrimSuffix(answer, "/")
	}
	if strings.HasPrefix(server, "http://") {
		fmt.Fprintf(out, "Warning: %s uses http://; the API token is sent unencrypted.\n", server)
	}

	if token == "" {
		if token, err = p.askSecret("API token (user@realm!tokenid=secret, input is hidden): ", api.ValidateToken); err != nil {
			return err
		}
	}

	insecure := o.insecure
	if !o.insecureSet && interactive && strings.HasPrefix(server, "https://") {
		verify, err := p.confirm("Verify the server's TLS certificate?", true)
		if err != nil {
			return err
		}
		insecure = !verify
	}
	if insecure {
		fmt.Fprintln(out, "Warning: TLS certificate verification is off for this server; "+
			"anyone between you and the server can read the API token.")
	}

	name := strings.TrimSpace(o.name)
	if name == "" {
		def := defaultContextName(server)
		if interactive {
			answer, err := p.ask(fmt.Sprintf("Context name [%s]: ", def), checkName)
			if err != nil {
				return err
			}
			name = answer
		}
		if name == "" {
			name = def
		}
	}
	if err := checkName(name); err != nil {
		return fmt.Errorf("--name: %w", err)
	}

	if taken := takenEntries(cfg, name); len(taken) > 0 {
		what := strings.Join(taken, ", ")
		shared := sharedUses(cfg, name)
		switch {
		case o.overwrite:
			for _, s := range shared {
				fmt.Fprintf(out, "Warning: %s; --overwrite changes it for them too.\n", s)
			}
		case !interactive:
			return fmt.Errorf("%s named %q already exists in %s; pass --overwrite to replace it, or choose another --name",
				what, name, path)
		default:
			for _, s := range shared {
				fmt.Fprintf(out, "Note: %s.\n", s)
			}
			ok, err := p.confirm(fmt.Sprintf("A %s named %q already exists. Overwrite it?", what, name), false)
			if err != nil {
				return err
			}
			if !ok {
				return fmt.Errorf("aborted: %s %q was kept; %s was not changed", what, name, path)
			}
		}
	}

	node := config.Node{Server: server, InsecureSkipTLSVerify: insecure}
	user := config.User{Token: token}

	if !o.skipVerify {
		fmt.Fprintf(out, "Checking the connection to %s ...\n", server)
		version, err := verifyConnection(cmd.Context(), f, node, user)
		hint := ""
		if err != nil && !insecure && isCertError(err) {
			hint = "the server's TLS certificate could not be verified; if it is self-signed, " +
				"rerun with --insecure-skip-tls-verify (or answer no to the TLS question)"
		}
		switch {
		case err == nil && version != "":
			fmt.Fprintf(out, "Connected: Proxmox VE %s.\n", version)
		case err == nil:
			fmt.Fprintln(out, "Connected.")
		case !interactive:
			if hint != "" {
				return fmt.Errorf("connection check failed: %w\n(%s)", err, hint)
			}
			return fmt.Errorf("connection check failed: %w\n(pass --skip-verify-connection to save without checking)", err)
		default:
			fmt.Fprintf(out, "Connection check failed: %v\n", err)
			if hint != "" {
				fmt.Fprintf(out, "Hint: %s.\n", hint)
			}
			save, cerr := p.confirm("Save the context anyway?", false)
			if cerr != nil {
				return cerr
			}
			if !save {
				return fmt.Errorf("aborted: the connection check failed and %s was not changed", path)
			}
		}
	}

	setCurrent := o.setCurrent
	switch {
	case newFile || cfg.CurrentContext == "" || cfg.CurrentContext == name:
		// Nothing to switch away from.
		setCurrent = true
	case !o.currentSet && interactive:
		if setCurrent, err = p.confirm(fmt.Sprintf("Make it the current context (now %q)?", cfg.CurrentContext), true); err != nil {
			return err
		}
	}

	upsertContext(cfg, name, node, user)
	if setCurrent {
		cfg.CurrentContext = name
	}
	if err := cfg.Validate(); err != nil {
		return fmt.Errorf("not saved, the result would be invalid: %w", err)
	}
	if err := config.Save(cfg, path); err != nil {
		return err
	}

	fmt.Fprintf(out, "Saved context %q to %s.\n", name, path)
	if setCurrent {
		fmt.Fprintf(out, "Current context is now %q.\n", name)
	} else {
		fmt.Fprintf(out, "Use it with --context %s, or switch with: pvectl config use-context %s\n", name, name)
	}
	fmt.Fprintln(out, "Tip: enable shell completion with `pvectl completion <bash|zsh|fish|powershell> --help`.")
	return nil
}

// loadForInit loads and validates the existing file. A missing file is
// a new, empty config.
func loadForInit(path string) (cfg *config.Config, newFile bool, err error) {
	if _, statErr := os.Stat(path); os.IsNotExist(statErr) {
		return config.NewConfig(), true, nil
	}
	cfg, err = config.Load(path)
	if err != nil {
		return nil, false, err
	}
	if err := cfg.Validate(); err != nil {
		return nil, false, fmt.Errorf("the existing config file %s needs fixing before init can add to it: %w", path, err)
	}
	return cfg, false, nil
}

// warnUnkept tells, before any question, that saving will drop the
// file's comments and unknown keys. On a terminal it asks to go on.
func warnUnkept(p *initPrompter, interactive bool, path string) error {
	data, err := os.ReadFile(path) //nolint:gosec // the user's own config file
	if err != nil {
		return err
	}
	unkept, err := config.UnkeptContent(data)
	if err != nil || !unkept {
		return err
	}
	fmt.Fprintf(p.out, "Warning: Comments and unknown fields in %s will not be kept when it is saved.\n", path)
	if !interactive {
		return nil
	}
	ok, err := p.confirm("Continue?", false)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("aborted: %s was not changed", path)
	}
	return nil
}

// warnOpenDir warns when pvectl's own default config directory (~/.pvectl)
// is open to other users. Any other directory (--config, PVECTL_CONFIG,
// $HOME, /tmp) is not pvectl's to judge: it may be shared on purpose, and
// the file itself is written 0600. Nothing is changed.
func warnOpenDir(out io.Writer, dir string) {
	def, err := config.DefaultConfigDir()
	if err != nil || filepath.Clean(dir) != filepath.Clean(def) {
		return
	}
	st, err := os.Stat(dir)
	if err != nil || st.Mode().Perm()&0o077 == 0 {
		return
	}
	fmt.Fprintf(out, "Warning: %s is accessible by other users (mode %o); consider: chmod 700 %s\n",
		dir, st.Mode().Perm(), dir)
}

// verifyConnection makes one read-only call with the new credentials.
func verifyConnection(ctx context.Context, f *cliopt.Factory, node config.Node, user config.User) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithTimeout(ctx, verifyTimeout)
	defer cancel()

	newClient := f.NewClient
	if newClient == nil {
		newClient = api.New
	}
	client, err := newClient(ctx, node, user, api.Options{Logger: f.Logger()})
	if err != nil {
		return "", err
	}
	data, err := client.Raw().Get(ctx, "/version")
	if err != nil {
		return "", err
	}
	// Depending on the SDK path the payload may still be wrapped in "data".
	if inner, ok := data["data"].(map[string]any); ok {
		data = inner
	}
	v, _ := data["version"].(string)
	return v, nil
}

// isCertError recognises a failed certificate check. The SDK does not
// always keep the error chain, so the message is checked as well.
func isCertError(err error) bool {
	var (
		verr  *tls.CertificateVerificationError
		uaerr x509.UnknownAuthorityError
		herr  x509.HostnameError
		cierr x509.CertificateInvalidError
	)
	if errors.As(err, &verr) || errors.As(err, &uaerr) || errors.As(err, &herr) || errors.As(err, &cierr) {
		return true
	}
	return strings.Contains(err.Error(), "x509:") || strings.Contains(err.Error(), "certificate")
}

func checkServerURL(s string) error {
	if strings.TrimSpace(s) == "" {
		return errors.New("a server URL is required (e.g. https://pve.example.com:8006)")
	}
	u, err := url.Parse(strings.TrimSpace(s))
	if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") {
		return fmt.Errorf("%q is not a server URL; it must start with https:// or http:// (e.g. https://pve.example.com:8006)", s)
	}
	return nil
}

func checkName(s string) error {
	if strings.ContainsAny(s, " \t") {
		return fmt.Errorf("the context name must not contain spaces")
	}
	return nil
}

// defaultContextName is the server's host name without the port.
func defaultContextName(server string) string {
	u, err := url.Parse(server)
	if err != nil || u.Hostname() == "" {
		return "default"
	}
	return u.Hostname()
}

// takenEntries lists which kinds of entry already use name.
func takenEntries(cfg *config.Config, name string) []string {
	var taken []string
	if cfg.GetContext(name) != nil {
		taken = append(taken, "context")
	}
	if cfg.GetNode(name) != nil {
		taken = append(taken, "node")
	}
	if cfg.GetUser(name) != nil {
		taken = append(taken, "user")
	}
	return taken
}

// sharedUses describes the other contexts that point at the node or the
// user called name, which an overwrite changes as well.
func sharedUses(cfg *config.Config, name string) []string {
	var nodeUsers, userUsers []string
	for _, c := range cfg.Contexts {
		if c.Name == name {
			continue
		}
		if c.Context.Node == name {
			nodeUsers = append(nodeUsers, c.Name)
		}
		if c.Context.User == name {
			userUsers = append(userUsers, c.Name)
		}
	}
	var out []string
	if len(nodeUsers) > 0 && cfg.GetNode(name) != nil {
		out = append(out, fmt.Sprintf("node %q is also used by contexts: %s", name, strings.Join(nodeUsers, ", ")))
	}
	if len(userUsers) > 0 && cfg.GetUser(name) != nil {
		out = append(out, fmt.Sprintf("user %q is also used by contexts: %s", name, strings.Join(userUsers, ", ")))
	}
	return out
}

// upsertContext stores a node, a user and a context, all called name.
// Existing entries of that name are replaced where they stand, so the
// order of the file is kept; new ones are appended.
func upsertContext(cfg *config.Config, name string, node config.Node, user config.User) {
	if n := cfg.GetNode(name); n != nil {
		n.Node = node
	} else {
		cfg.Nodes = append(cfg.Nodes, config.NamedNode{Name: name, Node: node})
	}
	if u := cfg.GetUser(name); u != nil {
		u.User = user
	} else {
		cfg.Users = append(cfg.Users, config.NamedUser{Name: name, User: user})
	}
	ctx := config.Context{User: name, Node: name}
	if c := cfg.GetContext(name); c != nil {
		c.Context = ctx
	} else {
		cfg.Contexts = append(cfg.Contexts, config.NamedContext{Name: name, Context: ctx})
	}
}

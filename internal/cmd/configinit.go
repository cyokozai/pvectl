package cmd

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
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
	initReadSecret = func(in io.Reader, br *bufio.Reader) (string, error) {
		f, ok := in.(*os.File)
		if !ok {
			return readLine(br)
		}
		b, err := term.ReadPassword(int(f.Fd()))
		if err != nil {
			return "", err
		}
		return strings.TrimSpace(string(b)), nil
	}
)

// verifyTimeout bounds the connection check so an unreachable host does
// not hang the wizard.
const verifyTimeout = 20 * time.Second

type configInitOptions struct {
	server       string
	token        string
	insecure     bool
	name         string
	setCurrent   bool
	overwrite    bool
	skipVerify   bool
	insecureSet  bool
	setCurrentOK bool // --set-current was given (true or false)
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
asked again. When stdin is not a terminal, nothing is asked: --server and
--token are then required.

The new node, user and context share the context name and are added to
the existing config file (--config, PVECTL_CONFIG, default
~/.pvectl/config). The file is written with mode 0600.`,
		Example: `  # Answer the questions
  pvectl config init

  # Without questions (e.g. from a script)
  pvectl config init --server https://pve.example.com:8006 \
    --token 'root@pam!pvectl=xxxxxxxx-xxxx-xxxx-xxxx-xxxxxxxxxxxx' --name home`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			o.insecureSet = cmd.Flags().Changed("insecure-skip-tls-verify")
			o.setCurrentOK = cmd.Flags().Changed("set-current")
			return runConfigInit(cmd, f, o)
		},
	}
	fl := cmd.Flags()
	fl.StringVar(&o.server, "server", "", "Proxmox VE URL, e.g. https://pve.example.com:8006")
	fl.StringVar(&o.token, "token", "", "API token in the form user@realm!tokenid=secret")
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
		if errors.Is(err, io.EOF) {
			return "", fmt.Errorf("input ended before all questions were answered: %w", io.ErrUnexpectedEOF)
		}
		return "", err
	}
	return strings.TrimSpace(line), nil
}

func runConfigInit(cmd *cobra.Command, f *cliopt.Factory, o *configInitOptions) error {
	out := cmd.OutOrStdout()
	stdin := cmd.InOrStdin()
	interactive := initIsTerminal(stdin)

	path, err := f.ConfigFilePath()
	if err != nil {
		return err
	}
	cfg, err := config.Load(path)
	if err != nil {
		return err
	}
	_, statErr := os.Stat(path)
	newFile := os.IsNotExist(statErr)

	// Flags are checked first, so a bad flag fails before any question.
	if o.server != "" {
		if err := checkServerURL(o.server); err != nil {
			return fmt.Errorf("--server: %w", err)
		}
	}
	if o.token != "" {
		if err := checkToken(o.token); err != nil {
			return fmt.Errorf("--token: %w", err)
		}
	}
	if !interactive {
		var missing []string
		if o.server == "" {
			missing = append(missing, "--server")
		}
		if o.token == "" {
			missing = append(missing, "--token")
		}
		if len(missing) > 0 {
			return fmt.Errorf("stdin is not a terminal, so nothing can be asked; pass %s", strings.Join(missing, " and "))
		}
	}

	p := &initPrompter{in: stdin, br: bufio.NewReader(stdin), out: out}

	server := o.server
	if server == "" {
		if server, err = p.ask("Proxmox VE server URL (e.g. https://pve.example.com:8006): ", checkServerURL); err != nil {
			return err
		}
	}
	server = strings.TrimSuffix(server, "/")

	token := o.token
	if token == "" {
		if token, err = p.askSecret("API token (user@realm!tokenid=secret, input is hidden): ", checkToken); err != nil {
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

	name := o.name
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

	if taken := takenEntries(cfg, name); len(taken) > 0 && !o.overwrite {
		what := strings.Join(taken, ", ")
		if !interactive {
			return fmt.Errorf("%s named %q already exists in %s; pass --overwrite to replace it, or choose another --name",
				what, name, path)
		}
		ok, err := p.confirm(fmt.Sprintf("A %s named %q already exists. Overwrite it?", what, name), false)
		if err != nil {
			return err
		}
		if !ok {
			return fmt.Errorf("aborted: %s %q was kept; %s was not changed", what, name, path)
		}
	}

	node := config.Node{Server: server, InsecureSkipTLSVerify: insecure}
	user := config.User{Token: token}

	if !o.skipVerify {
		fmt.Fprintf(out, "Checking the connection to %s ...\n", server)
		version, err := verifyConnection(cmd.Context(), f, node, user)
		switch {
		case err == nil && version != "":
			fmt.Fprintf(out, "Connected: Proxmox VE %s.\n", version)
		case err == nil:
			fmt.Fprintln(out, "Connected.")
		case !interactive:
			return fmt.Errorf("connection check failed: %w\n(pass --skip-verify-connection to save without checking)", err)
		default:
			fmt.Fprintf(out, "Connection check failed: %v\n", err)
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
	case !o.setCurrentOK && interactive:
		if setCurrent, err = p.confirm(fmt.Sprintf("Make it the current context (now %q)?", cfg.CurrentContext), true); err != nil {
			return err
		}
	}

	upsertContext(cfg, name, node, user)
	if setCurrent {
		cfg.CurrentContext = name
	}
	if cfg.APIVersion == "" {
		cfg.APIVersion = "v1"
	}
	if cfg.Kind == "" {
		cfg.Kind = "Config"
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

func checkServerURL(s string) error {
	u, err := url.Parse(strings.TrimSpace(s))
	if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") {
		return fmt.Errorf("%q is not a server URL; it must start with https:// (e.g. https://pve.example.com:8006)", s)
	}
	return nil
}

// checkToken accepts the form Proxmox VE shows when a token is created:
// user@realm!tokenid=secret.
func checkToken(s string) error {
	bad := fmt.Errorf("the API token must have the form user@realm!tokenid=secret")
	id, secret, ok := strings.Cut(s, "=")
	if !ok || secret == "" || strings.ContainsAny(s, " \t") {
		return bad
	}
	userRealm, tokenID, ok := strings.Cut(id, "!")
	if !ok || tokenID == "" {
		return bad
	}
	user, realm, ok := strings.Cut(userRealm, "@")
	if !ok || user == "" || realm == "" {
		return bad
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

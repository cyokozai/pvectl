package cmd

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cyokozai/pvectl/internal/api"
	"github.com/cyokozai/pvectl/internal/api/apitest"
	"github.com/cyokozai/pvectl/internal/cliopt"
	"github.com/cyokozai/pvectl/internal/config"
)

const initTestToken = "root@pam!init=11111111-2222-3333-4444-555555555555"

// initEnv drives `pvectl config init` with a scripted keyboard.
type initEnv struct {
	configPath string
	fake       *apitest.Fake
	clientErr  error // returned by NewClient when set
	clientUsed int
	lastNode   config.Node
	lastUser   config.User
	stdout     bytes.Buffer
	stderr     bytes.Buffer
}

func newInitEnv(t *testing.T) *initEnv {
	t.Helper()
	return &initEnv{
		// A directory that does not exist yet, so init has to create it.
		configPath: filepath.Join(t.TempDir(), "pvectl", "config"),
		fake:       &apitest.Fake{},
	}
}

// run executes config init. interactive says whether stdin counts as a
// terminal; secrets are then read from the same scripted input.
func (e *initEnv) run(t *testing.T, stdin string, interactive bool, args ...string) error {
	t.Helper()
	origTerm, origSecret := initIsTerminal, initReadSecret
	t.Cleanup(func() { initIsTerminal, initReadSecret = origTerm, origSecret })
	initIsTerminal = func(io.Reader) bool { return interactive }
	initReadSecret = func(_ io.Reader, br *bufio.Reader) (string, error) {
		return readLine(br)
	}

	f := &cliopt.Factory{
		NewClient: func(ctx context.Context, node config.Node, user config.User, opts api.Options) (api.Client, error) {
			e.clientUsed++
			e.lastNode, e.lastUser = node, user
			if e.clientErr != nil {
				return nil, e.clientErr
			}
			return e.fake, nil
		},
	}
	root := NewRootCmd(f, DefaultRegistry())
	root.SetIn(strings.NewReader(stdin))
	root.SetOut(&e.stdout)
	root.SetErr(&e.stderr)
	root.SetArgs(append([]string{"--config", e.configPath, "config", "init"}, args...))
	return root.Execute()
}

func (e *initEnv) writeExisting(t *testing.T, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(e.configPath), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(e.configPath, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
}

func (e *initEnv) load(t *testing.T) *config.Config {
	t.Helper()
	cfg, err := config.Load(e.configPath)
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

func lines(s ...string) string { return strings.Join(s, "\n") + "\n" }

func TestConfigInitNewFile(t *testing.T) {
	e := newInitEnv(t)
	in := lines(
		"https://pve1.example.com:8006", // server
		initTestToken,                   // token
		"",                              // verify TLS: default yes
		"",                              // context name: default from host
	)
	if err := e.run(t, in, true); err != nil {
		t.Fatalf("init: %v\nstdout:\n%s", err, e.stdout.String())
	}

	cfg := e.load(t)
	if err := cfg.Validate(); err != nil {
		t.Fatalf("saved config is invalid: %v", err)
	}
	rc, err := cfg.Resolve("")
	if err != nil {
		t.Fatalf("resolve current context: %v", err)
	}
	if rc.Name != "pve1.example.com" {
		t.Errorf("context name = %q, want pve1.example.com", rc.Name)
	}
	if rc.Node.Server != "https://pve1.example.com:8006" || rc.Node.InsecureSkipTLSVerify {
		t.Errorf("node = %+v", rc.Node)
	}
	if rc.User.Token != initTestToken {
		t.Errorf("token = %q", rc.User.Token)
	}

	out := e.stdout.String()
	if strings.Contains(out, "Make it the current context") {
		t.Errorf("a new file must not ask about current-context:\n%s", out)
	}
	if !strings.Contains(out, "pvectl completion") {
		t.Errorf("missing completion hint:\n%s", out)
	}
	if strings.Contains(out, "11111111-2222") {
		t.Errorf("token secret echoed to stdout:\n%s", out)
	}

	// The connection was checked with the entered values, once.
	if e.clientUsed != 1 || e.lastNode.Server != "https://pve1.example.com:8006" || e.lastUser.Token != initTestToken {
		t.Errorf("client used %d times with node=%+v", e.clientUsed, e.lastNode)
	}
	if len(e.fake.Raws) != 1 || e.fake.Raws[0].Path != "/version" {
		t.Errorf("raw calls = %+v, want one GET /version", e.fake.Raws)
	}

	assertMode(t, e.configPath, 0600)
	assertMode(t, filepath.Dir(e.configPath), 0700)
}

func TestConfigInitAppendsToExisting(t *testing.T) {
	e := newInitEnv(t)
	e.writeExisting(t, testConfig)
	in := lines(
		"https://lab.example.com:8006/",
		initTestToken,
		"n",   // skip TLS verification
		"lab", // context name
		"n",   // keep current-context
	)
	if err := e.run(t, in, true); err != nil {
		t.Fatalf("init: %v\nstdout:\n%s", err, e.stdout.String())
	}

	t.Logf("screen (answers are not echoed by the scripted input):\n%s", e.stdout.String())

	cfg := e.load(t)
	if got := strings.Join(cfg.ContextNames(), ","); got != "production,development,lab" {
		t.Errorf("contexts = %s", got)
	}
	if cfg.CurrentContext != "production" {
		t.Errorf("current-context = %q, want production kept", cfg.CurrentContext)
	}
	n := cfg.GetNode("lab")
	if n == nil || !n.Node.InsecureSkipTLSVerify || n.Node.Server != "https://lab.example.com:8006" {
		t.Errorf("lab node = %+v", n)
	}
	if u := cfg.GetUser("admin@pam"); u == nil || u.User.Token != "admin@pam!ci=secret" {
		t.Errorf("existing user changed: %+v", u)
	}
	if !strings.Contains(e.stdout.String(), "Warning") {
		t.Errorf("skipping TLS verification must warn:\n%s", e.stdout.String())
	}
}

func TestConfigInitSetsCurrentWhenAsked(t *testing.T) {
	e := newInitEnv(t)
	e.writeExisting(t, testConfig)
	in := lines("https://lab.example.com:8006", initTestToken, "y", "lab", "y")
	if err := e.run(t, in, true); err != nil {
		t.Fatalf("init: %v", err)
	}
	if cur := e.load(t).CurrentContext; cur != "lab" {
		t.Errorf("current-context = %q, want lab", cur)
	}
}

func TestConfigInitOverwrite(t *testing.T) {
	t.Run("yes replaces in place", func(t *testing.T) {
		e := newInitEnv(t)
		e.writeExisting(t, testConfig)
		in := lines(
			"https://dev2.example.com:8006",
			initTestToken,
			"y",
			"development",
			"y", // overwrite
			"n", // keep current-context
		)
		if err := e.run(t, in, true); err != nil {
			t.Fatalf("init: %v\nstdout:\n%s", err, e.stdout.String())
		}
		cfg := e.load(t)
		if got := strings.Join(cfg.ContextNames(), ","); got != "production,development" {
			t.Errorf("contexts = %s (order must be kept)", got)
		}
		rc, err := cfg.Resolve("development")
		if err != nil {
			t.Fatal(err)
		}
		if rc.Node.Server != "https://dev2.example.com:8006" || rc.User.Token != initTestToken {
			t.Errorf("development = %+v", rc)
		}
		// The other context still resolves to what it had.
		prod, err := cfg.Resolve("production")
		if err != nil || prod.Node.Server != "https://prod.example.com:8006" || prod.User.Token != "admin@pam!ci=secret" {
			t.Errorf("production changed: %+v, %v", prod, err)
		}
	})

	t.Run("no leaves the file untouched", func(t *testing.T) {
		e := newInitEnv(t)
		e.writeExisting(t, testConfig)
		in := lines("https://dev2.example.com:8006", initTestToken, "y", "development", "n")
		err := e.run(t, in, true)
		if err == nil {
			t.Fatal("expected an error when overwrite is declined")
		}
		data, _ := os.ReadFile(e.configPath)
		if string(data) != testConfig {
			t.Errorf("file changed:\n%s", data)
		}
		if e.clientUsed != 0 {
			t.Errorf("connection checked after the user declined")
		}
	})
}

func TestConfigInitConnectionFailure(t *testing.T) {
	t.Run("declining to save writes nothing", func(t *testing.T) {
		e := newInitEnv(t)
		e.clientErr = errors.New("401 authentication failure")
		in := lines("https://pve1.example.com:8006", initTestToken, "", "", "n")
		err := e.run(t, in, true)
		if err == nil {
			t.Fatal("expected an error")
		}
		if !strings.Contains(e.stdout.String(), "401 authentication failure") {
			t.Errorf("reason not shown:\n%s", e.stdout.String())
		}
		if _, statErr := os.Stat(e.configPath); !os.IsNotExist(statErr) {
			t.Errorf("config file was written")
		}
	})

	t.Run("saving anyway writes the file", func(t *testing.T) {
		e := newInitEnv(t)
		e.clientErr = errors.New("connection refused")
		in := lines("https://pve1.example.com:8006", initTestToken, "", "", "y")
		if err := e.run(t, in, true); err != nil {
			t.Fatalf("init: %v", err)
		}
		if e.load(t).GetContext("pve1.example.com") == nil {
			t.Error("context not saved")
		}
	})
}

func TestConfigInitReasksInvalidInput(t *testing.T) {
	e := newInitEnv(t)
	in := lines(
		"pve1.example.com:8006", // no scheme
		"https://pve1.example.com:8006",
		"not-a-token",
		initTestToken,
		"maybe", // not yes/no
		"y",
		"",
	)
	if err := e.run(t, in, true); err != nil {
		t.Fatalf("init: %v\nstdout:\n%s", err, e.stdout.String())
	}
	out := e.stdout.String()
	for _, want := range []string{"https://", "user@realm!tokenid=secret", "yes or no"} {
		if !strings.Contains(out, want) {
			t.Errorf("stdout lacks %q:\n%s", want, out)
		}
	}
}

func TestConfigInitEndOfInput(t *testing.T) {
	e := newInitEnv(t)
	err := e.run(t, lines("https://pve1.example.com:8006"), true)
	if err == nil {
		t.Fatal("expected an error when input ends early")
	}
	if _, statErr := os.Stat(e.configPath); !os.IsNotExist(statErr) {
		t.Errorf("config file was written")
	}
}

func TestConfigInitFlags(t *testing.T) {
	t.Run("flags are not asked again", func(t *testing.T) {
		e := newInitEnv(t)
		// Only the TLS question is left to answer.
		err := e.run(t, lines("y"), true,
			"--server", "https://pve1.example.com:8006", "--token", initTestToken, "--name", "home")
		if err != nil {
			t.Fatalf("init: %v\nstdout:\n%s", err, e.stdout.String())
		}
		out := e.stdout.String()
		if strings.Contains(out, "server URL") || strings.Contains(out, "API token") || strings.Contains(out, "Context name") {
			t.Errorf("asked for a value given as a flag:\n%s", out)
		}
		if e.load(t).GetContext("home") == nil {
			t.Error("context home not saved")
		}
	})

	t.Run("non-terminal input with missing flags fails and names them", func(t *testing.T) {
		e := newInitEnv(t)
		err := e.run(t, "", false, "--name", "home")
		if err == nil {
			t.Fatal("expected an error")
		}
		for _, want := range []string{"--server", "--token"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("error %q does not name %s", err, want)
			}
		}
		if _, statErr := os.Stat(e.configPath); !os.IsNotExist(statErr) {
			t.Errorf("config file was written")
		}
	})

	t.Run("non-terminal input with every flag succeeds without prompts", func(t *testing.T) {
		e := newInitEnv(t)
		e.writeExisting(t, testConfig)
		err := e.run(t, "", false,
			"--server", "https://lab.example.com:8006", "--token", initTestToken,
			"--insecure-skip-tls-verify", "--name", "lab", "--set-current")
		if err != nil {
			t.Fatalf("init: %v", err)
		}
		cfg := e.load(t)
		if cfg.CurrentContext != "lab" || !cfg.GetNode("lab").Node.InsecureSkipTLSVerify {
			t.Errorf("current=%q node=%+v", cfg.CurrentContext, cfg.GetNode("lab"))
		}
		if strings.Contains(e.stdout.String(), "?") {
			t.Errorf("prompted on non-terminal input:\n%s", e.stdout.String())
		}
	})

	t.Run("non-terminal input does not overwrite without --overwrite", func(t *testing.T) {
		e := newInitEnv(t)
		e.writeExisting(t, testConfig)
		err := e.run(t, "", false,
			"--server", "https://dev2.example.com:8006", "--token", initTestToken, "--name", "development")
		if err == nil || !strings.Contains(err.Error(), "--overwrite") {
			t.Fatalf("err = %v, want a hint about --overwrite", err)
		}
		err = e.run(t, "", false,
			"--server", "https://dev2.example.com:8006", "--token", initTestToken, "--name", "development", "--overwrite")
		if err != nil {
			t.Fatalf("with --overwrite: %v", err)
		}
		if rc, _ := e.load(t).Resolve("development"); rc == nil || rc.Node.Server != "https://dev2.example.com:8006" {
			t.Errorf("development = %+v", rc)
		}
	})

	t.Run("non-terminal input fails on a failed connection check", func(t *testing.T) {
		e := newInitEnv(t)
		e.clientErr = errors.New("connection refused")
		err := e.run(t, "", false, "--server", "https://pve1.example.com:8006", "--token", initTestToken)
		if err == nil || !strings.Contains(err.Error(), "--skip-verify-connection") {
			t.Fatalf("err = %v, want a hint about --skip-verify-connection", err)
		}
		if _, statErr := os.Stat(e.configPath); !os.IsNotExist(statErr) {
			t.Errorf("config file was written")
		}
	})

	t.Run("--skip-verify-connection does not call the API", func(t *testing.T) {
		e := newInitEnv(t)
		e.clientErr = errors.New("must not be called")
		err := e.run(t, "", false, "--server", "https://pve1.example.com:8006", "--token", initTestToken,
			"--skip-verify-connection")
		if err != nil {
			t.Fatalf("init: %v", err)
		}
		if e.clientUsed != 0 {
			t.Errorf("client used %d times", e.clientUsed)
		}
	})

	t.Run("invalid flag values are rejected", func(t *testing.T) {
		e := newInitEnv(t)
		err := e.run(t, "", false, "--server", "ftp://pve1", "--token", initTestToken)
		if err == nil {
			t.Fatal("expected an error for a non-http server URL")
		}
		err = e.run(t, "", false, "--server", "https://pve1:8006", "--token", "secret-only")
		if err == nil {
			t.Fatal("expected an error for a malformed token")
		}
	})
}

func TestConfigInitHonorsPVECTLConfig(t *testing.T) {
	path := filepath.Join(t.TempDir(), "elsewhere", "config")
	t.Setenv("PVECTL_CONFIG", path)
	origTerm := initIsTerminal
	t.Cleanup(func() { initIsTerminal = origTerm })
	initIsTerminal = func(io.Reader) bool { return false }

	root := NewRootCmd(&cliopt.Factory{}, DefaultRegistry())
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&out)
	root.SetIn(strings.NewReader(""))
	root.SetArgs([]string{"config", "init", "--server", "https://pve1:8006", "--token", initTestToken,
		"--skip-verify-connection"})
	if err := root.Execute(); err != nil {
		t.Fatalf("init: %v", err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Errorf("config not written to PVECTL_CONFIG: %v", err)
	}
}

func assertMode(t *testing.T, path string, want os.FileMode) {
	t.Helper()
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := st.Mode().Perm(); got != want {
		t.Errorf("%s mode = %o, want %o", path, got, want)
	}
}

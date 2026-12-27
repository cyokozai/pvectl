package cmd

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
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

// initTestSecret is the secret half of initTestToken. No output may
// ever contain it.
const (
	initTestSecret = "11111111-2222-3333-4444-555555555555"
	initTestToken  = "root@pam!init=" + initTestSecret
)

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
	t.Setenv("PVECTL_TOKEN", "")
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
	err := root.Execute()

	// Whatever happened, the token's secret must not have been printed.
	all := e.stdout.String() + e.stderr.String()
	if err != nil {
		all += err.Error()
	}
	if strings.Contains(all, initTestSecret) {
		t.Errorf("token secret leaked into the output:\n%s", all)
	}
	return err
}

// screen is what the person at the terminal saw: questions, warnings
// and hints all go to stderr.
func (e *initEnv) screen() string { return e.stderr.String() }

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

func (e *initEnv) assertNotWritten(t *testing.T) {
	t.Helper()
	if _, err := os.Stat(e.configPath); !os.IsNotExist(err) {
		t.Errorf("config file was written")
	}
}

func (e *initEnv) assertUnchanged(t *testing.T, want string) {
	t.Helper()
	data, err := os.ReadFile(e.configPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != want {
		t.Errorf("file changed:\n%s", data)
	}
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
		t.Fatalf("init: %v\nscreen:\n%s", err, e.screen())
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

	screen := e.screen()
	if strings.Contains(screen, "Make it the current context") {
		t.Errorf("a new file must not ask about current-context:\n%s", screen)
	}
	if !strings.Contains(screen, "pvectl completion") {
		t.Errorf("missing completion hint:\n%s", screen)
	}
	if e.stdout.Len() != 0 {
		t.Errorf("stdout must stay empty, got:\n%s", e.stdout.String())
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
		t.Fatalf("init: %v\nscreen:\n%s", err, e.screen())
	}
	t.Logf("screen (answers are not echoed by the scripted input):\n%s", e.screen())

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
	if !strings.Contains(e.screen(), "Warning") {
		t.Errorf("skipping TLS verification must warn:\n%s", e.screen())
	}
	// Without --config, it would switch the context of another file.
	if want := "switch with: pvectl --config " + e.configPath + " config use-context lab\n"; !strings.Contains(e.screen(), want) {
		t.Errorf("screen does not have %q:\n%s", want, e.screen())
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

func TestConfigInitWarnsOnPlainHTTP(t *testing.T) {
	e := newInitEnv(t)
	err := e.run(t, "", false, "--server", "http://pve1.example.com:8006", "--token", initTestToken)
	if err != nil {
		t.Fatalf("init: %v", err)
	}
	if !strings.Contains(e.screen(), "unencrypted") {
		t.Errorf("http:// must warn that the token travels unencrypted:\n%s", e.screen())
	}
	if e.load(t).GetContext("pve1.example.com") == nil {
		t.Error("http:// must still be saved")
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
			t.Fatalf("init: %v\nscreen:\n%s", err, e.screen())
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
		e.assertUnchanged(t, testConfig)
		if e.clientUsed != 0 {
			t.Errorf("connection checked after the user declined")
		}
	})
}

// A node and a user called "lab" that two other contexts point at.
const sharedConfig = `apiVersion: v1
kind: Config
users:
  - name: lab
    user:
      token: lab@pve!old=old-secret
nodes:
  - name: lab
    node:
      server: https://lab.example.com:8006
contexts:
  - name: admin
    context:
      user: lab
      node: lab
  - name: ro
    context:
      user: lab
      node: lab
current-context: admin
`

func TestConfigInitSharedEntries(t *testing.T) {
	const want = `node "lab" is also used by contexts: admin, ro`

	t.Run("interactive confirmation names the other contexts", func(t *testing.T) {
		e := newInitEnv(t)
		e.writeExisting(t, sharedConfig)
		in := lines("https://lab2.example.com:8006", initTestToken, "y", "lab", "n")
		if err := e.run(t, in, true); err == nil {
			t.Fatal("expected an error when overwrite is declined")
		}
		for _, w := range []string{want, `user "lab" is also used by contexts: admin, ro`} {
			if !strings.Contains(e.screen(), w) {
				t.Errorf("screen lacks %q:\n%s", w, e.screen())
			}
		}
		e.assertUnchanged(t, sharedConfig)
	})

	t.Run("--overwrite warns on stderr", func(t *testing.T) {
		e := newInitEnv(t)
		e.writeExisting(t, sharedConfig)
		err := e.run(t, "", false, "--server", "https://lab2.example.com:8006", "--token", initTestToken,
			"--name", "lab", "--overwrite")
		if err != nil {
			t.Fatalf("init: %v", err)
		}
		if !strings.Contains(e.screen(), want) {
			t.Errorf("stderr lacks %q:\n%s", want, e.screen())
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
		if !strings.Contains(e.screen(), "401 authentication failure") {
			t.Errorf("reason not shown:\n%s", e.screen())
		}
		e.assertNotWritten(t)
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

	certErr := &tls.CertificateVerificationError{Err: x509.UnknownAuthorityError{}}

	t.Run("a certificate error suggests skipping verification (non-interactive)", func(t *testing.T) {
		e := newInitEnv(t)
		e.clientErr = certErr
		err := e.run(t, "", false, "--server", "https://pve1.example.com:8006", "--token", initTestToken)
		if err == nil || !strings.Contains(err.Error(), "--insecure-skip-tls-verify") {
			t.Fatalf("err = %v, want a hint about --insecure-skip-tls-verify", err)
		}
	})

	t.Run("a certificate error suggests skipping verification (interactive)", func(t *testing.T) {
		e := newInitEnv(t)
		e.clientErr = certErr
		in := lines("https://pve1.example.com:8006", initTestToken, "y", "", "n")
		if err := e.run(t, in, true); err == nil {
			t.Fatal("expected an error")
		}
		if !strings.Contains(e.screen(), "--insecure-skip-tls-verify") {
			t.Errorf("screen lacks the hint:\n%s", e.screen())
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
		t.Fatalf("init: %v\nscreen:\n%s", err, e.screen())
	}
	screen := e.screen()
	for _, want := range []string{"https://", "user@realm!tokenid=secret", "yes or no"} {
		if !strings.Contains(screen, want) {
			t.Errorf("screen lacks %q:\n%s", want, screen)
		}
	}
}

func TestConfigInitEndOfInput(t *testing.T) {
	e := newInitEnv(t)
	err := e.run(t, lines("https://pve1.example.com:8006"), true)
	if err == nil || !strings.Contains(err.Error(), "input ended before all questions were answered") {
		t.Fatalf("err = %v", err)
	}
	e.assertNotWritten(t)
}

// Ctrl-D at the hidden token prompt reaches us as a bare io.EOF from
// term.ReadPassword; it must read like any other early end of input.
func TestWrapInputEOF(t *testing.T) {
	err := wrapInputEOF(io.EOF)
	if !errors.Is(err, io.ErrUnexpectedEOF) || !strings.Contains(err.Error(), "input ended before all questions were answered") {
		t.Errorf("wrapInputEOF(io.EOF) = %v", err)
	}
	other := errors.New("boom")
	if wrapInputEOF(other) != other {
		t.Errorf("other errors must pass through")
	}
}

func TestConfigInitExistingFileChecks(t *testing.T) {
	t.Run("a broken file stops before any question", func(t *testing.T) {
		e := newInitEnv(t)
		broken := strings.Replace(testConfig, "node: dev\n", "node: missing\n", 1)
		e.writeExisting(t, broken)
		err := e.run(t, lines("https://pve1.example.com:8006", initTestToken, "", "lab", "n"), true)
		if err == nil || !strings.Contains(err.Error(), `context "development": node not found`) {
			t.Fatalf("err = %v", err)
		}
		if strings.Contains(e.screen(), "server URL") {
			t.Errorf("asked questions about a broken file:\n%s", e.screen())
		}
		e.assertUnchanged(t, broken)
	})

	// #93: init adds its entries and keeps everything else as written.
	t.Run("comments, unknown fields and order are kept", func(t *testing.T) {
		e := newInitEnv(t)
		original := "# my clusters\n" + strings.TrimPrefix(testConfig, "\n") + "preferences:\n  colors: true\n"
		original = strings.Replace(original, "      server: https://prod.example.com:8006\n",
			"      server: https://prod.example.com:8006\n      caFile: /etc/pve/ca.crt # mine\n", 1)
		e.writeExisting(t, original)
		err := e.run(t, "", false, "--server", "https://lab.example.com:8006", "--token", initTestToken, "--name", "lab")
		if err != nil {
			t.Fatalf("init: %v", err)
		}
		if strings.Contains(e.screen(), "will not be kept") {
			t.Errorf("stale warning:\n%s", e.screen())
		}
		want := strings.Replace(original, "nodes:\n",
			"  - name: lab\n    user:\n      token: "+initTestToken+"\nnodes:\n", 1)
		want = strings.Replace(want, "contexts:\n",
			"  - name: lab\n    node:\n      server: https://lab.example.com:8006\ncontexts:\n", 1)
		want = strings.Replace(want, "current-context:",
			"  - name: lab\n    context:\n      user: lab\n      node: lab\ncurrent-context:", 1)
		e.assertUnchanged(t, want)
	})

	// #148: such a file is the same as no file, and its comments stay.
	for name, original := range map[string]string{
		"empty":                 "",
		"blank lines":           "\n\n",
		"comments":              "# my clusters\n# at home\n",
		"comments and a marker": "# my clusters\n---\n",
	} {
		t.Run("a file without settings ("+name+") gets the new config", func(t *testing.T) {
			e := newInitEnv(t)
			e.writeExisting(t, original)
			err := e.run(t, "", false, "--server", "https://lab.example.com:8006", "--token", initTestToken, "--name", "lab")
			if err != nil {
				t.Fatalf("init: %v", err)
			}
			cfg := e.load(t)
			if err := cfg.Validate(); err != nil {
				t.Errorf("saved config: %v", err)
			}
			if cfg.CurrentContext != "lab" {
				t.Errorf("CurrentContext = %q, want lab", cfg.CurrentContext)
			}
			data, err := os.ReadFile(e.configPath)
			if err != nil {
				t.Fatal(err)
			}
			if comments := strings.TrimSpace(original); !strings.HasPrefix(string(data), comments) {
				t.Errorf("comments were lost")
			}
			assertMode(t, e.configPath, 0600)
		})
	}

	t.Run("an open default directory is warned about and left alone", func(t *testing.T) {
		e := newInitEnv(t)
		home := t.TempDir()
		t.Setenv("HOME", home)
		dir := filepath.Join(home, ".pvectl")
		e.configPath = filepath.Join(dir, "config")
		e.writeExisting(t, testConfig)
		if err := os.Chmod(dir, 0755); err != nil {
			t.Fatal(err)
		}
		err := e.run(t, "", false, "--server", "https://lab.example.com:8006", "--token", initTestToken, "--name", "lab")
		if err != nil {
			t.Fatalf("init: %v", err)
		}
		if !strings.Contains(e.screen(), "chmod 700 "+dir) {
			t.Errorf("no directory warning:\n%s", e.screen())
		}
		assertMode(t, dir, 0755)
		assertMode(t, e.configPath, 0600)
	})

	for name, mode := range map[string]os.FileMode{"0755": 0755, "1777": 0777 | os.ModeSticky} {
		t.Run("a --config directory ("+name+") is not warned about", func(t *testing.T) {
			e := newInitEnv(t)
			t.Setenv("HOME", t.TempDir())
			e.writeExisting(t, testConfig)
			dir := filepath.Dir(e.configPath)
			if err := os.Chmod(dir, mode); err != nil {
				t.Fatal(err)
			}
			err := e.run(t, "", false, "--server", "https://lab.example.com:8006", "--token", initTestToken, "--name", "lab")
			if err != nil {
				t.Fatalf("init: %v", err)
			}
			if strings.Contains(e.screen(), "accessible by other users") || strings.Contains(e.screen(), "chmod") {
				t.Errorf("unexpected directory warning:\n%s", e.screen())
			}
			assertMode(t, e.configPath, 0600)
		})
	}
}

func TestConfigInitFlags(t *testing.T) {
	t.Run("flags are not asked again", func(t *testing.T) {
		e := newInitEnv(t)
		// Only the TLS question is left to answer.
		err := e.run(t, lines("y"), true,
			"--server", "https://pve1.example.com:8006", "--token", initTestToken, "--name", "home")
		if err != nil {
			t.Fatalf("init: %v\nscreen:\n%s", err, e.screen())
		}
		screen := e.screen()
		if strings.Contains(screen, "server URL") || strings.Contains(screen, "API token") || strings.Contains(screen, "Context name") {
			t.Errorf("asked for a value given as a flag:\n%s", screen)
		}
		if e.load(t).GetContext("home") == nil {
			t.Error("context home not saved")
		}
	})

	t.Run("--server is trimmed for checking and saving", func(t *testing.T) {
		e := newInitEnv(t)
		err := e.run(t, "", false, "--server", "  https://pve1.example.com:8006/ ", "--token", initTestToken)
		if err != nil {
			t.Fatalf("init: %v", err)
		}
		if n := e.load(t).GetNode("pve1.example.com"); n == nil || n.Node.Server != "https://pve1.example.com:8006" {
			t.Errorf("node = %+v", n)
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
		e.assertNotWritten(t)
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
		if strings.Contains(e.screen(), "?") {
			t.Errorf("prompted on non-terminal input:\n%s", e.screen())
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
		e.assertNotWritten(t)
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
		for _, bad := range []string{"secret-only", "root@pam!=x", "@pam!id=x", "root@pam!id="} {
			if err := e.run(t, "", false, "--server", "https://pve1:8006", "--token", bad); err == nil {
				t.Errorf("token %q: expected an error", bad)
			}
		}
	})
}

func TestConfigInitTokenWithoutCommandLine(t *testing.T) {
	t.Run("PVECTL_TOKEN is used and not asked for", func(t *testing.T) {
		e := newInitEnv(t)
		t.Setenv("PVECTL_TOKEN", initTestToken)
		err := e.run(t, lines("y", "home"), true, "--server", "https://pve1.example.com:8006")
		if err != nil {
			t.Fatalf("init: %v\nscreen:\n%s", err, e.screen())
		}
		if strings.Contains(e.screen(), "API token") {
			t.Errorf("asked for the token although PVECTL_TOKEN is set:\n%s", e.screen())
		}
		if u := e.load(t).GetUser("home"); u == nil || u.User.Token != initTestToken {
			t.Errorf("user = %+v", u)
		}
	})

	t.Run("PVECTL_TOKEN satisfies non-terminal input", func(t *testing.T) {
		e := newInitEnv(t)
		t.Setenv("PVECTL_TOKEN", initTestToken)
		if err := e.run(t, "", false, "--server", "https://pve1.example.com:8006"); err != nil {
			t.Fatalf("init: %v", err)
		}
	})

	t.Run("--token beats PVECTL_TOKEN", func(t *testing.T) {
		e := newInitEnv(t)
		t.Setenv("PVECTL_TOKEN", "env@pam!x=from-env")
		if err := e.run(t, "", false, "--server", "https://pve1.example.com:8006", "--token", initTestToken); err != nil {
			t.Fatalf("init: %v", err)
		}
		if u := e.load(t).GetUser("pve1.example.com"); u == nil || u.User.Token != initTestToken {
			t.Errorf("user = %+v", u)
		}
	})

	t.Run("--token-stdin reads one line and asks nothing", func(t *testing.T) {
		e := newInitEnv(t)
		// Even on a terminal, --token-stdin means no questions.
		err := e.run(t, initTestToken+"\n", true, "--server", "https://pve1.example.com:8006", "--token-stdin")
		if err != nil {
			t.Fatalf("init: %v\nscreen:\n%s", err, e.screen())
		}
		if strings.Contains(e.screen(), "?") {
			t.Errorf("asked a question with --token-stdin:\n%s", e.screen())
		}
		if u := e.load(t).GetUser("pve1.example.com"); u == nil || u.User.Token != initTestToken {
			t.Errorf("user = %+v", u)
		}
	})

	t.Run("--token-stdin still needs --server", func(t *testing.T) {
		e := newInitEnv(t)
		err := e.run(t, initTestToken+"\n", true, "--token-stdin")
		if err == nil || !strings.Contains(err.Error(), "--server") {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("--token and --token-stdin together are refused", func(t *testing.T) {
		e := newInitEnv(t)
		err := e.run(t, initTestToken+"\n", false, "--server", "https://pve1:8006", "--token", initTestToken, "--token-stdin")
		if err == nil {
			t.Fatal("expected an error")
		}
	})

	t.Run("--token-stdin with empty input fails", func(t *testing.T) {
		e := newInitEnv(t)
		err := e.run(t, "", false, "--server", "https://pve1:8006", "--token-stdin")
		if err == nil {
			t.Fatal("expected an error")
		}
		e.assertNotWritten(t)
	})
}

func TestConfigInitHonorsPVECTLConfig(t *testing.T) {
	path := filepath.Join(t.TempDir(), "elsewhere", "config")
	t.Setenv("PVECTL_CONFIG", path)
	t.Setenv("PVECTL_TOKEN", "")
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

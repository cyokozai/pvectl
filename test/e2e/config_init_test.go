package e2e

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cyokozai/pvectl/internal/cliopt"
	"github.com/cyokozai/pvectl/internal/cmd"
	"github.com/cyokozai/pvectl/internal/config"
	"github.com/cyokozai/pvectl/test/pvefake"
)

// config init checks the token through the real SDK stack before it
// saves, and the saved context then works for an ordinary command.
func TestConfigInitAgainstFake(t *testing.T) {
	s := pvefake.New()
	t.Cleanup(s.Close)
	s.Token = token

	path := filepath.Join(t.TempDir(), "pvectl", "config")
	run := func(args ...string) (string, error) {
		var out bytes.Buffer
		root := cmd.NewRootCmd(&cliopt.Factory{}, cmd.DefaultRegistry())
		root.SetIn(strings.NewReader("")) // not a terminal: flags only
		root.SetOut(&out)
		root.SetErr(&out)
		root.SetArgs(append([]string{"--config", path}, args...))
		err := root.Execute()
		return out.String(), err
	}

	t.Run("a wrong token is caught and nothing is saved", func(t *testing.T) {
		const wrongSecret = "deadbeef-wrong-secret-0000"
		out, err := run("config", "init", "--server", s.URL(), "--name", "fake",
			"--token", "ci@pam!pvectl="+wrongSecret)
		if err == nil {
			t.Fatalf("expected the connection check to fail; output:\n%s", out)
		}
		if strings.Contains(out+err.Error(), wrongSecret) {
			t.Errorf("token secret leaked:\n%s\n%v", out, err)
		}
		cfg, lerr := config.Load(path)
		if lerr != nil || len(cfg.Contexts) != 0 {
			t.Errorf("config was written: %+v %v", cfg, lerr)
		}
	})

	t.Run("the right token is saved and usable", func(t *testing.T) {
		out, err := run("config", "init", "--server", s.URL(), "--name", "fake", "--token", token)
		if err != nil {
			t.Fatalf("init: %v\n%s", err, out)
		}
		if secret := token[strings.Index(token, "=")+1:]; strings.Contains(out, secret) {
			t.Errorf("token secret leaked:\n%s", out)
		}
		if !strings.Contains(out, "Proxmox VE "+pvefake.FakeVersion) {
			t.Errorf("version not reported:\n%s", out)
		}
		if !s.SawRequest("GET", "/api2/json/version") {
			t.Errorf("GET /version not called: %v", s.Requests())
		}
		if out, err := run("get", "vm"); err != nil {
			t.Fatalf("get vm with the new context: %v\n%s", err, out)
		}
	})
}

package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// anchored is a valid config that uses anchors, aliases and merge keys
// in every place pvectl reads.
const anchored = `x-base: &base
  insecureSkipTLSVerify: true
x-cred: &cred
  username: root@pam
  password: hunter2
x-named: &named
  name: merged
apiVersion: v1
kind: Config
users:
  - name: &b a
    user:
      <<: *cred
  - name: t
    user:
      token: &tok root@pam!t=OLD
  - name: t2
    user:
      token: *tok
nodes:
  - name: *b
    note: mine
    node:
      <<: *base
      server: https://a:8006
  - name: b
    note: bnote
    node:
      server: https://b:8006
  - <<: *named
    note: from a merge
    node:
      server: https://m:8006
contexts:
  - name: a
    context:
      user: a
      node: a
  - name: b
    context:
      user: a
      node: b
current-context: a
`

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func loadConfig(t *testing.T, path string) *Config {
	t.Helper()
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

// assertRefused checks that Save fails, says where to look, shows no
// secret, and leaves the file and its directory as they were.
func assertRefused(t *testing.T, cfg *Config, path, mention string) {
	t.Helper()
	before := readFile(t, path)
	err := Save(cfg, path)
	if after := readFile(t, path); after != before {
		t.Errorf("file changed:\n%s", after)
	}
	if entries, _ := os.ReadDir(filepath.Dir(path)); len(entries) != 1 {
		t.Errorf("leftover files: %v", entries)
	}
	if err == nil {
		t.Fatal("Save() error = nil, want an error")
	}
	if !strings.Contains(err.Error(), mention) {
		t.Errorf("error does not mention %q: %v", mention, err)
	}
	for _, secret := range []string{"hunter2", "OLD", "NEW"} {
		if strings.Contains(err.Error(), secret) {
			t.Errorf("error shows the secret %q", secret)
		}
	}
}

// Entries the save does not change keep their anchors, aliases, merge
// keys and unknown keys exactly as written.
func TestSaveLeavesUnchangedAnchorsAlone(t *testing.T) {
	path := writeTempConfig(t, anchored)
	cfg := loadConfig(t, path)
	cfg.CurrentContext = "b"
	if err := Save(cfg, path); err != nil {
		t.Fatalf("Save() error = %v", err)
	}
	want := strings.Replace(anchored, "current-context: a", "current-context: b", 1)
	if got := readFile(t, path); got != want {
		t.Errorf("saved file:\n%s\nwant:\n%s", got, want)
	}
}

// Changing the value behind an anchor keeps the old value for the other
// entries pvectl reads.
func TestSaveSeparatesKnownAliasFromChangedAnchor(t *testing.T) {
	path := writeTempConfig(t, anchored)
	cfg := loadConfig(t, path)
	cfg.GetUser("t").User.Token = "root@pam!t=NEW"
	if err := Save(cfg, path); err != nil {
		t.Fatalf("Save() error = %v", err)
	}
	got := loadConfig(t, path)
	if got.GetUser("t").User.Token != "root@pam!t=NEW" || got.GetUser("t2").User.Token != "root@pam!t=OLD" {
		t.Errorf("tokens of t and t2 did not come back as saved")
	}
}

// A save that would break or silently change what the person wrote is
// refused, and the file stays as it was.
func TestSaveRefusesWhatItCannotWrite(t *testing.T) {
	const rest = `apiVersion: v1
kind: Config
nodes: []
contexts: []
current-context: ""
`
	tests := []struct {
		name, file string
		change     func(*Config)
		mention    string
	}{
		{
			name: "removed key has an anchor used by an unknown key",
			file: rest + `users:
  - name: a
    user:
      username: root@pam
      password: &pw hunter2
backup-password: *pw
`,
			change:  func(c *Config) { c.GetUser("a").User = User{Token: "root@pam!x=NEW"} },
			mention: "line 11",
		},
		{
			name: "changed value has an anchor used by an unknown key",
			file: rest + `users:
  - name: a
    user:
      token: &tok root@pam!x=OLD
old-token: *tok
`,
			change:  func(c *Config) { c.GetUser("a").User.Token = "root@pam!x=NEW" },
			mention: "line 10",
		},
		{
			name: "changed entry has an anchor used by an unknown key",
			file: rest + `users:
  - name: a
    user: &user
      token: root@pam!x=OLD
saved-user: *user
`,
			change:  func(c *Config) { c.GetUser("a").User.Token = "root@pam!x=NEW" },
			mention: "line 10",
		},
		{
			name:    "a merge key turns TLS verification off",
			file:    anchored,
			change:  func(c *Config) { c.GetNode("a").Node = Node{Server: "https://new:8006"} },
			mention: `node "a"`,
		},
		{
			name:    "a merge key supplies a password next to the token",
			file:    anchored,
			change:  func(c *Config) { c.GetUser("a").User = User{Token: "root@pam!x=NEW"} },
			mention: `user "a"`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := writeTempConfig(t, tt.file)
			cfg := loadConfig(t, path)
			tt.change(cfg)
			assertRefused(t, cfg, path, tt.mention)
		})
	}
}

// A file broken by another edit after Load is not regenerated.
func TestSaveRefusesUnreadableFile(t *testing.T) {
	for name, broken := range map[string]string{
		"syntax error": "# precious\nusers: [\nnote: mine\n",
		"wrong type":   "# precious\nusers: hunter2\nnote: mine\n",
		"wrong tag":    "# precious\nusers:\n  - name: a\n    user:\n      password: !!int hunter2\n",
		"not a map":    "# precious\nhunter2\n",
	} {
		t.Run(name, func(t *testing.T) {
			path := writeTempConfig(t, broken)
			assertRefused(t, NewConfig(), path, path)
		})
	}
}

// A document marker does not make a comment-only file lose its comments.
func TestSaveKeepsCommentsAboveDocumentMarker(t *testing.T) {
	path := writeTempConfig(t, "# precious\n---\n")
	cfg := NewConfig()
	cfg.CurrentContext = "x"
	if err := Save(cfg, path); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, path); !strings.HasPrefix(got, "# precious\n") {
		t.Errorf("saved file:\n%s", got)
	}
	if got := loadConfig(t, path); got.CurrentContext != "x" {
		t.Errorf("CurrentContext = %q, want x", got.CurrentContext)
	}
}

const plainConfig = `apiVersion: v1
kind: Config
users:
  - name: u
    user:
      token: root@pam!x=OLD
nodes:
  - name: n
    node:
      server: https://n:8006
contexts:
  - name: a
    context:
      user: u
      node: n
  - name: b
    context:
      user: u
      node: n
current-context: a
`

// A config below an unusual comment is still a config: the save edits
// it and does not add a second one (#146).
func TestSaveEditsConfigBelowUnusualComment(t *testing.T) {
	long := "# " + strings.Repeat("x", 70*1024) + "\n"
	for name, tt := range map[string]struct{ file, want string }{
		"a comment line over 64KB": {
			file: long + plainConfig,
			want: long + strings.Replace(plainConfig, "current-context: a", "current-context: b", 1),
		},
		"CR line endings": {
			file: strings.ReplaceAll("# mine\n"+plainConfig, "\n", "\r"),
			want: "# mine\n" + strings.Replace(plainConfig, "current-context: a", "current-context: b", 1),
		},
	} {
		t.Run(name, func(t *testing.T) {
			path := writeTempConfig(t, tt.file)
			cfg := loadConfig(t, path)
			cfg.CurrentContext = "b"
			if err := Save(cfg, path); err != nil {
				t.Fatalf("Save() error = %v", err)
			}
			if got := readFile(t, path); got != tt.want {
				t.Errorf("saved file (%d bytes) is not the original (%d bytes) with current-context: b", len(got), len(tt.want))
			}
			if got := loadConfig(t, path); got.CurrentContext != "b" {
				t.Errorf("CurrentContext = %q, want b", got.CurrentContext)
			}
		})
	}
}

// pvectl reads the first document only. A config written below an empty
// first document would not be read, and replacing the file would lose
// the rest of it (#146).
func TestSaveRefusesEmptyFirstDocument(t *testing.T) {
	for name, file := range map[string]string{
		"markers only":         "---\n---\n",
		"comments and markers": "# C1\n---\n# C2\n---\n",
		"a second document":    "---\n---\nnote: hunter2\n",
		"a null with comments": "# C1\nnull # C2\n",
	} {
		t.Run(name, func(t *testing.T) {
			path := writeTempConfig(t, file)
			cfg := NewConfig()
			cfg.CurrentContext = "x"
			assertRefused(t, cfg, path, path)
		})
	}
}

// An error about an alias gives its line, not the anchor's name: text
// after a * may be an unquoted password (#147).
func TestSaveErrorHidesAnchorName(t *testing.T) {
	path := writeTempConfig(t, strings.Replace(plainConfig, "token: ", "token: &hunter2 ", 1)+"old: *hunter2\n")
	cfg := loadConfig(t, path)
	cfg.GetUser("u").User.Token = "root@pam!x=NEW"
	assertRefused(t, cfg, path, "line 21")
}

// Save edits the first document and keeps everything from the marker
// that ends it, byte for byte (#156).
func TestSaveKeepsLaterDocuments(t *testing.T) {
	const second = "---\n# second document: my notes\nbackup:\n    schedule: daily # at night\n\n\n    keep:   7\n"
	files := map[string]struct{ first, rest string }{
		"a mapping":             {plainConfig, second},
		"four documents":        {plainConfig, second + second + "---\nlast: 1\n"},
		"comments only":         {plainConfig, "---\n# a note\n\n# another\n"},
		"an empty document":     {plainConfig, "---\n"},
		"empty documents":       {plainConfig, "---\n---\n\n---\n"},
		"comment on the marker": {plainConfig, "--- # mine\nx: 1\n"},
		"tab after the marker":  {plainConfig, "---\t# mine\nx: 1\n"},
		"a scalar":              {plainConfig, "--- value\n"},
		"a block scalar":        {plainConfig, "--- |\n  text\n  ---\n"},
		"a list":                {plainConfig, "---\n- 1\n-   two\n"},
		"anchors":               {plainConfig, "---\na: &x {k: 1}\nb: *x\nc:\n  <<: *x\n"},
		"an explicit end":       {plainConfig, "...\n# between\n\n" + second + "...\n"},
		"directives":            {plainConfig, "...\n%YAML 1.1\n---\nx: 1\n"},
		"no final line break":   {plainConfig, "---\nx: 1"},
		"marker at end of file": {plainConfig, "---"},
		"final blank lines":     {plainConfig, "---\nx: 1\n\n\n"},
		"CRLF":                  {strings.ReplaceAll(plainConfig, "\n", "\r\n"), strings.ReplaceAll(second, "\n", "\r\n")},
		"CR":                    {strings.ReplaceAll(plainConfig, "\n", "\r"), strings.ReplaceAll(second, "\n", "\r")},
		"not valid YAML":        {plainConfig, "---\nx: \"unclosed\n"},
		"a second config":       {plainConfig, "---\n" + plainConfig},
		"first has a marker":    {"# mine\n--- # config\n" + plainConfig, second},
		"first has directives":  {"%YAML 1.1\n---\n" + plainConfig, second},
		"first has a BOM":       {"\uFEFF# mine\n---\n" + plainConfig, second},
		"markers inside the first": {
			plainConfig + "note: a --- b\nquoted: \"x\n  ---\n  y\"\nplain: x\n  ---\n  y\nblock: |\n  ---\n  ...\n\n  end\n----: 1\n---x: 2\n# ---\n",
			second,
		},
	}
	changes := map[string]func(*Config){
		"use-context": func(c *Config) { c.CurrentContext = "b" },
		"overwrite":   func(c *Config) { c.GetUser("u").User.Token = "root@pam!x=NEW" },
		"add": func(c *Config) {
			c.Nodes = append(c.Nodes, NamedNode{Name: "m", Node: Node{Server: "https://m:8006"}})
		},
		"remove": func(c *Config) { c.Contexts = c.Contexts[:1] },
	}
	for name, file := range files {
		for op, change := range changes {
			t.Run(name+"/"+op, func(t *testing.T) {
				// The first document alone says what its edit looks like.
				alone := writeTempConfig(t, file.first)
				path := writeTempConfig(t, file.first+file.rest)
				var cfg *Config
				for _, p := range []string{alone, path} {
					cfg = loadConfig(t, p)
					change(cfg)
					if err := Save(cfg, p); err != nil {
						t.Fatalf("Save() error = %v", err)
					}
				}
				if got, want := readFile(t, path), readFile(t, alone)+file.rest; got != want {
					t.Errorf("saved file:\n%q\nwant:\n%q", got, want)
				}
				if where := difference(cfg, loadConfig(t, path)); where != "" {
					t.Errorf("%s was not saved", where)
				}
			})
		}
	}
}

// When the end of the first document is not certain, the save would
// lose text without a word, so it is refused (#156).
func TestSaveRefusesUnclearDocumentEnd(t *testing.T) {
	utf16 := func(s string) string {
		out := []byte{0xFF, 0xFE}
		for _, b := range []byte(s) {
			out = append(out, b, 0)
		}
		return string(out)
	}
	for name, file := range map[string]string{
		"text after a flow mapping": "{apiVersion: v1, kind: Config}\nnote: hunter2\n",
		"text after an end marker":  plainConfig + "...\nnote: hunter2\n",
		"directive without an end":  plainConfig + "%YAML 1.1\n---\nnote: hunter2\n",
		"UTF-16":                    utf16(plainConfig + "---\nnote: hunter2\n"),
	} {
		t.Run(name, func(t *testing.T) {
			path := writeTempConfig(t, file)
			cfg := loadConfig(t, path)
			cfg.CurrentContext = "x"
			assertRefused(t, cfg, path, "another file")
		})
	}
}

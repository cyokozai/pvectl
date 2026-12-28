package e2e

import (
	"fmt"
	"os"
	"strings"
	"testing"
)

// An error about a manifest says where the mistake is, by the line of the
// file, and what belongs there. Every command that reads manifests says the
// same.
func TestManifestErrorsSayWhereAndWhat(t *testing.T) {
	for _, g := range guestTypes {
		// The first document and the comment move the lines, and the list
		// is written as pvectl itself would not.
		first := creatableDoc(g, "db", "") + "---\n"
		valid := "# a comment\n" + creatableDoc(g, "web", "")
		end := strings.Count(first+valid, "\n")
		head := valid[:strings.Index(valid, "metadata:")]
		headEnd := strings.Count(first+head, "\n")
		block := secretBlocks[g.arg]
		for _, tc := range []struct{ name, doc, want string }{
			{"wrong type", valid + "\n\n  startOnBoot: hunter2\n",
				fmt.Sprintf("line %d: spec.startOnBoot must be true or false", end+3)},
			{"wrong type in a list", valid + "  networks:\n    -\n      name: net0\n      # the tag\n      tag: hunter2\n",
				fmt.Sprintf("line %d: spec.networks[0].tag must be a whole number", end+5)},
			{"flow style over several lines", valid + "  networks: [{name: net0,\n    bridge: vmbr0,\n    tag: hunter2}]\n",
				fmt.Sprintf("line %d: spec.networks[0].tag must be a whole number", end+3)},
			{"text for a mapping", valid + "  " + block + ": hunter2\n",
				fmt.Sprintf("line %d: spec.%s must be a mapping with the fields ", end+1, block)},
			{"text for a list", valid + "  tags: hunter2\n",
				fmt.Sprintf("line %d: spec.tags must be a list", end+1)},
			{"list for text", valid + "  description: [hunter2]\n",
				fmt.Sprintf("line %d: spec.description must be a single text value", end+1)},
			{"no space after a colon", valid + "  " + block + ": {passwordFrom:hunter2}\n",
				fmt.Sprintf("line %d: unknown field in spec.%s (its name is not shown", end+1, block)},
			{"unknown field", valid + "  networks:\n    - vlan: hunter2\n",
				fmt.Sprintf(`line %d: unknown field "vlan" in spec.networks[0]`, end+2)},
			{"metadata", head + "metadata: hunter2\n",
				fmt.Sprintf("line %d: metadata must be a mapping with the fields name, labels, annotations", headEnd+1)},
			{"label", head + "metadata:\n  labels:\n    a: [hunter2]\n",
				fmt.Sprintf("line %d: metadata.labels.a must be a single text value", headEnd+3)},
			{"document", "hunter2\n",
				fmt.Sprintf("line %d: the document must be a mapping with the fields apiVersion, kind, metadata, spec, status", strings.Count(first, "\n")+1)},
			{"no value in flow style", valid + "  networks: [{name: net0, tag: }]\n",
				fmt.Sprintf("line %d: spec.networks[0].tag has no value; it must be a whole number, like 2", end+1)},
			{"no value and another mistake", valid + "  networks: [{name: net0, tag}]\n  startOnBoot: hunter2\n",
				fmt.Sprintf("2 mistakes:\n  line %d: spec.networks[0].tag has no value; it must be a whole number, like 2\n  line %d: spec.startOnBoot must be true or false", end+1, end+2)},
			{"quoted vmid", strings.Replace(valid, "spec:\n", "spec:\n  vmid: \"200\"\n", 1),
				fmt.Sprintf("line %d: spec.vmid must be a whole number, like 2, without quotes", strings.Count(first+valid[:strings.Index(valid, "spec:")], "\n")+2)},
			{"quoted boolean", valid + "  startOnBoot: 'true'\n",
				fmt.Sprintf("line %d: spec.startOnBoot must be true or false, without quotes", end+1)},
			{"alias in the spec", valid + "  description: &d hunter2\n  startOnBoot: *d\n",
				fmt.Sprintf("line %d: spec.startOnBoot must be true or false", end+2)},
			{"alias of an anchor outside the spec", strings.Replace(valid, "metadata:\n", "metadata:\n  labels: {a: &hunter2 x}\n", 1) + "  description: *hunter2\n",
				"an alias (*name) in the spec refers to an anchor outside it"},
		} {
			for _, verb := range []string{"apply --dry-run=client", "apply", "diff", "delete"} {
				t.Run(g.arg+"/"+tc.name+"/"+verb, func(t *testing.T) {
					e := newNodesEnv(t, g.guest(905, "db", "stopped", 1, 512))
					path := writeDocs(t, first+tc.doc)
					_, stderr, err := e.run(t, append(strings.Fields(verb), "-f", path)...)
					if err == nil {
						t.Fatal("the manifest was accepted")
					}
					output := stderr + err.Error()
					if !strings.Contains(output, tc.want) || !strings.Contains(output, path) {
						t.Errorf("error = %s\nwant    %s: ... %s", output, path, tc.want)
					}
					if strings.Contains(output, "hunter2") {
						t.Errorf("error = %s, want one that does not quote the value", output)
					}
					if strings.Contains(output, "unmarshal errors") {
						t.Errorf("error = %s, want one without the library's heading", output)
					}
				})
			}
		}
	}
}

// All ways to leave the spec empty get one answer: that it is empty, and
// which fields it needs.
func TestManifestWithAnEmptySpec(t *testing.T) {
	for _, tc := range []struct {
		g       guestType
		needs   string
		minimum string
	}{
		{vmType, "a VirtualMachine needs at least spec.targetNode, " +
			"and to be created also spec.resources.cpu.cores and spec.resources.memory, or spec.clone",
			"{targetNode: pve1, resources: {cpu: {cores: 1}, memory: 512}}"},
		{lxcType, "a LinuxContainer needs at least spec.targetNode and spec.unprivileged, " +
			"and to be created also spec.osTemplate",
			`{targetNode: pve1, unprivileged: true, osTemplate: {volid: "local:vztmpl/a.tar.zst"}}`},
	} {
		doc := guestDoc(tc.g, "web", "")
		doc = doc[:strings.Index(doc, "spec:")]
		t.Run(tc.g.arg+"/the fields it names are enough", func(t *testing.T) {
			mustRun(t, newNodesEnv(t), "apply", "--dry-run=client", "-f", writeDocs(t, doc+"spec: "+tc.minimum+"\n"))
		})
		for name, spec := range map[string]string{
			"no line": "",
			"nothing": "spec:\n",
			"tilde":   "spec: ~\n",
			"null":    "spec: null\n",
			"mapping": "spec: {}\n",
			"comment": "spec:\n  # targetNode: pve1\n",
			"anchor":  "spec: &a\n",
		} {
			for _, verb := range []string{"apply --dry-run=client", "apply", "diff", "delete"} {
				t.Run(tc.g.arg+"/"+name+"/"+verb, func(t *testing.T) {
					e := newNodesEnv(t)
					path := writeDocs(t, doc+spec)
					_, stderr, err := e.run(t, append(strings.Fields(verb), "-f", path)...)
					want := path + ": the spec is empty; " + tc.needs
					if err == nil || !strings.Contains(stderr+err.Error(), want) {
						t.Errorf("error = %s%v\nwant    %s", stderr, err, want)
					}
					assertNoWrites(t, e)
				})
			}
		}
	}
}

// The checks of the config file say which entry and field is wrong, and
// what belongs there.
func TestConfigErrorsSayWhereAndWhat(t *testing.T) {
	for _, tc := range []struct{ old, new, want string }{
		{"apiVersion: v1", "apiVersion: hunter2", `unsupported apiVersion (expected "v1")`},
		{"kind: Config", "kind: hunter2", `unsupported kind (expected "Config")`},
		{`server: "https://pve.example.com:8006"`, `server: "fake@pve!t=hunter2"`,
			`node "a": invalid server URL (expected one like https://pve.example.com:8006)`},
		{`server: "https:`, `server: "hunter2:`,
			`node "a": server URL scheme must be http or https (expected a URL like https://pve.example.com:8006)`},
		{"{user: a,", "{user: a@pam!x=hunter2,", `context "a": user not found; its user must be the name of an entry in users`},
		{"{user: a, node: a}", "{user: a, node: hunter2}", `context "a": node not found; its node must be the name of an entry in nodes`},
		{"current-context: a", "current-context: hunter2", "current-context: context not found; it must be the name of an entry in contexts"},
	} {
		t.Run(tc.want, func(t *testing.T) {
			if !strings.Contains(fullConfig, tc.old) {
				t.Fatalf("the config has no %q", tc.old)
			}
			e := newNodesEnv(t)
			if err := os.WriteFile(e.configPath, []byte(strings.Replace(fullConfig, tc.old, tc.new, 1)), 0600); err != nil {
				t.Fatal(err)
			}
			_, _, err := e.run(t, "config", "current-context")
			if err == nil || err.Error() != "invalid config:\n  - "+tc.want {
				t.Errorf("error = %v\nwant    %s", err, tc.want)
			}
		})
	}
}

// A syntax error without a line, as yaml.v3 leaves those of the first line
// and of the encoding, still says what is wrong.
func TestSyntaxErrorsWithoutALineSayWhat(t *testing.T) {
	for _, tc := range []struct{ name, doc, want string }{
		{"missing comma", `{"apiVersion": "pve.io/v1alpha1" "kind": "SECRETVALUE"}`, "did not find expected ',' or '}'"},
		{"two keys on one line", "apiVersion: pve.io/v1alpha1 kind: SECRETVALUE\n", "mapping values are not allowed in this context"},
		{"Shift_JIS", "# \x90\xdd\x92\xe8\nkind: SECRETVALUE\n", "invalid leading UTF-8 octet"},
		{"CR line ends", "kind: VirtualMachine\r\rmetadata: {name: *SECRETVALUE}\r", "line 3: a value that starts with *"},
	} {
		for _, verb := range []string{"apply --dry-run=client", "diff", "delete", "config"} {
			t.Run(tc.name+"/"+verb, func(t *testing.T) {
				e := newNodesEnv(t)
				path := writeDocs(t, tc.doc)
				args := append(strings.Fields(verb), "-f", path)
				if verb == "config" {
					e.configPath, args = path, []string{"config", "current-context"}
				}
				_, stderr, err := e.run(t, args...)
				output := stderr + fmt.Sprint(err)
				if err == nil || !strings.Contains(output, tc.want) || strings.Contains(output, "SECRETVALUE") {
					t.Errorf("error = %s\nwant    ... %s, without the value", output, tc.want)
				}
			})
		}
	}
}

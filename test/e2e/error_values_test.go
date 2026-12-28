package e2e

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/cyokozai/pvectl/internal/config"
	"github.com/cyokozai/pvectl/internal/resource/lxc"
	"github.com/cyokozai/pvectl/internal/resource/vm"
	"github.com/cyokozai/pvectl/internal/runtime"
)

// marks stand for a secret written in the wrong place, as text and as a
// number.
var marks = []string{"SECRETVALUE", "987654321"}

// misplaced are the ways a secret ends up where another value belongs.
// Each is one line of YAML.
var misplaced = []string{
	"SECRETVALUE-xyz",
	"admin@pam!ci=SECRETVALUE",
	"https://user:SECRETVALUE@example.com/",
	"SECRETVALUE://example.com",
	"987654321",
	"-987654321",
	"[SECRETVALUE]",
	"{password: SECRETVALUE}",
	"{passwordFrom:SECRETVALUE}",
	"{passwordFrom:SECRETVALUE: 1, passwordFrom:SECRETVALUE: 2}",
	"{[SECRETVALUE]: 1}",
	"{<<: SECRETVALUE}",
	"{~: SECRETVALUE}",
	"*SECRETVALUE",
	"!!int SECRETVALUE",
	"!!binary SECRETVALUE",
	`"\SECRETVALUE"`,
	`"SECRETVALUE"`,
	"'987654321'",
	"98765432109876543210",
	`""`,
}

// Together the manifests of a kind have every field of its spec; two are
// needed as some fields exclude each other.
var fullManifests = map[string][]string{
	"vm": {`
apiVersion: pve.io/v1alpha1
kind: VirtualMachine
metadata:
  name: web
  labels: {app: web}
  annotations: {note: x}
spec:
  targetNode: pve1
  vmid: 120
  pool: lab
  description: text
  resources:
    cpu: {cores: 1, sockets: 1, type: host}
    memory: 512
  disks:
    - {name: scsi0, size: 32G, storage: local, format: raw, cache: none}
  networks:
    - {name: net0, bridge: vmbr0, model: virtio, tag: 5}
  cloudInit:
    user: admin
    passwordFrom: env:PVECTL_TEST_UNSET
    sshKeys: [ssh-ed25519 AAAA]
    ipConfig: ip=dhcp
    nameserver: 192.0.2.1
    storage: local
  runStrategy: Manual
  startOnBoot: true
  tags: [web]
  raw: {bios: ovmf}
status: {}
`, `
apiVersion: pve.io/v1alpha1
kind: VirtualMachine
metadata: {name: web}
spec:
  targetNode: pve1
  clone: template-ubuntu
  fullClone: true
  cloudInit:
    storage: local
    sshKeysFrom: {file: gone.pub}
`},
	"lxc": {`
apiVersion: pve.io/v1alpha1
kind: LinuxContainer
metadata:
  name: web
  labels: {app: web}
  annotations: {note: x}
spec:
  targetNode: pve1
  vmid: 120
  unprivileged: true
  osTemplate:
    url: https://example.com/debian.tar.zst
    sha256: 0000000000000000000000000000000000000000000000000000000000000abc
    storage: local
  pool: lab
  description: text
  resources: {cores: 1, memory: 512, swap: 0}
  rootfs: {storage: local, size: 8G}
  mountPoints:
    - {name: mp0, storage: local, size: 32G, path: /data}
  networks:
    - {name: net0, interface: eth0, bridge: vmbr0, ip: 192.0.2.5/24, gw: 192.0.2.1, tag: 5, hwaddr: "BC:24:11:00:00:01"}
  nameserver: 192.0.2.1
  features: {nesting: true, keyctl: true, fuse: true, mknod: true}
  root:
    passwordFrom: env:PVECTL_TEST_UNSET
    sshKeys: [ssh-ed25519 AAAA]
  runStrategy: Manual
  startOnBoot: true
  tags: [web]
  raw: {arch: amd64}
`, `
apiVersion: pve.io/v1alpha1
kind: LinuxContainer
metadata: {name: web}
spec:
  targetNode: pve1
  unprivileged: true
  osTemplate: {volid: "local:vztmpl/debian.tar.zst"}
  root:
    sshKeysFrom: {file: gone.pub}
`},
}

const fullConfig = `
apiVersion: v1
kind: Config
users:
  - name: a
    user: {token: a@pam!x=y}
  - name: b
    user: {username: b@pam, password: x}
nodes:
  - name: a
    node: {server: "https://pve.example.com:8006", insecureSkipTLSVerify: true}
contexts:
  - name: a
    context: {user: a, node: a}
current-context: a
`

// mutation is a document with one value replaced.
type mutation struct {
	path string // of the replaced value, "" for the whole document
	form string
	doc  string
	line int // of the replaced value in doc
}

// isBlank is whether the mutation leaves a value out.
func (m mutation) isBlank() bool {
	return m.form == `""` || strings.HasSuffix(m.form, ": }") || !strings.Contains(m.form, ":") && strings.HasPrefix(m.form, "{")
}

// mutations replaces every value in doc, whole blocks included, by every
// form of a misplaced secret, and every mapping by one that has a key with
// no value, as an empty template variable leaves it.
func mutations(t *testing.T, doc string) []mutation {
	t.Helper()
	const placeholder = "PLACEHOLDER"
	var root yaml.Node
	if err := yaml.Unmarshal([]byte(doc), &root); err != nil {
		t.Fatal(err)
	}
	var out []mutation
	walkValues(root.Content[0], "", func(n *yaml.Node, path string) {
		was := *n
		*n = yaml.Node{Kind: yaml.ScalarNode, Value: placeholder}
		data, err := yaml.Marshal(&root)
		*n = was
		if err != nil {
			t.Fatal(err)
		}
		before, after, _ := strings.Cut(string(data), placeholder)
		forms := misplaced
		if n.Kind == yaml.MappingNode {
			for i := 0; i < len(n.Content); i += 2 {
				key := n.Content[i].Value
				forms = append(forms[:len(forms):len(forms)], "{"+key+": }", "{"+key+"}")
			}
		}
		for _, form := range forms {
			out = append(out, mutation{path: path, form: form, doc: before + form + after, line: strings.Count(before, "\n") + 1})
		}
	})
	return out
}

// walkValues calls visit with every value at and below n and its path,
// written as in pvectl's errors.
func walkValues(n *yaml.Node, path string, visit func(*yaml.Node, string)) {
	n.Style = 0 // one line per value, so that a line number is telling
	switch n.Kind {
	case yaml.MappingNode:
		for i := 0; i < len(n.Content); i += 2 {
			walkValues(n.Content[i+1], strings.TrimPrefix(path+"."+n.Content[i].Value, "."), visit)
		}
	case yaml.SequenceNode:
		for i, item := range n.Content {
			walkValues(item, fmt.Sprintf("%s[%d]", path, i), visit)
		}
	}
	visit(n, path)
}

var (
	rxLine = regexp.MustCompile(`line (\d+)`)
	// rxField matches the field an error is about.
	rxField = regexp.MustCompile(`(spec|metadata)\.\w|missing required field "`)
)

// checkRefusal looks for a mark in the output of a refused command, and
// for a line that is not the one of the mistake.
func checkRefusal(output string, m mutation, lineOffset int) (problems []string) {
	for _, mark := range marks {
		if strings.Contains(output, mark) {
			problems = append(problems, "quotes the value")
		}
	}
	for _, match := range rxLine.FindAllStringSubmatch(output, -1) {
		if line, _ := strconv.Atoi(match[1]); line != m.line+lineOffset {
			problems = append(problems, fmt.Sprintf("says line %s, want line %d", match[1], m.line+lineOffset))
		}
	}
	return problems
}

// reportOnce fails the test at the first example of each problem.
func reportOnce(t *testing.T) func(problem, form, output string) {
	seen := map[string]bool{}
	return func(problem, form, output string) {
		if !seen[problem] {
			t.Errorf("%s, for example with %s\n  %s", problem, form, output)
		}
		seen[problem] = true
	}
}

type mutationResult struct {
	refused  bool
	problems []struct{ what, output string }
}

// tryMutation gives a file at path, with m after the document first, to
// every command that reads manifests.
func tryMutation(m mutation, first, path string) (result mutationResult) {
	fail := func(what, output string) {
		result.problems = append(result.problems, struct{ what, output string }{what, output})
	}
	if err := os.WriteFile(path, []byte(first+"---\n"+m.doc), 0600); err != nil {
		fail("cannot write the manifest", err.Error())
		return result
	}
	for _, verb := range []string{"apply --dry-run=client", "diff", "delete"} {
		_, stderr, err := execute(append(strings.Fields(verb), "-f", path)...)
		if verb == "apply --dry-run=client" {
			if err == nil {
				break // a value that fits its field
			}
			result.refused = true
		}
		if err == nil {
			continue // what only a create needs
		}
		output := strings.ReplaceAll(stderr+err.Error(), path, "FILE")
		if strings.HasSuffix(output, "not found") || err.Error() == "" {
			continue // accepted by this verb; db is not in the cluster
		}
		problems := checkRefusal(output, m, strings.Count(first, "\n")+1)
		saysWhere := m.path != "" && strings.Contains(output, m.path)
		if m.isBlank() {
			// Like a line left out, it can make another field wrong.
			saysWhere = rxField.MatchString(output)
		}
		if !saysWhere && !rxLine.MatchString(output) {
			problems = append(problems, "does not say where")
		}
		for _, problem := range problems {
			fail(verb+": "+m.path+": "+problem, output)
		}
	}
	return result
}

// No check of a manifest quotes what the user wrote: it can be a secret in
// the wrong field. It says where the mistake is, by the path of the field or
// by its line. Every value of a manifest is replaced in turn, so that a
// new check is covered without a test of its own.
func TestManifestErrorsQuoteNoValue(t *testing.T) {
	for _, g := range guestTypes {
		for i, full := range fullManifests[g.arg] {
			t.Run(fmt.Sprintf("%s/%d", g.arg, i), func(t *testing.T) {
				e := newNodesEnv(t)
				mustRun(t, e, "apply", "--dry-run=client", "-f", writeDocs(t, full))
				first := creatableDoc(g, "db", "")
				all := mutations(t, full)
				results := make([]mutationResult, len(all))
				// Most of the time goes into reading YAML under the race
				// detector, so the manifests are shared out to goroutines.
				t.Setenv("PVECTL_CONFIG", e.configPath)
				dir := t.TempDir()
				var next atomic.Int64
				var workers sync.WaitGroup
				for w := range 8 {
					workers.Go(func() {
						path := filepath.Join(dir, fmt.Sprintf("guests%d.yaml", w))
						for i := next.Add(1) - 1; int(i) < len(all); i = next.Add(1) - 1 {
							results[i] = tryMutation(all[i], first, path)
						}
					})
				}
				workers.Wait()
				refused := 0
				report := reportOnce(t)
				for i, result := range results {
					if result.refused {
						refused++
					}
					for _, p := range result.problems {
						report(p.what, all[i].form, p.output)
					}
				}
				if refused < 100 {
					t.Errorf("%d manifests were refused, so this test hardly tests anything", refused)
				}
			})
		}
	}
}

// The same for the config file. An error names the entry that it is about,
// but not the others: a secret can stand where one of their names belongs.
func TestConfigErrorsQuoteNoValue(t *testing.T) {
	e := newNodesEnv(t)
	refused := 0
	report := reportOnce(t)
	for _, m := range append(mutations(t, fullConfig), mutation{doc: fullConfig}) {
		if err := os.WriteFile(e.configPath, []byte(m.doc), 0600); err != nil {
			t.Fatal(err)
		}
		_, stderr, err := e.run(t, "config", "current-context")
		if m.form == "" && err != nil {
			t.Fatalf("the config is refused without a mistake: %v", err)
		}
		if err == nil {
			continue
		}
		refused++
		for _, problem := range checkRefusal(stderr+err.Error(), m, 0) {
			report(m.path+": "+problem, m.form, err.Error())
		}
	}
	if refused < 100 {
		t.Errorf("%d configs were refused, so this test hardly tests anything", refused)
	}
}

// A field added to a spec or to the config must be added above too, or the
// tests would not try it.
func TestErrorValueTestsCoverEveryField(t *testing.T) {
	for _, tc := range []struct {
		name string
		docs []string
		root reflect.Type
		spec reflect.Type
	}{
		{"vm", fullManifests["vm"], reflect.TypeFor[runtime.Unstructured](), reflect.TypeFor[vm.Spec]()},
		{"lxc", fullManifests["lxc"], reflect.TypeFor[runtime.Unstructured](), reflect.TypeFor[lxc.Spec]()},
		{"config", []string{fullConfig}, reflect.TypeFor[config.Config](), nil},
	} {
		var covered []string
		rxIndex := regexp.MustCompile(`\[\d+\]`)
		for _, doc := range tc.docs {
			var root yaml.Node
			if err := yaml.Unmarshal([]byte(doc), &root); err != nil {
				t.Fatal(err)
			}
			walkValues(root.Content[0], "", func(_ *yaml.Node, path string) { covered = append(covered, rxIndex.ReplaceAllString(path, "[0]")) })
		}
		want := fieldPaths(tc.root, "")
		if tc.spec != nil {
			want = append(want, fieldPaths(tc.spec, "spec")...)
		}
		for _, path := range want {
			if path != "status" && !slices.Contains(covered, path) {
				t.Errorf("%s: no document has %s", tc.name, path)
			}
		}
	}
}

func fieldPaths(typ reflect.Type, path string) []string {
	switch typ.Kind() {
	case reflect.Pointer:
		return fieldPaths(typ.Elem(), path)
	case reflect.Slice:
		return fieldPaths(typ.Elem(), path+"[0]")
	case reflect.Struct:
		if typ == reflect.TypeFor[yaml.Node]() {
			return []string{path}
		}
		var paths []string
		for i := range typ.NumField() {
			field := typ.Field(i)
			name, options, _ := strings.Cut(field.Tag.Get("yaml"), ",")
			switch {
			case options == "inline":
				paths = append(paths, fieldPaths(field.Type, path)...)
			case field.IsExported() && name != "-":
				paths = append(paths, fieldPaths(field.Type, strings.TrimPrefix(path+"."+name, "."))...)
			}
		}
		return paths
	}
	return []string{path}
}

package runtime

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/cyokozai/pvectl/internal/config"
)

// stdin is swappable for tests of the "-f -" path.
var stdin io.Reader = os.Stdin

// manifestExtensions are the file extensions read from a directory argument.
var manifestExtensions = map[string]bool{".yaml": true, ".yml": true, ".json": true}

// Decode reads a (possibly multi-document) YAML or JSON stream and returns
// one Unstructured per non-empty document. source labels error messages
// and is suffixed with "[i]" when the stream holds multiple documents.
// Unknown keys are errors here as in the spec: a vmid written outside the
// spec would be ignored, and the name alone could mean another guest. So
// is a key that is null, at any depth: yaml.v3 skips its line in silence.
func Decode(r io.Reader, source string) ([]*Unstructured, error) {
	data, err := io.ReadAll(r)
	if err != nil {
		return nil, fmt.Errorf("%s: failed to read: %w", source, err)
	}
	// Decoding a yaml.Node cannot refuse unknown fields, so the documents
	// are read twice, in step.
	nodes := yaml.NewDecoder(bytes.NewReader(data))
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)

	var objs []*Unstructured
	for i := 0; ; i++ {
		var doc yaml.Node
		err := nodes.Decode(&doc)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("%s: failed to parse document %d: %w", source, i, config.WithoutValuesOf(data, err))
		}
		var obj *Unstructured
		err = refuseNullKeys(&doc)
		if err == nil {
			err = describe(dec.Decode(&obj), &doc, obj, "")
		}
		if err != nil {
			return nil, fmt.Errorf("%s: failed to decode document %d: %w", source, i, err)
		}
		if obj == nil {
			continue // empty, comments only, or null
		}
		objs = append(objs, obj)
	}

	for i, obj := range objs {
		obj.Source = source
		if len(objs) > 1 {
			obj.Source = fmt.Sprintf("%s[%d]", source, i)
		}
		if obj.Kind == "" {
			return nil, fmt.Errorf("%s: missing required field \"kind\"", obj.Source)
		}
		if obj.APIVersion == "" {
			return nil, fmt.Errorf("%s: missing required field \"apiVersion\"", obj.Source)
		}
	}
	return objs, nil
}

// describe turns the error of decoding n into a value like into, if there is
// one, into a *yaml.TypeError that quotes no value. See misfits for path.
func describe(err error, n *yaml.Node, into any, path string) error {
	if err == nil {
		return nil
	}
	problems := misfits(n, into, path)
	if len(problems) == 0 {
		problems = []string{"a value does not fit its field, or a YAML alias expands too far"}
	}
	return &yaml.TypeError{Errors: problems}
}

// refuseNullKeys returns a *yaml.TypeError, as the strict decoder does for
// an unknown field, with every mapping key below n that is null.
func refuseNullKeys(n *yaml.Node) error {
	var problems []string
	var walk func(*yaml.Node)
	walk = func(n *yaml.Node) {
		for i, child := range n.Content {
			if n.Kind == yaml.MappingNode && i%2 == 0 && child.ShortTag() == "!!null" {
				problems = append(problems, fmt.Sprintf("line %d: a key is null (empty, ~ or null), so its value would be ignored", child.Line))
			}
			walk(child)
		}
	}
	walk(n)
	if len(problems) > 0 {
		return &yaml.TypeError{Errors: problems}
	}
	return nil
}

// DecodeFiles decodes manifests from the given paths in order.
// "-" reads stdin; a directory reads its *.yaml/*.yml/*.json entries sorted
// by name (non-recursive, kubectl behavior).
func DecodeFiles(paths []string) ([]*Unstructured, error) {
	var objs []*Unstructured
	for _, path := range paths {
		switch path {
		case "-":
			decoded, err := Decode(stdin, "stdin")
			if err != nil {
				return nil, err
			}
			objs = append(objs, decoded...)
		default:
			info, err := os.Stat(path)
			if err != nil {
				return nil, fmt.Errorf("cannot read %q: %w", path, err)
			}
			if info.IsDir() {
				decoded, err := decodeDir(path)
				if err != nil {
					return nil, err
				}
				objs = append(objs, decoded...)
				continue
			}
			decoded, err := decodeFile(path)
			if err != nil {
				return nil, err
			}
			objs = append(objs, decoded...)
		}
	}
	return objs, nil
}

func decodeDir(dir string) ([]*Unstructured, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("cannot read directory %q: %w", dir, err)
	}
	var files []string
	for _, e := range entries {
		if e.IsDir() || !manifestExtensions[strings.ToLower(filepath.Ext(e.Name()))] {
			continue
		}
		files = append(files, filepath.Join(dir, e.Name()))
	}
	sort.Strings(files)

	var objs []*Unstructured
	for _, f := range files {
		decoded, err := decodeFile(f)
		if err != nil {
			return nil, err
		}
		objs = append(objs, decoded...)
	}
	return objs, nil
}

func decodeFile(path string) ([]*Unstructured, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("cannot read %q: %w", path, err)
	}
	defer f.Close() //nolint:errcheck // read-only file
	objs, err := Decode(f, path)
	if err != nil {
		return nil, err
	}
	for _, obj := range objs {
		obj.Dir = filepath.Dir(path)
	}
	return objs, nil
}

package runtime

import (
	"fmt"
	"strings"
	"testing"
)

type testSpec struct {
	Name  string            `yaml:"name"`
	Count *int              `yaml:"count"`
	Items []testItem        `yaml:"items"`
	Raw   map[string]string `yaml:"raw"`
}

type testItem struct {
	Name string `yaml:"name"`
	On   bool   `yaml:"on"`
}

// The error lists every mistake with its line in the file, and nothing that
// yaml.v3 lets pass.
func TestDecodeSpecSaysWhatDoesNotFit(t *testing.T) {
	const head = "apiVersion: v1\nkind: Test\nspec:\n" // the spec starts at line 4
	for name, tc := range map[string]struct {
		spec string
		want []string // nil if the spec is fine
	}{
		"fine":          {"  count: 2\n  items: [{on: true}]\n", nil},
		"null values":   {"  name:\n  count: ~\n  items: [~]\n", nil},
		"several":       {"  count: x\n  items:\n    - on: 5\n    - {name: a, no: 1}\n", []string{"line 4: spec.count must be a whole number, like 2", "line 6: spec.items[0].on must be true or false", `line 7: unknown field "no" in spec.items[1]`}},
		"repeated key":  {"  count: 1\n  name: a\n  count: 2\n", []string{"line 6: a key is written twice in spec (first at line 4)"}},
		"key is a list": {"  raw: {[a]: b}\n", []string{"line 4: a key in spec.raw must be a single text value"}},
		"odd map key":   {"  raw: {'a:b': [x]}\n", []string{"line 4: an entry of spec.raw must be a single text value"}},
		"empty in flow style": {"  items: [{name: , on: }, {on}]\n", []string{
			"line 4: spec.items[0].on has no value; it must be true or false",
			"line 4: spec.items[1].on has no value; it must be true or false"}},
		"empty, by an alias": {"  items: [{name: &none , on: *none}]\n", []string{"line 4: spec.items[0].on has no value; it must be true or false"}},
		"empty text":         {"  count: ''\n  items: ''\n", []string{"line 4: spec.count has no value; it must be a whole number, like 2", `line 5: spec.items has no value; it must be a list, with a line "- ..." for each item`}},
		"tagged null":        {"  items: [{on: !!null , no: 1}]\n", []string{`line 4: unknown field "no" in spec.items[0]`}},
		"quoted":             {"  count: \"2\"\n  items: [{on: 'true'}]\n", []string{"line 4: spec.count must be a whole number, like 2, without quotes", "line 5: spec.items[0].on must be true or false, without quotes"}},
		"too large":          {"  count: 9223372036854775808\n", []string{"line 4: spec.count must be a whole number, like 2; this one is out of range"}},
		"digits as text":     {"  count: !!str 5\n", []string{"line 4: spec.count must be a whole number, like 2"}},
		"tag":                {"  name: !!int abc\n", []string{"line 4: spec.name must be a single text value"}},

		"merge":              {"  items:\n    - &a {name: x}\n    - {<<: *a, on: true}\n", nil},
		"overridden merge":   {"  items: [{<<: {on: 5}, on: true}]\n", nil},
		"mistake in a merge": {"  items: [{<<: [{name: x}, {on: 5}]}]\n", []string{"line 4: spec.items[0].on must be true or false"}},
		"merge of text":      {"  <<: abc\n", []string{"line 4: the merge key (<<) in spec must be given a mapping, or a list of mappings"}},

		// A count of the wrong type makes yaml.v3 fail, so that the maps are checked.
		"overridden in a map":          {"  raw: {<<: {foo: [bad]}, foo: good}\n  count: x\n", []string{"line 5: spec.count must be a whole number, like 2"}},
		"overridden by an earlier map": {"  raw: {<<: [{foo: good}, {foo: [bad]}]}\n  count: x\n", []string{"line 5: spec.count must be a whole number, like 2"}},
		"overridden in a nested merge": {"  raw: {<<: [{<<: {foo: [bad]}, foo: good}, {foo: [bad]}]}\n  count: x\n", []string{"line 5: spec.count must be a whole number, like 2"}},
		"overrides a later map":        {"  raw: {<<: [{foo: [bad]}, {foo: good}]}\n", []string{"line 4: spec.raw.foo must be a single text value"}},
		"mistake in a merged map":      {"  raw: {<<: {foo: [bad]}, bar: good}\n", []string{"line 4: spec.raw.foo must be a single text value"}},
		"number key does not override": {"  raw: {<<: {1: [bad]}, 1: good}\n", []string{"line 4: spec.raw.1 must be a single text value"}},

		"repeated key in a merged map":     {"  raw:\n    <<:\n      foo: x\n      foo: [bad]\n", []string{"line 7: a key is written twice in spec.raw (first at line 6)"}},
		"repeated key in a list of merges": {"  raw:\n    <<:\n      - {bar: [bad]}\n      - foo: x\n        foo: y\n", []string{"line 6: spec.raw.bar must be a single text value", "line 8: a key is written twice in spec.raw (first at line 7)"}},
		"repeated key in a nested merge":   {"  raw:\n    <<:\n      <<:\n        foo: x\n        foo: y\n", []string{"line 8: a key is written twice in spec.raw (first at line 7)"}},
		"repeated field in a merge":        {"  items:\n    - <<:\n        on: true\n        on: 5\n", []string{"line 7: a key is written twice in spec.items[0] (first at line 6)"}},

		"merge of itself": {"  raw: &r {<<: *r}\n", []string{"a value does not fit its field, or a YAML alias expands too far"}},
	} {
		t.Run(name, func(t *testing.T) {
			objs, err := Decode(strings.NewReader(head+tc.spec), "f.yaml")
			if err != nil {
				t.Fatal(err)
			}
			err = objs[0].DecodeSpec(&testSpec{})
			if tc.want == nil {
				if err != nil {
					t.Errorf("DecodeSpec() error = %v, want none", err)
				}
				return
			}
			want := "f.yaml: invalid spec for Test: "
			if len(tc.want) > 1 {
				want += fmt.Sprintf("%d mistakes:\n  ", len(tc.want))
			}
			want += strings.Join(tc.want, "\n  ")
			if err == nil || err.Error() != want {
				t.Errorf("DecodeSpec() error = %v\nwant %s", err, want)
			}
		})
	}
}

// yaml.v3 does not say where an alias without an anchor is.
func TestDecodeAliasWithoutAnAnchor(t *testing.T) {
	const head = "apiVersion: v1\nkind: Test\n"
	for name, tc := range map[string]struct{ doc, want string }{
		"one line":     {head + "metadata: {name: *hunter2}\n", "failed to parse document 0: line 3: a value that starts with *"},
		"CR line ends": {strings.ReplaceAll(head+"\nmetadata: {name: *hunter2}\n", "\n", "\r"), "failed to parse document 0: line 4: a value that starts with *"},
		"CRLF":         {strings.ReplaceAll(head+"\nmetadata: {name: *hunter2}\n", "\n", "\r\n"), "failed to parse document 0: line 4: a value that starts with *"},
		"which of two": {head + "# not *hunter2\nmetadata: {name: *hunter2}\n", "failed to parse document 0: a value that starts with *"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := Decode(strings.NewReader(tc.doc), "f.yaml")
			if err == nil || !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), "hunter2") {
				t.Errorf("Decode() error = %v, want %s", err, tc.want)
			}
		})
	}
}

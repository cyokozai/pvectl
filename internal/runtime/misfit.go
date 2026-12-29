package runtime

import (
	"fmt"
	"reflect"
	"regexp"
	"strings"

	"gopkg.in/yaml.v3"
)

// MisfitError says why a document is not a manifest. It quotes no value.
type MisfitError struct{ Problems []string }

func (e *MisfitError) Error() string {
	if len(e.Problems) == 1 {
		return e.Problems[0]
	}
	return fmt.Sprintf("%d mistakes:\n  %s", len(e.Problems), strings.Join(e.Problems, "\n  "))
}

// misfits says where the YAML n does not fit the type of into, by the line
// of the file and the path of the field, and what belongs there. yaml.v3
// finds the same mistakes, but its messages quote values and name no field.
// path is where n is in the document, "" for the document itself.
func misfits(n *yaml.Node, into any, path string) []string {
	if n.Kind == yaml.DocumentNode {
		n = n.Content[0]
	}
	c := &misfitChecker{}
	c.check(n, reflect.TypeOf(into), path)
	return c.found
}

// maxChecks ends the check of a document whose aliases expand without end.
const maxChecks = 10_000

var (
	rxFieldName = regexp.MustCompile(`^[A-Za-z0-9_.-]+$`)
	rxDigits    = regexp.MustCompile(`^[-+]?[0-9_]+$`)
)

type misfitChecker struct {
	found  []string
	checks int
}

func (c *misfitChecker) report(line int, format string, args ...any) {
	c.found = append(c.found, fmt.Sprintf("line %d: %s", line, fmt.Sprintf(format, args...)))
}

// reportUnknown gives the name of the field only if it looks like one: in
// {passwordFrom:x}, written without a space, the key holds the value.
func (c *misfitChecker) reportUnknown(line int, name, path string) {
	in := ""
	if path != "" {
		in = " in " + path
	}
	if rxFieldName.MatchString(name) {
		c.report(line, "unknown field %q%s", name, in)
	} else {
		c.report(line, "unknown field%s (its name is not shown, as it may hold a value; is a space missing after a colon?)", in)
	}
}

func (c *misfitChecker) check(n *yaml.Node, t reflect.Type, path string) {
	if c.checks++; c.checks > maxChecks {
		return
	}
	line := n.Line // of an alias, not of its anchor
	n = target(n)
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	switch {
	case t == reflect.TypeFor[yaml.Node](), n.ShortTag() == "!!null":
	case n.Kind == yaml.MappingNode && c.repeatsKey(n, path):
	case n.Kind == yaml.MappingNode && t.Kind() == reflect.Struct:
		c.checkFields(n, t, path, map[string]bool{})
	case n.Kind == yaml.MappingNode && t.Kind() == reflect.Map:
		c.checkEntries(n, t, path, nil)
	case n.Kind == yaml.SequenceNode && t.Kind() == reflect.Slice:
		for i, item := range n.Content {
			c.check(item, t.Elem(), fmt.Sprintf("%s[%d]", path, i))
		}
	default:
		if n.Decode(reflect.New(t).Interface()) != nil {
			c.report(line, "%s", mistake(n, t, orDocument(path)))
		}
	}
}

func (c *misfitChecker) repeatsKey(n *yaml.Node, path string) bool {
	before := len(c.found)
	first := map[string]int{}
	for i := 0; i < len(n.Content); i += 2 {
		key := n.Content[i]
		if key.Kind != yaml.ScalarNode {
			continue
		}
		if line, repeated := first[key.Value]; repeated {
			c.report(key.Line, "a key is written twice in %s (first at line %d)", orDocument(path), line)
			continue
		}
		first[key.Value] = key.Line
	}
	return len(c.found) > before
}

// checkFields checks the mapping n against the struct t. Fields in done are
// set already, and win over those that a merge key (<<) brings in.
func (c *misfitChecker) checkFields(n *yaml.Node, t reflect.Type, path string, done map[string]bool) {
	fields := structFields(t)
	c.eachEntry(n, path, func(key *yaml.Node, value *yaml.Node) {
		name := target(key).Value
		if done[name] {
			return
		}
		done[name] = true
		for _, f := range fields {
			if f.name == name {
				c.check(value, f.typ, joinPath(path, name))
				return
			}
		}
		c.reportUnknown(key.Line, name, path)
	}, func(merged *yaml.Node) {
		c.checkFields(merged, t, path, done)
	})
}

// checkEntries checks the mapping n against the map t. If a merge key (<<)
// brings n in, done has the keys that are set already, and they win.
func (c *misfitChecker) checkEntries(n *yaml.Node, t reflect.Type, path string, done map[string]bool) {
	set := done
	if set == nil {
		set = map[string]bool{}
	}
	c.eachEntry(n, path, func(key *yaml.Node, value *yaml.Node) {
		name := target(key).Value
		if done[name] {
			return
		}
		// In yaml.v3 a key like 1, outside a merge, does not win over a merged 1.
		if done != nil || target(key).ShortTag() == "!!str" {
			set[name] = true
		}
		c.check(value, t.Elem(), joinPath(path, name))
	}, func(merged *yaml.Node) {
		c.checkEntries(merged, t, path, set)
	})
}

// eachEntry calls entry with every key and value of the mapping n, then
// merge with the mappings that its merge key brings in.
func (c *misfitChecker) eachEntry(n *yaml.Node, path string, entry func(key, value *yaml.Node), merge func(*yaml.Node)) {
	if c.checks++; c.checks > maxChecks {
		return
	}
	var merged *yaml.Node
	for i := 0; i < len(n.Content); i += 2 {
		key, value := n.Content[i], n.Content[i+1]
		switch {
		case key.ShortTag() == "!!merge":
			merged = value
		case target(key).Kind != yaml.ScalarNode:
			c.report(key.Line, "a key in %s must be a single text value", orDocument(path))
		default:
			entry(key, value)
		}
	}
	if merged == nil {
		return
	}
	sources := []*yaml.Node{merged}
	if merged.Kind == yaml.SequenceNode {
		sources = merged.Content
	}
	for _, source := range sources {
		if target(source).Kind != yaml.MappingNode {
			c.report(source.Line, "the merge key (<<) in %s must be given a mapping, or a list of mappings", orDocument(path))
			continue
		}
		if !c.repeatsKey(target(source), path) {
			merge(target(source))
		}
	}
}

// target is the node that n stands for: its anchor's, if it is an alias.
func target(n *yaml.Node) *yaml.Node {
	if n.Kind == yaml.AliasNode {
		return n.Alias
	}
	return n
}

type structField struct {
	name string
	typ  reflect.Type
}

// structFields lists the fields yaml.v3 fills in, inline ones included.
func structFields(t reflect.Type) []structField {
	var fields []structField
	for i := range t.NumField() {
		f := t.Field(i)
		name, options, _ := strings.Cut(f.Tag.Get("yaml"), ",")
		switch {
		case options == "inline":
			fields = append(fields, structFields(f.Type)...)
		case f.IsExported() && name != "-":
			fields = append(fields, structField{name, f.Type})
		}
	}
	return fields
}

// mistake says how n, the value of the field name, does not fit t.
func mistake(n *yaml.Node, t reflect.Type, name string) string {
	isText := n.ShortTag() == "!!str"
	isQuoted := n.Style&(yaml.SingleQuotedStyle|yaml.DoubleQuotedStyle) != 0
	takesPlain := t.Kind() == reflect.Int || t.Kind() == reflect.Bool
	switch {
	case isText && n.Value == "":
		return fmt.Sprintf("%s has no value; it must be %s", name, form(t))
	case isText && isQuoted && takesPlain:
		return fmt.Sprintf("%s must be %s, without quotes", name, form(t))
	case !isText && t.Kind() == reflect.Int && rxDigits.MatchString(n.Value):
		return fmt.Sprintf("%s must be %s; this one is out of range", name, form(t))
	}
	return fmt.Sprintf("%s must be %s", name, form(t))
}

// form describes the values that fit t.
func form(t reflect.Type) string {
	switch t.Kind() {
	case reflect.Bool:
		return "true or false"
	case reflect.Int:
		return "a whole number, like 2"
	case reflect.Slice:
		return `a list, with a line "- ..." for each item`
	case reflect.Map:
		return `a mapping, with a line "key: value" for each entry`
	case reflect.Struct:
		var names []string
		for _, f := range structFields(t) {
			names = append(names, f.name)
		}
		return "a mapping with the fields " + strings.Join(names, ", ")
	default:
		return "a single text value"
	}
}

func orDocument(path string) string {
	if path == "" {
		return "the document"
	}
	return path
}

// joinPath adds a key to a path, unless the key may hold a value.
func joinPath(path, key string) string {
	if !rxFieldName.MatchString(key) {
		return "an entry of " + orDocument(path)
	}
	return strings.TrimPrefix(path+"."+key, ".")
}

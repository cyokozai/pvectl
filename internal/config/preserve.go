package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
	"unicode/utf8"

	"gopkg.in/yaml.v3"
)

// knownKeys is the shape of Config, as nested key sets. Save rewrites
// these keys from the struct; every other key is the person's own and
// is left where it stands (#93).
var knownKeys = keySet{
	"apiVersion": nil,
	"kind":       nil,
	"users": keySet{
		"name": nil,
		"user": keySet{"token": nil, "username": nil, "password": nil},
	},
	"nodes": keySet{
		"name": nil,
		"node": keySet{
			"server":                nil,
			"insecureSkipTLSVerify": nil,
		},
	},
	"contexts": keySet{
		"name":    nil,
		"context": keySet{"user": nil, "node": nil},
	},
	"current-context": nil,
}

// keySet maps a key to the keys allowed beneath it (nil: a scalar).
// A sequence takes the key set of its items.
type keySet map[string]keySet

// errDocumentEnd is returned when a save could lose text that follows
// the first document.
var errDocumentEnd = errors.New("it is not clear where its first YAML document ends, so the text after it could be lost; " +
	"move everything after the pvectl settings to another file and try again")

// render serializes cfg into the file whose content is old. Documents
// after the first keep their exact bytes. It fails rather than return a
// file that does not read back as cfg or whose later documents differ.
func render(cfg *Config, old []byte) ([]byte, error) {
	first, rest, err := splitFirst(old)
	if err != nil {
		return nil, err
	}
	data, err := merge(cfg, first)
	if err != nil {
		return nil, err
	}
	data = append(data, rest...)
	if _, savedRest, err := splitFirst(data); err != nil || !bytes.Equal(savedRest, rest) {
		return nil, errDocumentEnd
	}
	saved, err := parse(data)
	if err != nil {
		return nil, fmt.Errorf("the result would not be readable: %w", err)
	}
	if where := difference(cfg, saved); where != "" {
		return nil, fmt.Errorf("%s would not read back as saved; "+
			"if it uses a YAML merge key (<<) or a duplicate name, "+
			"write its values out by hand and try again", where)
	}
	return data, nil
}

// splitFirst cuts data where its first document ends: rest starts at the
// --- line of the second document, or at the ... line before it. A file
// whose first document holds no settings is not cut; merge handles it.
//
// yaml.v3 does not tell where a document ends, so the cut is found by
// its marker rule and then checked with its decoder: first must hold
// one document, the same one as data, and nothing else.
func splitFirst(data []byte) (first, rest []byte, err error) {
	whole, _, err := decodeFirst(data)
	if err != nil || len(whole.Content) == 0 || whole.Content[0].Kind != yaml.MappingNode {
		return data, nil, nil
	}
	cut := firstDocumentEnd(data)
	first, rest = data[:cut:cut], data[cut:]
	doc, alone, err := decodeFirst(first)
	if err != nil || !alone || outline(doc) != outline(whole) {
		return nil, nil, errDocumentEnd
	}
	return first, rest, nil
}

// decodeFirst returns the first document of data and whether data holds
// nothing after it.
func decodeFirst(data []byte) (doc *yaml.Node, alone bool, err error) {
	doc = &yaml.Node{}
	dec := yaml.NewDecoder(bytes.NewReader(data))
	if err := dec.Decode(doc); err != nil {
		return doc, false, err
	}
	return doc, errors.Is(dec.Decode(&yaml.Node{}), io.EOF), nil
}

// outline lists what a document says and where, without its comments:
// one before a --- line belongs to either side of it.
func outline(doc *yaml.Node) string {
	var b strings.Builder
	walk(doc, func(n *yaml.Node) {
		fmt.Fprintf(&b, "%d:%d %d %q %q %q %d\n", n.Line, n.Column, n.Kind, n.Tag, n.Anchor, n.Value, len(n.Content))
	})
	return b.String()
}

// firstDocumentEnd returns the offset of the marker line that ends the
// first document when another one follows, or len(data). In valid YAML
// a line that starts with --- or ... and a blank is always a marker:
// inside a quoted string or a flow collection it is a syntax error, and
// a block scalar is indented.
func firstDocumentEnd(data []byte) int {
	started, end := false, -1
	pos := 0
	if bytes.HasPrefix(data, []byte("\uFEFF")) {
		pos = len("\uFEFF")
	}
	for pos < len(data) {
		line := data[pos:]
		next := len(data)
		if i := bytes.IndexFunc(line, isBreak); i >= 0 {
			_, size := utf8.DecodeRune(line[i:])
			line, next = line[:i], pos+i+size
		}
		switch text := bytes.TrimLeft(line, " \t"); {
		case isMarker(line, "---"):
			if end >= 0 {
				return end
			}
			if started {
				return pos
			}
			started = true
		case isMarker(line, "..."):
			if started && end < 0 {
				end = pos
			}
		case len(text) > 0 && text[0] != '#' && line[0] != '%':
			started = true
		}
		pos = next
	}
	return len(data)
}

func isMarker(line []byte, marker string) bool {
	after, ok := bytes.CutPrefix(line, []byte(marker))
	return ok && (len(after) == 0 || after[0] == ' ' || after[0] == '\t')
}

// merge writes cfg into old. When old is an existing config document,
// its comments, unknown keys, key order and indentation width survive;
// when it holds only comments, cfg goes below them. It fails when old
// is neither, or when an alias in old would change what it stands for.
func merge(cfg *Config, old []byte) ([]byte, error) {
	var fresh yaml.Node
	if err := fresh.Encode(cfg); err != nil {
		return nil, err
	}
	if onlyComments(old) {
		// yaml.v3 parses such a file as nothing at all; keep the text
		// as written above the new config.
		data, err := yaml.Marshal(cfg)
		if err != nil || len(bytes.TrimSpace(old)) == 0 {
			return data, err
		}
		head := bytes.TrimRight(old, "\n")
		return append(append(head, '\n'), data...), nil
	}
	if _, err := parse(old); err != nil {
		return nil, fmt.Errorf("the existing file cannot be read, fix it by hand and try again: %w", err)
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(old, &doc); err != nil {
		return nil, err
	}
	if len(doc.Content) == 0 || doc.Content[0].Kind != yaml.MappingNode {
		return nil, errors.New("the existing file is not empty, but its first YAML document holds no settings; " +
			"remove the extra --- lines and any other text that is not a comment, and try again")
	}
	targets := map[*yaml.Node]string{}
	walk(&doc, func(n *yaml.Node) {
		if n.Kind == yaml.AliasNode {
			targets[n] = text(n.Alias)
		}
		if n.Tag == "!!merge" {
			n.Tag = "" // or yaml.v3 writes "!!merge <<:"
		}
	})
	mergeMapping(doc.Content[0], &fresh, knownKeys)
	if err := checkAliases(&doc, targets); err != nil {
		return nil, err
	}

	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(detectIndent(old))
	if err := enc.Encode(&doc); err != nil {
		return nil, fmt.Errorf("failed to serialize config: %w", err)
	}
	if err := enc.Close(); err != nil {
		return nil, fmt.Errorf("failed to serialize config: %w", err)
	}
	return buf.Bytes(), nil
}

// parse reads a config document. The file holds credentials, so its
// errors never quote it.
func parse(data []byte) (*Config, error) {
	var cfg Config
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return nil, WithoutValuesOf(data, err)
	}
	return &cfg, nil
}

// rxFixedText matches the messages of yaml.v3 that quote nothing: what its
// parser finds wrong with the syntax or the encoding, by line if it is not
// the first one, and two about values. The rest may quote a value, a key or
// an anchor name.
var rxFixedText = regexp.MustCompile(`^yaml: (line \d+: |` +
	`did not find |could not find |found |mapping (keys|values) are not allowed |block sequence entries are not allowed |` +
	`exceeded max depth of |control characters are not allowed$|(un)?expected low surrogate area$|incomplete UTF-|` +
	`invalid ((leading|trailing) UTF-8 octet|length of a UTF-8 sequence|character sequence|Unicode character)$|` +
	`!!binary value contains invalid base64 data$|map merge requires map or sequence of maps as the value$)`)

// WithoutValues describes a yaml.v3 error by its kind and line, or by the
// library's own message if that is a fixed text.
func WithoutValues(err error) error {
	var typeErr *yaml.TypeError
	if errors.As(err, &typeErr) {
		var problems []string
		for _, e := range typeErr.Errors {
			problem := "a value has the wrong type"
			detail := e
			if _, rest, found := strings.Cut(e, ": "); found && strings.HasPrefix(e, "line ") {
				detail = rest
			}
			if strings.HasPrefix(detail, "mapping key ") {
				problem = "a key is written twice"
			}
			var line int
			if _, scanErr := fmt.Sscanf(e, "line %d:", &line); scanErr == nil {
				problem = fmt.Sprintf("line %d: %s", line, problem)
			}
			problems = append(problems, problem)
		}
		return errors.New(strings.Join(problems, "; "))
	}
	switch msg := err.Error(); {
	case rxFixedText.MatchString(msg):
		return errors.New(msg)
	case strings.HasPrefix(msg, "yaml: unknown anchor "):
		return errors.New("a value that starts with * is read as a YAML alias, and its anchor is not defined; " +
			"if it is plain text, put it in quotes")
	}
	return errors.New("the file is not valid YAML, or a value does not fit its YAML tag (!!...)")
}

var (
	rxUnknownAnchor = regexp.MustCompile(`^yaml: unknown anchor '(.+)' referenced$`)
	// rxLineEnd matches the line breaks that yaml.v3 counts, see isBreak.
	rxLineEnd = regexp.MustCompile("\r\n|[\n\r\u0085\u2028\u2029]")
)

// WithoutValuesOf is WithoutValues for an error about data. It also finds
// the line of an alias that has no anchor, which yaml.v3 does not give.
func WithoutValuesOf(data []byte, err error) error {
	safe := WithoutValues(err)
	m := rxUnknownAnchor.FindStringSubmatch(err.Error())
	if m == nil {
		return safe
	}
	line := 0
	for i, text := range rxLineEnd.Split(string(data), -1) {
		if !strings.Contains(text, "*"+m[1]) {
			continue
		}
		if line != 0 {
			return safe // on several lines, and only one is the alias
		}
		line = i + 1
	}
	if line == 0 {
		return safe
	}
	return fmt.Errorf("line %d: %w", line, safe)
}

// difference names the first place where got does not say what want
// says, or returns "". The order of entries does not matter.
func difference(want, got *Config) string {
	switch {
	case got.APIVersion != want.APIVersion:
		return "apiVersion"
	case got.Kind != want.Kind:
		return "kind"
	case got.CurrentContext != want.CurrentContext:
		return "current-context"
	}
	for _, u := range want.Users {
		if g := got.GetUser(u.Name); g == nil || *g != u {
			return fmt.Sprintf("user %q", u.Name)
		}
	}
	for _, n := range want.Nodes {
		if g := got.GetNode(n.Name); g == nil || *g != n {
			return fmt.Sprintf("node %q", n.Name)
		}
	}
	for _, c := range want.Contexts {
		if g := got.GetContext(c.Name); g == nil || *g != c {
			return fmt.Sprintf("context %q", c.Name)
		}
	}
	switch {
	case len(got.Users) != len(want.Users):
		return "users"
	case len(got.Nodes) != len(want.Nodes):
		return "nodes"
	case len(got.Contexts) != len(want.Contexts):
		return "contexts"
	}
	return ""
}

// checkAliases reports an alias whose anchor the merge removed or
// changed. targets holds what each alias stood for before.
func checkAliases(doc *yaml.Node, targets map[*yaml.Node]string) error {
	present := map[*yaml.Node]bool{}
	walk(doc, func(n *yaml.Node) { present[n] = true })
	var err error
	walk(doc, func(n *yaml.Node) {
		if err == nil && n.Kind == yaml.AliasNode && (!present[n.Alias] || text(n.Alias) != targets[n]) {
			err = fmt.Errorf("line %d uses a YAML alias (*name), whose value this save would change or remove; "+
				"replace the alias with the value itself and try again", n.Line)
		}
	})
	return err
}

// walk visits every node written in the document. It does not follow
// aliases.
func walk(n *yaml.Node, visit func(*yaml.Node)) {
	visit(n)
	for _, c := range n.Content {
		walk(c, visit)
	}
}

func text(n *yaml.Node) string {
	data, _ := yaml.Marshal(n)
	return string(data)
}

// mergeMapping writes the known keys of src into dst. Keys present in
// both are merged in place, new keys are appended unless a merge key
// (<<) already supplies the same value, and known keys src no longer has
// are removed. Unknown keys of dst are not touched.
func mergeMapping(dst, src *yaml.Node, known keySet) {
	for i := 0; i+1 < len(src.Content); i += 2 {
		key, value := src.Content[i], src.Content[i+1]
		sub := known[key.Value]
		if j := findKey(dst, key.Value); j >= 0 {
			dst.Content[j+1] = mergeValue(dst.Content[j+1], value, sub)
		} else if inherited := lookup(dst, key.Value); inherited == nil || !says(inherited, value, sub) {
			dst.Content = append(dst.Content, key, value)
		}
	}
	for j := 0; j+1 < len(dst.Content); {
		key := dst.Content[j].Value
		_, isKnown := known[key]
		if isKnown && findKey(src, key) < 0 && !isZeroScalar(dst.Content[j+1]) {
			dst.Content = append(dst.Content[:j], dst.Content[j+2:]...)
			continue
		}
		j += 2
	}
}

// mergeValue returns the node to keep for one known key.
func mergeValue(dst, src *yaml.Node, known keySet) *yaml.Node {
	if dst.Kind == yaml.AliasNode && says(dst.Alias, src, known) {
		return dst
	}
	if dst.Kind != src.Kind {
		keepComments(src, dst)
		return src
	}
	switch dst.Kind {
	case yaml.ScalarNode:
		if says(dst, src, nil) {
			return dst
		}
		dst.Value, dst.Tag = src.Value, src.Tag
		if dst.Style&(yaml.DoubleQuotedStyle|yaml.SingleQuotedStyle) == 0 || src.Tag != "!!str" {
			dst.Style = src.Style
		}
		return dst
	case yaml.MappingNode:
		mergeMapping(dst, src, known)
		return dst
	case yaml.SequenceNode:
		if _, named := known["name"]; named {
			mergeNamed(dst, src, known)
			return dst
		}
	}
	keepComments(src, dst)
	return src
}

// mergeNamed merges a list of named entries (users, nodes, contexts)
// by name: entries kept stay where they are, removed ones go, and new
// ones are appended in the order of src.
func mergeNamed(dst, src *yaml.Node, known keySet) {
	fresh := map[string]*yaml.Node{}
	for _, item := range src.Content {
		fresh[entryName(item)] = item
	}
	var out []*yaml.Node
	seen := map[string]bool{}
	for _, item := range dst.Content {
		name := entryName(item)
		s, ok := fresh[name]
		if !ok || seen[name] {
			continue
		}
		seen[name] = true
		out = append(out, mergeValue(item, s, known))
	}
	for _, item := range src.Content {
		if name := entryName(item); !seen[name] {
			seen[name] = true
			out = append(out, item)
		}
	}
	dst.Content = out
	if len(out) > 0 {
		// An empty list was written as []; entries need block style.
		dst.Style &^= yaml.FlowStyle
	}
}

func entryName(item *yaml.Node) string {
	if name := lookup(item, "name"); name != nil {
		return name.Value
	}
	return ""
}

// lookup returns the value a key has when the mapping is read, following
// aliases and merge keys (<<), or nil.
func lookup(m *yaml.Node, key string) *yaml.Node {
	m = resolve(m)
	if j := findKey(m, key); j >= 0 {
		return resolve(m.Content[j+1])
	}
	j := findKey(m, "<<")
	if j < 0 {
		return nil
	}
	merged := resolve(m.Content[j+1])
	if merged.Kind != yaml.SequenceNode {
		return lookup(merged, key)
	}
	for _, item := range merged.Content {
		if value := lookup(item, key); value != nil {
			return value
		}
	}
	return nil
}

func resolve(n *yaml.Node) *yaml.Node {
	if n.Kind == yaml.AliasNode {
		return n.Alias
	}
	return n
}

// says reports whether dst already reads as src for the known keys.
func says(dst, src *yaml.Node, known keySet) bool {
	if dst.Kind != src.Kind {
		return false
	}
	switch dst.Kind {
	case yaml.ScalarNode:
		return dst.Value == src.Value && dst.ShortTag() == src.ShortTag()
	case yaml.MappingNode:
		for key, sub := range known {
			d, s := lookup(dst, key), lookup(src, key)
			if d == nil || s == nil {
				if (d != nil && !isZeroScalar(d)) || (s != nil && !isZeroScalar(s)) {
					return false
				}
			} else if !says(d, s, sub) {
				return false
			}
		}
		return true
	}
	return false
}

func findKey(m *yaml.Node, key string) int {
	if m.Kind != yaml.MappingNode {
		return -1
	}
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return i
		}
	}
	return -1
}

// isZeroScalar reports whether a value says what leaving the key out
// says, such as insecureSkipTLSVerify: false. Such a key is kept as
// written.
func isZeroScalar(n *yaml.Node) bool {
	if n.Kind != yaml.ScalarNode {
		return false
	}
	switch n.ShortTag() {
	case "!!null":
		return true
	case "!!bool":
		return strings.EqualFold(n.Value, "false")
	case "!!str":
		return n.Value == ""
	}
	return false
}

// onlyComments reports whether data holds nothing but blank lines,
// comments and at most one document marker: a config written below them
// is then in the first document, the one pvectl reads.
func onlyComments(data []byte) bool {
	markers := 0
	for _, line := range splitLines(data) {
		line = strings.TrimSpace(line)
		if line == "---" {
			markers++
		} else if line != "" && !strings.HasPrefix(line, "#") {
			return false
		}
	}
	return markers <= 1
}

// splitLines splits data at every line break yaml.v3 knows, blank lines
// left out.
func splitLines(data []byte) []string {
	return strings.FieldsFunc(string(data), isBreak)
}

func isBreak(r rune) bool {
	return strings.ContainsRune("\n\r\u0085\u2028\u2029", r)
}

func keepComments(to, from *yaml.Node) {
	to.HeadComment, to.LineComment, to.FootComment = from.HeadComment, from.LineComment, from.FootComment
}

// detectIndent guesses the indentation width of a YAML file: the
// smallest indentation of a content line. yaml.v3 cannot write a
// sequence flush with its parent key, so such a file comes back with
// its sequences indented.
func detectIndent(data []byte) int {
	indent := 0
	for _, line := range splitLines(data) {
		trimmed := strings.TrimLeft(line, " ")
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		if n := len(line) - len(trimmed); n > 0 && (indent == 0 || n < indent) {
			indent = n
		}
	}
	if indent < 2 || indent > 8 {
		return 4 // yaml.v3's own default
	}
	return indent
}

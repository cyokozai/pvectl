package config

import (
	"bufio"
	"bytes"
	"fmt"
	"strings"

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
			"certificateAuthority":  nil,
			"tlsServerName":         nil,
			"pinnedSHA256":          nil,
			"headers":               keySet{"name": nil, "value": nil, "valueFrom": nil},
		},
	},
	"contexts": keySet{
		"name":    nil,
		"context": keySet{"user": nil, "node": nil},
	},
	"current-context": nil,
}

// keySet maps a key to the keys allowed beneath it (nil: a scalar).
// A sequence takes the key set of its items. The key anyKey stands for
// every key of a mapping whose keys are data, such as headers.
type keySet map[string]keySet

const anyKey = "*"

func (s keySet) lookup(key string) (keySet, bool) {
	if sub, ok := s[key]; ok {
		return sub, true
	}
	sub, ok := s[anyKey]
	return sub, ok
}

// render serializes cfg. When old is an existing config document, cfg
// is merged into it so that comments, unknown keys, key order and the
// indentation width survive; otherwise cfg is marshalled afresh.
func render(cfg *Config, old []byte) ([]byte, error) {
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
	var doc yaml.Node
	if yaml.Unmarshal(old, &doc) != nil || doc.Kind != yaml.DocumentNode || len(doc.Content) == 0 {
		return yaml.Marshal(cfg)
	}
	switch {
	case doc.Content[0].Kind == yaml.MappingNode:
		mergeMapping(doc.Content[0], &fresh, knownKeys)
	default:
		return yaml.Marshal(cfg)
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

// mergeMapping writes the known keys of src into dst. Keys present in
// both are merged in place, new keys are appended, and known keys src
// no longer has are removed. Unknown keys of dst are not touched.
func mergeMapping(dst, src *yaml.Node, known keySet) {
	for i := 0; i+1 < len(src.Content); i += 2 {
		key, value := src.Content[i], src.Content[i+1]
		sub, _ := known.lookup(key.Value)
		if j := findKey(dst, key.Value); j >= 0 {
			dst.Content[j+1] = mergeValue(dst.Content[j+1], value, sub)
		} else {
			dst.Content = append(dst.Content, key, value)
		}
	}
	for j := 0; j+1 < len(dst.Content); {
		key := dst.Content[j].Value
		_, isKnown := known.lookup(key)
		if isKnown && findKey(src, key) < 0 && !isZeroScalar(dst.Content[j+1]) {
			dst.Content = append(dst.Content[:j], dst.Content[j+2:]...)
			continue
		}
		j += 2
	}
}

// mergeValue returns the node to keep for one known key.
func mergeValue(dst, src *yaml.Node, known keySet) *yaml.Node {
	if dst.Kind != src.Kind {
		keepComments(src, dst)
		return src
	}
	switch dst.Kind {
	case yaml.ScalarNode:
		if dst.Value == src.Value && dst.ShortTag() == src.ShortTag() {
			return dst
		}
		// Quotes the person chose stay; quotes an empty string needed
		// do not.
		keepQuotes := dst.Style&(yaml.DoubleQuotedStyle|yaml.SingleQuotedStyle) != 0 &&
			dst.Value != "" && src.ShortTag() == "!!str"
		dst.Value, dst.Tag = src.Value, src.Tag
		if !keepQuotes {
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
		mergeScalars(dst, src)
		return dst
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
		if !ok || seen[name] || item.Kind != yaml.MappingNode {
			continue
		}
		seen[name] = true
		mergeMapping(item, s, known)
		out = append(out, item)
	}
	for _, item := range src.Content {
		if name := entryName(item); !seen[name] {
			seen[name] = true
			out = append(out, item)
		}
	}
	setItems(dst, out)
}

// mergeScalars sets a list of plain values (pinnedSHA256): an item
// that is still there keeps its node, and with it its comments.
func mergeScalars(dst, src *yaml.Node) {
	old := map[string][]*yaml.Node{}
	for _, item := range dst.Content {
		old[item.Value] = append(old[item.Value], item)
	}
	out := make([]*yaml.Node, 0, len(src.Content))
	for _, item := range src.Content {
		if kept := old[item.Value]; len(kept) > 0 && kept[0].Kind == yaml.ScalarNode {
			out = append(out, kept[0])
			old[item.Value] = kept[1:]
			continue
		}
		out = append(out, item)
	}
	setItems(dst, out)
}

// setItems replaces a sequence's items. An empty list was written as
// [], which entries added to it should not inherit.
func setItems(seq *yaml.Node, items []*yaml.Node) {
	if len(seq.Content) == 0 && len(items) > 0 {
		seq.Style &^= yaml.FlowStyle
	}
	seq.Content = items
}

func entryName(item *yaml.Node) string {
	if j := findKey(item, "name"); j >= 0 {
		return item.Content[j+1].Value
	}
	return ""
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

// onlyComments reports whether data holds nothing but blank lines and
// comments.
func onlyComments(data []byte) bool {
	sc := bufio.NewScanner(bytes.NewReader(data))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line != "" && !strings.HasPrefix(line, "#") {
			return false
		}
	}
	return true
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
	sc := bufio.NewScanner(bytes.NewReader(data))
	for sc.Scan() {
		line := sc.Text()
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

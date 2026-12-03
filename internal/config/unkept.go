package config

import (
	"fmt"

	"gopkg.in/yaml.v3"
)

// knownKeys is the shape Save writes, as nested key sets. A mapping key
// outside it is dropped by a Load/Save round trip.
var knownKeys = keySet{
	"apiVersion": nil,
	"kind":       nil,
	"users": keySet{
		"name": nil,
		"user": keySet{"token": nil, "username": nil, "password": nil},
	},
	"nodes": keySet{
		"name": nil,
		"node": keySet{"server": nil, "insecureSkipTLSVerify": nil},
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

// UnkeptContent reports whether a config file holds anything Save
// would drop: comments, or keys pvectl does not know. Load decodes into
// structs, so both are lost the next time the file is written.
func UnkeptContent(data []byte) (bool, error) {
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return false, fmt.Errorf("failed to parse config file: %w", err)
	}
	return hasComments(&doc) || hasUnknownKeys(&doc, knownKeys), nil
}

func hasComments(n *yaml.Node) bool {
	if n.HeadComment != "" || n.LineComment != "" || n.FootComment != "" {
		return true
	}
	for _, c := range n.Content {
		if hasComments(c) {
			return true
		}
	}
	return false
}

func hasUnknownKeys(n *yaml.Node, allowed keySet) bool {
	switch n.Kind {
	case yaml.DocumentNode, yaml.SequenceNode:
		for _, c := range n.Content {
			if hasUnknownKeys(c, allowed) {
				return true
			}
		}
	case yaml.MappingNode:
		for i := 0; i+1 < len(n.Content); i += 2 {
			key := n.Content[i].Value
			sub, ok := allowed[key]
			if !ok {
				return true
			}
			if sub != nil && hasUnknownKeys(n.Content[i+1], sub) {
				return true
			}
		}
	}
	return false
}

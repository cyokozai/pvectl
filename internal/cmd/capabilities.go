package cmd

import (
	"fmt"

	"github.com/cyokozai/pvectl/internal/resource"
)

// unsupported is the error for a verb the handler does not implement
// (ADR-006 §5). A kind with neither Applier nor Deleter cannot be
// declared at all (a node exists whether or not a manifest says so), and
// the message says that too, so a user who piped "get -o yaml" into
// apply learns why rather than only that it failed.
func unsupported(h resource.Handler, verb string) error {
	kind := h.GVK().Kind
	_, applies := h.(resource.Applier)
	_, deletes := h.(resource.Deleter)
	if !applies && !deletes {
		return fmt.Errorf("resource type %s does not support %s: kind %s is read-only "+
			"(it is not declared in manifests, and pvectl only reads it with get and describe)", kind, verb, kind)
	}
	return fmt.Errorf("resource type %s does not support %s", kind, verb)
}

package lxc

import (
	"fmt"
	"strings"

	"github.com/cyokozai/pvectl/internal/runtime"
)

// fieldHints maps spec fields people reach for by habit to where the
// value actually goes. Strict decoding reports them as "unknown field",
// which is true but unhelpful.
var fieldHints = map[string]string{
	"hostname": "a LinuxContainer's hostname is metadata.name; there is no separate spec.hostname (ADR-010 §1)",
	"password": "the root password goes in spec.root.passwordFrom, which points at the secret instead of carrying it: " +
		"`passwordFrom: env:CT_ROOT_PASSWORD` or `passwordFrom: file:/run/secrets/ctpw`",
}

// emptySpecNeeds is the least a spec has to say.
const emptySpecNeeds = "a LinuxContainer needs at least spec.targetNode and spec.unprivileged, " +
	"and to be created also spec.osTemplate"

// ValidateManifest implements resource.ManifestValidator.
func (h *Handler) ValidateManifest(obj *runtime.Unstructured) error {
	_, err := readSpec(obj, validateSpec)
	return err
}

// readSpec decodes a manifest's spec and checks it with validate.
func readSpec(obj *runtime.Unstructured, validate func(string, *Spec) error) (*Spec, error) {
	if obj.SpecIsEmpty() {
		return nil, fmt.Errorf("%s: the spec is empty; %s", obj.Source, emptySpecNeeds)
	}
	spec, err := decodeSpec(obj)
	if err != nil {
		return nil, err
	}
	if err := validate(obj.Metadata.Name, spec); err != nil {
		return nil, fmt.Errorf("%s: %w", obj.Source, err)
	}
	return spec, nil
}

// decodeSpec strictly decodes a manifest's spec (unknown fields are
// errors), adding a hint for the common misplaced fields.
func decodeSpec(obj *runtime.Unstructured) (*Spec, error) {
	spec := &Spec{}
	err := obj.DecodeSpec(spec)
	if err == nil {
		return spec, nil
	}
	for field, hint := range fieldHints {
		if strings.Contains(err.Error(), fmt.Sprintf("unknown field %q", field)) {
			return nil, fmt.Errorf("%w\n  hint: %s", err, hint)
		}
	}
	return nil, err
}

package vm

import (
	"fmt"
	"strings"

	"github.com/cyokozai/pvectl/internal/runtime"
)

// renamedFields maps spec fields that existed in an earlier v1alpha1
// shape to the guidance a migrator needs. Strict decoding reports them
// as "unknown field", which is technically true but unhelpful.
var renamedFields = map[string]string{
	"password": "spec.cloudInit.password was replaced by spec.cloudInit.passwordFrom, " +
		"which points at the secret instead of carrying it: `passwordFrom: env:PVE_VM_PASSWORD` " +
		"or `passwordFrom: file:/run/secrets/vmpw`",
}

// emptySpecNeeds is the least a spec has to say.
const emptySpecNeeds = "a VirtualMachine needs at least spec.targetNode, " +
	"and to be created also spec.resources.cpu.cores and spec.resources.memory, or spec.clone"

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

// decodeSpec decodes a manifest's spec, translating renamed fields into
// migration guidance instead of a bare unknown-field error.
func decodeSpec(obj *runtime.Unstructured) (*Spec, error) {
	spec := &Spec{}
	err := obj.DecodeSpec(spec)
	if err == nil {
		return spec, nil
	}
	for field, hint := range renamedFields {
		if strings.Contains(err.Error(), fmt.Sprintf("unknown field %q", field)) {
			return nil, fmt.Errorf("%w\n  hint: %s", err, hint)
		}
	}
	return nil, err
}

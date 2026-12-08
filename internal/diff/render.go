package diff

import (
	"fmt"
	"io"
	"strings"
)

// Render writes the result as a unified-style diff of "key: value" lines.
// Keys absent from the live config only emit an addition line.
func (r Result) Render(w io.Writer) error {
	if r.Empty() {
		return nil
	}
	if _, err := fmt.Fprintln(w, "--- live"); err != nil {
		return err
	}
	if _, err := fmt.Fprintln(w, "+++ desired"); err != nil {
		return err
	}
	for _, e := range r.Entries {
		if e.Current != "" {
			if err := writeMarked(w, '-', e.Key, e.Current); err != nil {
				return err
			}
		}
		if err := writeMarked(w, '+', e.Key, e.Desired); err != nil {
			return err
		}
	}
	return nil
}

// writeMarked writes "key: value" with mark at the start of every line,
// so a multi-line value (description, ...) still reads as a unified diff.
func writeMarked(w io.Writer, mark byte, key, value string) error {
	for _, line := range strings.Split(key+": "+value, "\n") {
		if _, err := fmt.Fprintf(w, "%c%s\n", mark, line); err != nil {
			return err
		}
	}
	return nil
}

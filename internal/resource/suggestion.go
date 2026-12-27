package resource

import (
	"regexp"
	"slices"
	"strings"
)

// SuggestionError is a refusal that ends in the pvectl command to run
// first. The handler that refuses does not know the global flags of the
// run, so the command sets Global before the error is printed: without
// --context the suggestion could reach the same vmid of another cluster.
type SuggestionError struct {
	Problem string
	Global  []string
	Args    []string // the command, less "pvectl" and Global
}

func (e *SuggestionError) Error() string {
	return e.Problem + " (" + CommandLine(e.Global, e.Args) + ")"
}

var rxPlainWord = regexp.MustCompile(`^[A-Za-z0-9_./:@%+,-]+$`)

// CommandLine writes a pvectl command that a shell reads as these
// arguments.
func CommandLine(args ...[]string) string {
	words := []string{"pvectl"}
	for _, word := range slices.Concat(args...) {
		if !rxPlainWord.MatchString(word) {
			word = "'" + strings.ReplaceAll(word, "'", `'\''`) + "'"
		}
		words = append(words, word)
	}
	return strings.Join(words, " ")
}

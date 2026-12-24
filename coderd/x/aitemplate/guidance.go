package aitemplate

import (
	_ "embed"
	"strings"
)

//go:embed guidance/SKILL.md
var guidanceFile string

// Guidance returns the instructions given to the model in a template
// writing chat. The text is kept in a file in skill form, with a header
// that names and describes it, so it can later be served as a skill.
func Guidance() string {
	body := guidanceFile
	if rest, ok := strings.CutPrefix(body, "---\n"); ok {
		if _, after, found := strings.Cut(rest, "\n---\n"); found {
			body = after
		}
	}
	return strings.TrimSpace(body)
}

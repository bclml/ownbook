// Package codes cleans up codes that people paste or type.
package codes

import "strings"

// Clean takes out spaces and line breaks, which chat apps may add to a long
// code. YourBook was called Ownbook before, so a code from then works too.
func Clean(text string) string {
	text = strings.Join(strings.Fields(text), "")
	if rest, ok := strings.CutPrefix(text, "ownbook-"); ok {
		return "yourbook-" + rest
	}
	return text
}

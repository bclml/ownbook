//go:build attacktest

package tests

import (
	"os"
	"path/filepath"
	"regexp"
	"testing"
)

// The scripts find parts of the page by name. With a name that is there twice
// they would change the wrong part.
func TestNamesOnThePageAreThereOnce(t *testing.T) {
	t.Parallel()
	static := filepath.Join("..", "src", "web", "static")
	seen := map[string]string{}
	for _, m := range regexp.MustCompile(`\sid="([^"]+)"`).FindAllStringSubmatch(string(must(os.ReadFile(filepath.Join(static, "index.html")))), -1) {
		if seen[m[1]] != "" {
			t.Errorf("%s is on the page twice", m[1])
		}
		seen[m[1]] = "the page"
	}
	for _, file := range must(filepath.Glob(filepath.Join(static, "*.js"))) {
		for _, m := range regexp.MustCompile(`\bid: "([^"]+)"`).FindAllStringSubmatch(string(must(os.ReadFile(file))), -1) {
			if seen[m[1]] == "the page" {
				t.Errorf("%s is on the page, and %s makes it again", m[1], filepath.Base(file))
			}
		}
	}
	if len(seen) < 100 {
		t.Fatal("the page wasn't read")
	}
}

package tests

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
)

// The whole disaster: the computer and main drive are lost. Only the second
// copy and the code on paper are left.
func TestStartAgainFromSecondCopyAndPaper(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "ownbook")
	if runtime.GOOS == "windows" {
		bin += ".exe"
	}
	if out, err := exec.Command("go", "build", "-o", bin, "../src/cmd/ownbook").CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	at := func(name string) string { return filepath.Join(dir, name) }
	ownbook := func(home, input string, args ...string) string {
		t.Helper()
		args = append([]string{args[0], "-home", at(home)}, args[1:]...)
		cmd := exec.Command(bin, args...)
		cmd.Stdin = strings.NewReader(input)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %v\n%s", args, err, out)
		}
		return string(out)
	}

	write(t, at("photos"), "2026/beach.jpg", "sand")
	write(t, at("photos"), "cat.jpg", "fur")
	want := tree(t, at("photos"))

	printed := ownbook("pc", "", "setup", "-name", "Alice", "-store", at("main"))
	code := regexp.MustCompile(`([0-9A-Z]{4}-){8}[0-9A-Z]{4}`).FindString(printed)
	if code == "" {
		t.Fatalf("no recovery code printed:\n%s", printed)
	}
	ownbook("pc", "", "backup", "-store", at("main"), at("photos"))
	ownbook("pc", "", "copy", "-store", at("main"), "-to", at("second"))
	ownbook("pc", "", "check", "-store", at("second"))

	for _, lost := range []string{"pc", "main", "photos"} {
		ok(t, os.RemoveAll(at(lost)))
	}
	ownbook("new-pc", strings.ToLower(code)+"\n", "recover", "-store", at("second"))
	ownbook("new-pc", "", "restore", "-store", at("second"), "-to", at("back"))
	same(t, tree(t, at("back")), want)
}

//go:build attacktest

package tests

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bclml/yourbook/src/home"
	"github.com/bclml/yourbook/src/invite"
	"github.com/bclml/yourbook/src/recovery"
)

// YourBook was called Ownbook. What people have from then must keep working.
func TestFormerName(t *testing.T) {
	config := t.TempDir()
	for _, name := range []string{"APPDATA", "XDG_CONFIG_HOME", "HOME"} {
		t.Setenv(name, config)
	}
	config = must(os.UserConfigDir())
	at := func() string { return filepath.Base(must(home.At("")).Path("")) }
	if at() != "yourbook" {
		t.Error("someone new gets the folder", at())
	}
	check(t, os.MkdirAll(filepath.Join(config, "ownbook"), 0o700))
	if at() != "ownbook" {
		t.Error("the folder from before is not used")
	}
	check(t, os.MkdirAll(filepath.Join(config, "yourbook"), 0o700))
	if at() != "yourbook" {
		t.Error("the new folder is not used")
	}

	_, sent, err := recovery.NewAsk()
	check(t, err)
	former := strings.Replace(sent, "yourbook-", "ownbook-", 1)
	if sent == former || must(recovery.CheckNumber(former)) != must(recovery.CheckNumber(sent)) {
		t.Error("a request for help from before doesn't work")
	}
	if _, _, err := invite.ParseInvite("ownbook-reply:abc"); err == nil || !strings.Contains(err.Error(), "reply code") {
		t.Error("an old code is not recognised:", err)
	}
}

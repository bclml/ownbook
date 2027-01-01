package tests

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/bclml/yourbook/src/store"
)

var testLock = store.Lock{Key: make([]byte, 32)}

func TestLogSurvivesPowerCut(t *testing.T) {
	path := filepath.Join(t.TempDir(), "log")
	read := func() (*store.Log, []string) {
		var got []string
		l, err := store.Open(path, testLock, func(e json.RawMessage) error {
			var s string
			err := json.Unmarshal(e, &s)
			got = append(got, s)
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		return l, got
	}
	l, _ := read()
	l.Append("one")
	l.Close()
	f, _ := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	f.WriteString(`"half wri`)
	f.Close()
	l, got := read()
	if len(got) != 1 {
		t.Fatalf("after power cut: %q", got)
	}
	l.Append("two")
	l.Close()
	l, got = read()
	l.Close()
	if len(got) != 2 || got[1] != "two" {
		t.Fatalf("after recovery: %q", got)
	}
}

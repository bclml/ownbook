package tests

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bclml/yourbook/src/backup"
	"github.com/bclml/yourbook/src/store"
)

var bg = context.Background()

func ok(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func write(t *testing.T, root, name, text string) {
	t.Helper()
	path := filepath.Join(root, filepath.FromSlash(name))
	ok(t, os.MkdirAll(filepath.Dir(path), 0o755))
	ok(t, os.WriteFile(path, []byte(text), 0o644))
}

func tree(t *testing.T, root string) map[string]string {
	t.Helper()
	out := map[string]string{}
	ok(t, filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		if err != nil || d.IsDir() || strings.HasPrefix(d.Name(), ".ownbook-part-") {
			return nil // half-written files come and go while two folders are made the same
		}
		var data []byte
		err = store.Again(func() (err error) { // a virus scanner may hold a new file for a moment
			data, err = os.ReadFile(path)
			return err
		})
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		rel, _ := filepath.Rel(root, path)
		out[filepath.ToSlash(rel)] = string(data)
		return err
	}))
	return out
}

func same(t *testing.T, got, want map[string]string) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("got %d files, want %d", len(got), len(want))
	}
	for name, text := range want {
		if got[name] != text {
			t.Fatalf("%s is wrong", name)
		}
	}
}

func newStore(t *testing.T, key string) *backup.Store {
	t.Helper()
	s, err := backup.Create(filepath.Join(t.TempDir(), "store"), []byte(key))
	ok(t, err)
	return s
}

func take(t *testing.T, s *backup.Store, folder string) backup.Snapshot {
	t.Helper()
	snap, err := s.Backup(bg, folder)
	ok(t, err)
	if len(snap.Problems) != 0 {
		t.Fatalf("problems: %+v", snap.Problems)
	}
	return snap
}

func restoreAll(t *testing.T, s *backup.Store, snap backup.Snapshot) map[string]string {
	t.Helper()
	into := t.TempDir()
	_, problems, err := s.Restore(bg, snap, "", into)
	ok(t, err)
	if len(problems) != 0 {
		t.Fatalf("problems: %+v", problems)
	}
	return tree(t, into)
}

func pieces(t *testing.T, s *backup.Store) []string {
	t.Helper()
	var out []string
	for name := range tree(t, filepath.Join(s.Dir(), "pieces")) {
		out = append(out, filepath.Join(s.Dir(), "pieces", filepath.FromSlash(name)))
	}
	return out
}

func TestEveryVersionComesBack(t *testing.T) {
	folder := t.TempDir()
	write(t, folder, "a/diary.txt", "monday")
	write(t, folder, "empty.txt", "")
	write(t, folder, "photo ünïcode.jpg", strings.Repeat("big photo ", 1<<20)) // spans pieces
	write(t, folder, "film.mkv.part", "half a download")
	s := newStore(t, "k")
	first := take(t, s, folder)
	original := tree(t, folder)
	delete(original, "film.mkv.part")

	before := len(pieces(t, s))
	again := take(t, s, folder)
	if len(pieces(t, s)) != before {
		t.Fatal("an unchanged folder used more space")
	}

	// Ransomware: one file scrambled, one deleted.
	write(t, folder, "a/diary.txt", "XXXXXXXX")
	ok(t, os.Remove(filepath.Join(folder, "photo ünïcode.jpg")))
	later := take(t, s, folder)

	same(t, restoreAll(t, s, first), original)
	same(t, restoreAll(t, s, again), original)
	same(t, restoreAll(t, s, later), map[string]string{"a/diary.txt": "XXXXXXXX", "empty.txt": ""})
}

func TestStoreRevealsNothing(t *testing.T) {
	folder := t.TempDir()
	write(t, folder, "secret-plan.txt", "meet at midnight")
	s := newStore(t, "k")
	take(t, s, folder)
	for name, data := range tree(t, s.Dir()) {
		if strings.Contains(name+data, "secret-plan") || strings.Contains(data, "midnight") {
			t.Fatalf("%s is readable", name)
		}
	}
	if _, err := backup.Open(s.Dir(), []byte("other")); err == nil {
		t.Fatal("opened with the wrong key")
	}
}

func TestDamageIsFoundNotSpreadAndRepaired(t *testing.T) {
	folder := t.TempDir()
	for _, n := range []string{"one", "two", "three"} {
		write(t, folder, n, "content "+n)
	}
	main, second := newStore(t, "k"), newStore(t, "k")
	snap := take(t, main, folder)
	if problems, err := main.CopyTo(bg, second); err != nil || len(problems) != 0 {
		t.Fatal(problems, err)
	}

	files := pieces(t, main)
	data, err := os.ReadFile(files[0])
	ok(t, err)
	data[len(data)/2] ^= 1
	ok(t, os.WriteFile(files[0], data, 0o600))
	ok(t, os.Remove(files[1]))
	ok(t, os.WriteFile(filepath.Join(main.Dir(), "snapshots", snap.ID), []byte("junk"), 0o600))

	problems, err := main.Check(bg)
	ok(t, err)
	if len(problems) == 0 {
		t.Fatal("damage was not found")
	}
	if problems, err := second.Check(bg); err != nil || len(problems) != 0 {
		t.Fatal(problems, err)
	}
	if problems, err := main.Repair(bg, second); err != nil || len(problems) != 0 {
		t.Fatal(problems, err)
	}
	same(t, restoreAll(t, main, snap), tree(t, folder))

	// A damaged piece must be reported, and never reach a new copy.
	ok(t, os.WriteFile(files[0], bytes.Repeat([]byte("x"), 99), 0o600))
	third := newStore(t, "k")
	if problems, err := main.CopyTo(bg, third); err != nil || len(problems) != 1 {
		t.Fatal(problems, err)
	}
	if _, err := os.Stat(strings.Replace(files[0], main.Dir(), third.Dir(), 1)); err == nil {
		t.Fatal("damage spread to the copy")
	}
}

func TestUnsafeSituationsAreRefused(t *testing.T) {
	folder := t.TempDir()
	write(t, folder, "a.txt", "backed up")
	s := newStore(t, "k")
	snap := take(t, s, folder)

	// Restoring never replaces a file.
	into := t.TempDir()
	write(t, into, "a.txt", "newer work")
	n, problems, err := s.Restore(bg, snap, "", into)
	if err != nil || n != 0 || len(problems) != 1 || tree(t, into)["a.txt"] != "newer work" {
		t.Fatal(n, problems, err)
	}

	// A hostile listing cannot write outside the chosen folder.
	parent := t.TempDir()
	for _, path := range []string{"../escaped.txt", "x/../../escaped.txt", "/escaped.txt"} {
		bad := snap
		bad.Files = []backup.File{snap.Files[0]}
		bad.Files[0].Path = path
		if n, _, _ := s.Restore(bg, bad, "", filepath.Join(parent, "in")); n != 0 {
			t.Fatalf("restored %q", path)
		}
	}
	if len(tree(t, parent)) != 0 {
		t.Fatal("a file escaped")
	}

	// An unplugged drive is an error, not an empty snapshot.
	if _, err := s.Backup(bg, filepath.Join(folder, "gone")); err == nil {
		t.Fatal("backed up a missing folder")
	}
	if _, err := s.Backup(bg, filepath.Dir(s.Dir())); err == nil {
		t.Fatal("backed up the store into itself")
	}
}

func TestChangedFileWithOldSizeIsNoticed(t *testing.T) {
	folder := t.TempDir()
	write(t, folder, "a", "111")
	s := newStore(t, "k")
	take(t, s, folder)
	write(t, folder, "a", "222")
	later := time.Now().Add(time.Hour)
	ok(t, os.Chtimes(filepath.Join(folder, "a"), later, later))
	if got := restoreAll(t, s, take(t, s, folder)); got["a"] != "222" {
		t.Fatal("missed a change")
	}
}

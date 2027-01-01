//go:build attacktest

package tests

import (
	"bytes"
	"context"
	"errors"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bclml/yourbook/src/olddisks"
)

// pretendDisk has data, a large empty stretch, and an odd size.
func pretendDisk(t *testing.T, path string, seed uint64) olddisks.Disk {
	t.Helper()
	data := make([]byte, 70<<20+512)
	rand.NewChaCha8([32]byte{byte(seed)}).Read(data[:30<<20])
	copy(data[len(data)-20:], "the very last bytes")
	check(t, os.WriteFile(path, data, 0o600))
	return must(olddisks.Describe(path))
}

func TestOldDisksAreKeptExactly(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	disks := []olddisks.Disk{pretendDisk(t, filepath.Join(dir, "a"), 1), pretendDisk(t, filepath.Join(dir, "b"), 2)}
	before := everythingIn(t, dir)
	folder := filepath.Join(t.TempDir(), "kept")
	unsafe := func(want string) {
		t.Helper()
		if got := strings.Join(olddisks.Ready(folder, disks), "; "); !strings.Contains(got, want) {
			t.Errorf("ready says %q, not %q", got, want)
		}
	}
	unsafe("no copy")

	// Stop again and again, as power cuts would, with junk left at the end.
	for stops := 0; ; stops++ {
		ctx, cancel := context.WithCancel(t.Context())
		n := 0
		err := olddisks.Keep(ctx, folder, disks, func(olddisks.Progress) {
			if n++; n == 7 {
				cancel()
			}
		})
		cancel()
		if err == nil {
			if stops < 3 {
				t.Errorf("stopped only %d times", stops)
			}
			break
		}
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
		unsafe("not finished")
		f := must(os.OpenFile(filepath.Join(folder, "old-disk-1.img.pieces"), os.O_APPEND|os.O_WRONLY, 0))
		if stops == 0 {
			must(f.WriteString("cut off"))
		}
		check(t, f.Close())
	}
	unsafe("not been checked")
	check(t, olddisks.Check(t.Context(), folder, disks, nil))
	if r := olddisks.Ready(folder, disks); len(r) != 0 {
		t.Error(r)
	}
	if everythingIn(t, dir) != before {
		t.Error("an old disk changed")
	}
	if len(olddisks.Ready(folder, append(disks, olddisks.Disk{Path: "c", Size: 5}))) != 1 {
		t.Error("a disk that was added later was not noticed")
	}

	back := filepath.Join(t.TempDir(), "back")
	check(t, olddisks.PutBack(t.Context(), folder, 2, back, nil))
	if !bytes.Equal(must(os.ReadFile(back)), must(os.ReadFile(disks[1].Path))) {
		t.Error("the disk came back different")
	}
	if olddisks.PutBack(t.Context(), folder, 1, back, nil) == nil {
		t.Error("replaced a file")
	}

	// One changed byte on the old disk, or in the copy, is noticed.
	flip := func(path string, at int64) {
		f := must(os.OpenFile(path, os.O_RDWR, 0))
		b := make([]byte, 1)
		must(f.ReadAt(b, at))
		b[0]++
		must(f.WriteAt(b, at))
		check(t, f.Close())
	}
	flip(disks[0].Path, 50<<20)
	if olddisks.Check(t.Context(), folder, disks[:1], nil) == nil {
		t.Error("missed a change on the old disk")
	}
	unsafe("not been checked")
	flip(disks[0].Path, 0)
	if olddisks.Keep(t.Context(), folder, disks[:1], nil) == nil {
		t.Error("added to the copy of a disk that changed")
	}
	flip(filepath.Join(folder, "old-disk-2.img"), 33<<20)
	if olddisks.Check(t.Context(), folder, disks[1:], nil) == nil {
		t.Error("missed damage in the copy")
	}
	target := filepath.Join(t.TempDir(), "never")
	if olddisks.PutBack(t.Context(), folder, 2, target, nil) == nil {
		t.Error("put back a damaged copy")
	}
	if _, err := os.Stat(target); err == nil {
		t.Error("touched the target before finding the damage")
	}
}

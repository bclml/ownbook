package backup

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// Restore writes a snapshot's files into a folder. Only names a file or folder
// to bring back; empty means everything. Existing files are never replaced.
func (s *Store) Restore(ctx context.Context, snap Snapshot, only, into string) (int, []Problem, error) {
	return Restore(ctx, s.Get, snap, only, into)
}

// Restore is the same for pieces that come from anywhere.
func Restore(ctx context.Context, get func(PieceID) ([]byte, error), snap Snapshot, only, into string) (int, []Problem, error) {
	if err := os.MkdirAll(into, 0o755); err != nil {
		return 0, nil, err
	}
	// Root refuses any path that would lead outside the folder.
	root, err := os.OpenRoot(into)
	if err != nil {
		return 0, nil, err
	}
	defer root.Close()
	only = strings.Trim(filepath.ToSlash(only), "/")
	restored, matched := 0, false
	var problems []Problem
	for _, f := range snap.Files {
		if err := ctx.Err(); err != nil {
			return restored, problems, err
		}
		if only != "" && f.Path != only && !strings.HasPrefix(f.Path, only+"/") {
			continue
		}
		matched = true
		if err := restoreFile(root, get, f); err != nil {
			problems = append(problems, Problem{f.Path, err.Error()})
			continue
		}
		restored++
	}
	if only != "" && !matched {
		return 0, nil, fmt.Errorf("%q is not in this snapshot", only)
	}
	return restored, problems, nil
}

func restoreFile(root *os.Root, get func(PieceID) ([]byte, error), f File) error {
	path, err := filepath.Localize(f.Path)
	if err != nil {
		return err
	}
	if dir := filepath.Dir(path); dir != "." {
		if err := root.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	out, err := root.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if errors.Is(err, fs.ErrExist) {
		return errors.New("a file with this name is already there")
	}
	if err != nil {
		return err
	}
	err = writeContent(out, get, f)
	err = errors.Join(err, out.Close())
	if err != nil {
		return errors.Join(err, root.Remove(path)) // never leave half a file
	}
	return root.Chtimes(path, f.Modified, f.Modified)
}

func writeContent(out *os.File, get func(PieceID) ([]byte, error), f File) error {
	var total int64
	for _, id := range f.Pieces {
		data, err := get(id)
		if err != nil {
			return err
		}
		if _, err := out.Write(data); err != nil {
			return err
		}
		total += int64(len(data))
	}
	if total != f.Size {
		return errors.New("stored content has the wrong length")
	}
	return out.Sync()
}

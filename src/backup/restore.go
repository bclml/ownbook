package backup

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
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
	restored, matched, used := 0, false, map[string]bool{}
	var problems []Problem
	for _, f := range snap.Files {
		if err := ctx.Err(); err != nil {
			return restored, problems, err
		}
		if only != "" && f.Path != only && !strings.HasPrefix(f.Path, only+"/") {
			continue
		}
		matched = true
		if err := restoreFile(root, get, f, used); err != nil {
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

func restoreFile(root *os.Root, get func(PieceID) ([]byte, error), f File, used map[string]bool) error {
	path, err := localName(f.Path, used)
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

// localName is what a file is called on this computer. A phone or a Mac allows
// names that Windows doesn't, and two that only differ in capitals.
func localName(name string, used map[string]bool) (string, error) {
	if !fs.ValidPath(name) {
		return "", errors.New("this name leads outside the folder")
	}
	if runtime.GOOS == "windows" {
		parts := strings.Split(name, "/")
		for i, p := range parts {
			p = strings.TrimRight(strings.Map(func(c rune) rune {
				if c < ' ' || strings.ContainsRune(`<>:"\|?*`, c) {
					return '_'
				}
				return c
			}, p), ". ")
			if _, err := filepath.Localize(p); err != nil { // such as "con"
				p = "_" + p
			}
			parts[i] = p
		}
		name = strings.Join(parts, "/")
	}
	local, err := filepath.Localize(name)
	if err != nil {
		return "", err
	}
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		ext := filepath.Ext(local)
		for first, n := strings.TrimSuffix(local, ext), 2; used[strings.ToLower(local)]; n++ {
			local = fmt.Sprintf("%s (%d)%s", first, n, ext)
		}
		used[strings.ToLower(local)] = true
	}
	return local, nil
}

// Package startup puts YourBook in its place on a computer, for one person, and
// starts it whenever they sign in. It needs no administrator.
package startup

import (
	"crypto/sha256"
	"errors"
	"io"
	"os"
	"path/filepath"
)

// Install copies the running program to where programs belong, so that it keeps
// working after the download is thrown away. It returns the new path.
func Install() (string, error) {
	from, err := os.Executable()
	if err != nil {
		return "", err
	}
	to, err := programPath()
	if err != nil {
		return "", err
	}
	if same(from, to) {
		return to, nil
	}
	if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
		return "", err
	}
	in, err := os.Open(from)
	if err != nil {
		return "", err
	}
	defer in.Close()
	out, err := os.OpenFile(to+".new", os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o755)
	if err != nil {
		return "", err
	}
	_, err = io.Copy(out, in)
	if err = errors.Join(err, out.Sync(), out.Close()); err != nil {
		return "", err
	}
	// Windows can't replace a program that is running, but can rename it.
	old := to + ".old"
	if err := os.Remove(old); err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", errors.New("close the other YourBook first")
	}
	if err := os.Rename(to, old); err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	if err := os.Rename(to+".new", to); err != nil {
		return "", errors.Join(err, os.Rename(old, to)) // the one that was there works
	}
	return to, nil
}

func same(a, b string) bool {
	x, errX := os.Stat(a)
	y, errY := os.Stat(b)
	return errX == nil && errY == nil && os.SameFile(x, y)
}

// Set starts YourBook with the computer, or stops doing so.
func Set(on bool) error {
	if !on {
		return unregister()
	}
	path, err := Install()
	if err != nil {
		return err
	}
	return register(path)
}

// On reports whether YourBook starts with the computer.
func On() bool { return registered() }

// sameContent compares two programs.
func sameContent(a, b string) bool {
	if same(a, b) {
		return true
	}
	sum := func(path string) (out [32]byte, err error) {
		f, err := os.Open(path)
		if err != nil {
			return out, err
		}
		defer f.Close()
		h := sha256.New()
		if _, err := io.Copy(h, f); err != nil {
			return out, err
		}
		return [32]byte(h.Sum(nil)), nil
	}
	x, errX := sum(a)
	y, errY := sum(b)
	return errX == nil && errY == nil && x == y
}

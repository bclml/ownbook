// Package older looks after backups that other programs made before YourBook
// came. It measures them, copies them to another drive exactly as they are, and
// brings in the files of those it can read. It never changes or deletes one.
package older

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/bclml/yourbook/src/backup"
	"github.com/bclml/yourbook/src/places"
)

// Size is how big an old backup is, and how old.
type Size struct {
	Bytes  int64     `json:"bytes"`
	Files  int       `json:"files"`
	Newest time.Time `json:"newest"`
	Oldest time.Time `json:"oldest"`
	Partly bool      `json:"partly"` // some could not be read, or it took too long
	Free   int64     `json:"free"`   // left on that drive
}

const lookFor = 30 * time.Second

// Measure adds up a backup. A very big one is only counted for a while.
func Measure(ctx context.Context, at string) (Size, error) {
	ctx, cancel := context.WithTimeout(ctx, lookFor)
	defer cancel()
	var out Size
	err := filepath.WalkDir(at, func(p string, d fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			out.Partly = true
			return filepath.SkipAll
		}
		if err != nil {
			if p == at {
				return err
			}
			out.Partly = true
			return nil
		}
		info, err := d.Info()
		if err != nil || !info.Mode().IsRegular() {
			return nil
		}
		out.Files++
		out.Bytes += info.Size()
		when := info.ModTime()
		if when.After(out.Newest) {
			out.Newest = when
		}
		if out.Oldest.IsZero() || when.Before(out.Oldest) {
			out.Oldest = when
		}
		return nil
	})
	out.Free, _ = places.Free(filepath.Dir(at))
	return out, err
}

// Steps are for backups that only the system's own tools can copy.
func Steps(kind string) []string {
	switch kind {
	case "Time Machine":
		return []string{
			"Connect a second drive that is at least as big as the one with this backup.",
			"For a backup on a network drive: open the Finder, and copy the whole .sparsebundle or .backupbundle file to the second drive.",
			"For a backup on its own drive: a normal copy would break it. Keep that drive as it is, and use another drive for YourBook.",
			"To see that a copy works, open Time Machine with the Option key held down, choose Browse Other Backup Disks, and open a file from it.",
		}
	case "iPhone or iPad":
		return []string{
			"These belong to the Finder, iTunes or Apple Devices on this computer.",
			"Copy the whole Backup folder to another drive. To use it again, put it back in the same place.",
		}
	}
	return nil
}

// Progress is how far a copy is.
type Progress struct {
	Done    int64  `json:"done"`
	All     int64  `json:"all"`
	Problem string `json:"problem,omitempty"`
	Into    string `json:"into,omitempty"`
	Safe    bool   `json:"safe"` // every file was read back and is the same
}

// Copy copies a backup into a new folder on another drive, as it is, so that
// the program that made it can still use it. It then reads every file back.
func Copy(ctx context.Context, from, into string, tell func(Progress)) error {
	size, err := Measure(ctx, from)
	if err != nil {
		return err
	}
	to := filepath.Join(into, filepath.Base(from))
	if _, err := os.Lstat(to); err == nil {
		return fmt.Errorf("%s is already there", to)
	}
	if rel, err := filepath.Rel(from, to); err == nil && !strings.HasPrefix(rel, "..") {
		return errors.New("choose a folder outside the backup")
	}
	if err := os.MkdirAll(into, 0o700); err != nil {
		return err
	}
	if free, err := places.Free(into); err == nil && free < size.Bytes {
		return fmt.Errorf("that drive has too little room: %d GB free, and this is %d GB", free>>30, size.Bytes>>30)
	}
	p := Progress{All: 2 * size.Bytes, Into: to}
	step := func(n int64) { p.Done += n; p.All = max(p.All, p.Done); tell(p) }
	type made struct {
		path string
		sum  [sha256.Size]byte
	}
	var all []made
	err = filepath.WalkDir(from, func(at string, d fs.DirEntry, err error) error {
		if err = errors.Join(err, ctx.Err()); err != nil {
			return err // nothing may be left out without saying so
		}
		rel, err := filepath.Rel(from, at)
		if err != nil {
			return err
		}
		target := filepath.Join(to, rel)
		info, err := d.Info()
		if err != nil {
			return err
		}
		switch {
		case d.IsDir():
			return os.MkdirAll(target, 0o700)
		case !info.Mode().IsRegular():
			return fmt.Errorf("%s is a link or special file, which only the program that made this backup can copy", at)
		}
		sum, err := copyFile(ctx, at, target, step)
		if err != nil {
			return err
		}
		all = append(all, made{target, sum})
		return os.Chtimes(target, info.ModTime(), info.ModTime())
	})
	if err != nil {
		return err
	}
	for _, m := range all {
		sum, err := readFile(ctx, m.path, step)
		if err != nil {
			return err
		}
		if sum != m.sum {
			return fmt.Errorf("%s was not copied correctly; that drive may be failing", m.path)
		}
	}
	p.Done, p.All, p.Safe = 1, 1, true
	tell(p)
	return nil
}

func copyFile(ctx context.Context, from, to string, step func(int64)) (sum [sha256.Size]byte, err error) {
	in, err := os.Open(from)
	if err != nil {
		return sum, err
	}
	defer in.Close()
	out, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return sum, err
	}
	h := sha256.New()
	_, err = io.Copy(io.MultiWriter(out, h), counted{ctx, in, step})
	if err == nil {
		err = out.Sync()
	}
	h.Sum(sum[:0])
	return sum, errors.Join(err, out.Close())
}

func readFile(ctx context.Context, at string, step func(int64)) (sum [sha256.Size]byte, err error) {
	in, err := os.Open(at)
	if err != nil {
		return sum, err
	}
	defer in.Close()
	h := sha256.New()
	_, err = io.Copy(h, counted{ctx, in, step})
	h.Sum(sum[:0])
	return sum, err
}

type counted struct {
	ctx  context.Context
	in   io.Reader
	step func(int64)
}

func (c counted) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	n, err := c.in.Read(p)
	c.step(int64(n))
	return n, err
}

// CanRead reports whether the files in a kind of backup can be brought in.
func CanRead(kind string) bool { return kind == "Windows File History" || kind == "Time Machine" }

// Windows File History adds the moment to each name: "Beach (2024_07_01
// 10_20_30 UTC).jpg".
var moment = regexp.MustCompile(` \((\d{4}_\d{2}_\d{2} \d{2}_\d{2}_\d{2}) UTC\)(\.[^.]*)?$`)

// Read brings in the files of an old backup, with every version it kept.
// Exact copies are stored once.
func Read(ctx context.Context, kind, from string, to backup.Pieces) (backup.Snapshot, error) {
	snap := backup.Snapshot{Source: filepath.Base(from), Import: kind, Files: []backup.File{}}
	if !CanRead(kind) {
		return snap, errors.New("YourBook can't read this kind of backup; restore it with the program that made it, then add the folder")
	}
	type file struct {
		at, name string
		when     time.Time
		info     fs.FileInfo
	}
	byName := map[string][]file{}
	err := filepath.WalkDir(from, func(at string, d fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		rel, relErr := filepath.Rel(from, at)
		if err != nil || relErr != nil {
			if at == from {
				return errors.Join(err, relErr)
			}
			snap.Problems = append(snap.Problems, backup.Problem{Path: filepath.ToSlash(rel), Reason: "could not be read"})
			return nil
		}
		info, err := d.Info()
		if err != nil || !info.Mode().IsRegular() {
			return nil
		}
		f := file{at, filepath.ToSlash(rel), info.ModTime(), info}
		if kind == "Windows File History" {
			if strings.Contains("/"+f.name, "/Configuration/") {
				return nil // its own notes
			}
			if m := moment.FindStringSubmatchIndex(f.name); m != nil {
				if t, err := time.Parse("2006_01_02 15_04_05", f.name[m[2]:m[3]]); err == nil {
					f.when = t
				}
				ending := ""
				if m[4] >= 0 {
					ending = f.name[m[4]:m[5]]
				}
				f.name = f.name[:m[0]] + ending
			}
		} else if parts := strings.SplitN(f.name, "/", 3); len(parts) == 3 {
			f.name = parts[2] // without the Mac's name and the backup's date
		}
		byName[f.name] = append(byName[f.name], f)
		return nil
	})
	if err != nil {
		return snap, err
	}
	for name, versions := range byName {
		slices.SortFunc(versions, func(a, b file) int { return b.when.Compare(a.when) })
		seen := map[string]bool{}
		for i, v := range versions {
			f := backup.File{Path: name, Size: v.info.Size(), Modified: v.info.ModTime().UTC()}
			if i > 0 { // an earlier version, next to the newest one
				ending := path.Ext(name)
				f.Path = fmt.Sprintf("%s (%s)%s", strings.TrimSuffix(name, ending), v.when.UTC().Format("2006-01-02 150405"), ending)
			}
			if err := fill(ctx, &f, v.at, to); err != nil {
				if backup.IsStoreError(err) || ctx.Err() != nil {
					return snap, err
				}
				snap.Problems = append(snap.Problems, backup.Problem{Path: f.Path, Reason: err.Error()})
				continue
			}
			content := fmt.Sprint(f.Pieces)
			if !seen[content] { // a Time Machine keeps the same file many times
				seen[content] = true
				snap.Files = append(snap.Files, f)
			}
		}
	}
	return snap, nil
}

func fill(ctx context.Context, f *backup.File, at string, to backup.Pieces) error {
	in, err := os.Open(at)
	if err != nil {
		return err
	}
	defer in.Close()
	_, err = backup.Fill(ctx, f, in, to)
	return err
}

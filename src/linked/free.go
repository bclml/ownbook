package linked

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/bclml/yourbook/src/backup"
	"github.com/bclml/yourbook/src/box"
)

// Making room on a phone. A file may only be removed after the box has read
// its own copy back from its drive, and that copy is the same as the file here
// now. The app then removes it. What was removed stays in the person's library,
// because later backups of that folder carry it along.

const (
	sameBatch = 100
	maxFree   = 5000 // files at a time
)

// Loose is a file that could be, or may be, removed from this device.
type Loose struct {
	Path     string    `json:"path"` // in full
	Size     int64     `json:"size"`
	Modified time.Time `json:"modified"`

	folder, name string
}

// Freeing is how far checking has come.
type Freeing struct {
	Busy     bool     `json:"busy"`
	Checked  int      `json:"checked"`
	Total    int      `json:"total"`
	Ready    []Loose  `json:"ready"` // may be removed now
	Problems []string `json:"problems"`
}

// Room is what could be removed.
type Room struct {
	Files int   `json:"files"`
	Bytes int64 `json:"bytes"`
}

// loose lists files that the box has, as far as their size and time tell.
func (a *Agent) loose(ctx context.Context, person string, days int) ([]Loose, error) {
	if days < 0 || days > 36500 {
		return nil, errors.New("choose how old the files must be")
	}
	before := time.Now().AddDate(0, 0, -days)
	out := []Loose{}
	for _, folder := range a.Status(person).Plan.Folders {
		real, err := filepath.EvalSymlinks(folder)
		if err != nil {
			continue // it is not here now
		}
		var kept []backup.File
		if err := a.remote.Call(ctx, "upload/latest", a.pass(person), map[string]string{"source": real}, &kept); err != nil {
			return nil, err
		}
		for _, f := range kept {
			path := filepath.Join(real, filepath.FromSlash(f.Path))
			if f.Freed || !filepath.IsLocal(filepath.FromSlash(f.Path)) {
				continue
			}
			info, err := os.Lstat(path)
			if err != nil || !info.Mode().IsRegular() || info.Size() != f.Size || info.Size() == 0 || !info.ModTime().UTC().Equal(f.Modified) || info.ModTime().After(before) {
				continue
			}
			out = append(out, Loose{path, info.Size(), f.Modified, real, f.Path})
		}
	}
	return out, nil
}

// Room tells how much could be removed.
func (a *Agent) Room(ctx context.Context, person string, days int) (Room, error) {
	files, err := a.loose(ctx, person, days)
	r := Room{Files: len(files)}
	for _, f := range files {
		r.Bytes += f.Size
	}
	return r, err
}

// Free starts checking files one by one against the box.
func (a *Agent) Free(person string, days int) error {
	return a.begin(person, func() {
		a.setFreeing(person, func(f *Freeing) { *f = Freeing{Busy: true, Ready: []Loose{}, Problems: []string{}} })
		defer a.setFreeing(person, func(f *Freeing) { f.Busy = false })
		fail := func(err error) {
			a.setFreeing(person, func(f *Freeing) { f.Problems = append(f.Problems, err.Error()) })
		}
		files, err := a.loose(a.ctx, person, days)
		if err != nil {
			fail(err)
			return
		}
		files = files[:min(len(files), maxFree)]
		a.setFreeing(person, func(f *Freeing) { f.Total = len(files) })
		for batch := range slices.Chunk(files, sameBatch) {
			if err := a.check(person, batch); err != nil {
				fail(err)
				return
			}
		}
	})
}

func (a *Agent) check(person string, batch []Loose) error {
	byFolder := map[string][]Loose{}
	for _, l := range batch {
		byFolder[l.folder] = append(byFolder[l.folder], l)
	}
	for folder, files := range byFolder {
		asked := map[string]string{} // fingerprints, by name
		for _, l := range files {
			if sum, err := fingerprint(a.ctx, l.Path); err == nil {
				asked[l.name] = sum
			}
		}
		var same []string
		if err := a.remote.Call(a.ctx, "upload/same", a.pass(person), box.SameRequest{Source: folder, Files: asked}, &same); err != nil {
			return err
		}
		ready := []Loose{}
		for _, l := range files {
			if _, sent := asked[l.name]; sent && slices.Contains(same, l.name) {
				ready = append(ready, l)
			}
		}
		// Noted before anything is removed, so that the library keeps them even
		// if this device stops right after.
		if err := a.change(person, func(p *Plan) {
			next := map[string][]string{}
			for k, v := range p.Leaving {
				next[k] = v
			}
			list := slices.Clone(next[folder])
			for _, l := range ready {
				if !slices.Contains(list, l.name) {
					list = append(list, l.name)
				}
			}
			next[folder] = list
			p.Leaving = next
		}); err != nil {
			return err
		}
		a.setFreeing(person, func(f *Freeing) { f.Checked += len(files); f.Ready = append(f.Ready, ready...) })
	}
	return nil
}

func (a *Agent) setFreeing(person string, edit func(*Freeing)) {
	a.mu.Lock()
	defer a.mu.Unlock()
	next := Freeing{Ready: []Loose{}, Problems: []string{}}
	if old := a.freeing[person]; old != nil {
		next = *old
		next.Ready, next.Problems = slices.Clone(old.Ready), slices.Clone(old.Problems)
	}
	edit(&next)
	a.freeing[person] = &next
}

// Freeing tells how the last check went. Files that changed or went away since
// are left out.
func (a *Agent) Freeing(person string) Freeing {
	a.mu.Lock()
	f := Freeing{Ready: []Loose{}, Problems: []string{}}
	if old := a.freeing[person]; old != nil {
		f = *old
	}
	f.Ready = slices.Clone(f.Ready)
	a.mu.Unlock()
	if f.Busy {
		f.Ready = []Loose{}
		return f
	}
	f.Ready = slices.DeleteFunc(f.Ready, func(l Loose) bool {
		info, err := os.Lstat(l.Path)
		return err != nil || info.Size() != l.Size || !info.ModTime().UTC().Equal(l.Modified)
	})
	return f
}

func fingerprint(ctx context.Context, path string) (string, error) {
	in, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer in.Close()
	sum := sha256.New()
	buf := make([]byte, 1<<20)
	for {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		n, err := in.Read(buf)
		sum.Write(buf[:n])
		if errors.Is(err, io.EOF) {
			return hex.EncodeToString(sum.Sum(nil)), nil
		}
		if err != nil {
			return "", err
		}
	}
}

// carry adds what was removed from this device to a new backup of its folder.
func carry(snap *backup.Snapshot, previous []backup.File, leaving []string) {
	here, gone := map[string]bool{}, map[string]bool{}
	for _, f := range snap.Files {
		here[f.Path] = true
	}
	for _, p := range snap.Problems {
		here[p.Path] = true // still there, but not readable
	}
	for _, name := range leaving {
		gone[name] = true
	}
	for _, f := range previous {
		if !f.Freed && (!gone[f.Path] || here[f.Path]) {
			continue
		}
		if here[f.Path] { // something new has the name of what was removed
			ext := filepath.Ext(f.Path)
			plain := strings.TrimSuffix(f.Path, ext) + " (earlier"
			f.Path = plain + ")" + ext
			for n := 2; here[f.Path]; n++ {
				f.Path = fmt.Sprintf("%s %d)%s", plain, n, ext)
			}
		}
		f.Freed = true
		here[f.Path] = true
		snap.Files = append(snap.Files, f)
	}
}

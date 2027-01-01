// Package same keeps one folder the same on all of a person's computers.
//
// The box has the list of what the folder should hold (book.go). Each computer
// compares its own folder with that list and with what it held the last time
// (folder.go), so it can tell a new file here from a file deleted elsewhere.
//
// Nothing is ever lost: the content of every version goes to the person's
// backup, and a file changed in two places at once is kept twice.
package same

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io/fs"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/bclml/yourbook/src/backup"
	"github.com/bclml/yourbook/src/store"
)

const (
	bookLabel = "ownbook same folder"
	maxFiles  = 200_000
	maxBatch  = 200
)

// Entry is a file as it should be everywhere.
type Entry struct {
	File    backup.File `json:"file"`
	Rev     int64       `json:"rev"` // counts up over the whole folder
	Gone    bool        `json:"gone,omitempty"`
	Changed time.Time   `json:"changed"`
	By      string      `json:"by,omitempty"` // the computer's name
}

// News is what changed since a computer last asked.
type News struct {
	// Epoch is new each time the box starts. A computer that knew another one
	// must compare everything, as the box may have been brought back from a
	// backup since.
	Epoch   string  `json:"epoch"`
	Rev     int64   `json:"rev"`
	All     bool    `json:"all"` // Entries is the whole list
	Entries []Entry `json:"entries"`
}

// Change is something a computer wants to change. Base is the version it
// started from, or 0 for a new file.
type Change struct {
	File backup.File `json:"file"`
	Base int64       `json:"base"`
	Gone bool        `json:"gone,omitempty"`
}

// Done lists the accepted changes. What is missing was changed by another
// computer first.
type Done struct {
	Entries []Entry  `json:"entries"`
	Names   []string `json:"names,omitempty"` // names that only differ in capitals from another file
}

type bookState struct {
	Rev   int64             `json:"rev"`
	Files map[string]*Entry `json:"files"`
	// Allowed lists, by purpose, which linked computers may take part.
	Allowed map[string][]string `json:"allowed,omitempty"`
}

// Book is the box's list for one person.
type Book struct {
	file  string
	lock  store.Lock
	epoch string
	keep  func([]backup.File) error // adds the folder as it is now to the backup

	mu     sync.Mutex
	state  bookState
	small  map[string]string        // lower-case names of files that exist
	pieces map[backup.PieceID]int64 // what the files are made of
}

// OpenBook reads the list. Keep puts the whole folder in the backup.
func OpenBook(file string, lock store.Lock, keep func([]backup.File) error) (*Book, error) {
	b := &Book{file: file, lock: lock, epoch: rand.Text(), keep: keep}
	data, err := lock.Read(file, bookLabel)
	if err == nil {
		err = json.Unmarshal(data, &b.state)
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	if b.state.Files == nil {
		b.state.Files = map[string]*Entry{}
	}
	b.index()
	return b, nil
}

func (b *Book) index() { // the caller holds mu, or nobody else has b yet
	b.small, b.pieces = map[string]string{}, map[backup.PieceID]int64{}
	for name, e := range b.state.Files {
		if e.Gone {
			continue
		}
		b.small[strings.ToLower(name)] = name
		for _, id := range e.File.Pieces {
			b.pieces[id] = e.Rev
		}
	}
}

func (b *Book) save() error { // the caller holds mu
	data, err := json.Marshal(b.state)
	if err != nil {
		return err
	}
	return b.lock.Write(b.file, bookLabel, data)
}

// Allow lets a linked computer take part in something, or stops that.
func (b *Book) Allow(what, device string, on bool) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	now := []string{}
	for _, d := range b.state.Allowed[what] {
		if d != device {
			now = append(now, d)
		}
	}
	if on {
		now = append(now, device)
	}
	next := map[string][]string{what: now}
	for k, v := range b.state.Allowed {
		if k != what {
			next[k] = v
		}
	}
	old := b.state.Allowed
	b.state.Allowed = next
	if err := b.save(); err != nil {
		b.state.Allowed = old
		return err
	}
	return nil
}

// Allowed reports whether a linked computer takes part in something.
func (b *Book) Allowed(what, device string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, d := range b.state.Allowed[what] {
		if d == device {
			return true
		}
	}
	return false
}

// Holds reports whether a piece belongs to a file in the folder. A computer may
// read only those without its person signing in.
func (b *Book) Holds(id backup.PieceID) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	_, ok := b.pieces[id]
	return ok
}

// News lists what changed.
func (b *Book) News(epoch string, since int64) News {
	b.mu.Lock()
	defer b.mu.Unlock()
	n := News{Epoch: b.epoch, Rev: b.state.Rev, All: epoch != b.epoch, Entries: []Entry{}}
	for _, e := range b.state.Files {
		if n.All || e.Rev > since {
			n.Entries = append(n.Entries, *e)
		}
	}
	return n
}

// Put takes the changes of one computer.
func (b *Book) Put(ctx context.Context, by string, changes []Change) (Done, error) {
	done := Done{Entries: []Entry{}}
	if len(changes) > maxBatch {
		return done, errors.New("too many changes at once")
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	rev, before := b.state.Rev, map[string]*Entry{}
	undo := func() {
		b.state.Rev = rev
		for name, e := range before {
			if b.state.Files[name] = e; e == nil {
				delete(b.state.Files, name)
			}
		}
		b.index()
	}
	for _, c := range changes {
		name := c.File.Path
		if !goodName(name) {
			undo()
			return Done{}, errors.New("that isn't a usable file name")
		}
		now := b.state.Files[name]
		free := now == nil || now.Gone
		if c.Gone && (free || now.Rev != c.Base) || !c.Gone && !free && now.Rev != c.Base {
			continue // another computer was first
		}
		if other, taken := b.small[strings.ToLower(name)]; !c.Gone && taken && other != name {
			done.Names = append(done.Names, name)
			continue
		}
		if now == nil && len(b.state.Files) >= maxFiles {
			undo()
			return Done{}, errors.New("the folder holds too many files")
		}
		if _, noted := before[name]; !noted {
			before[name] = now
		}
		b.state.Rev++
		e := &Entry{File: c.File, Rev: b.state.Rev, Gone: c.Gone, Changed: time.Now().UTC(), By: by}
		if c.Gone {
			e.File = backup.File{Path: name, Pieces: []backup.PieceID{}}
			delete(b.small, strings.ToLower(name))
		} else {
			b.small[strings.ToLower(name)] = name
		}
		b.state.Files[name] = e
		done.Entries = append(done.Entries, *e)
	}
	if len(done.Entries) == 0 {
		return done, nil
	}
	files := []backup.File{}
	for _, e := range b.state.Files {
		if !e.Gone {
			files = append(files, e.File)
		}
	}
	// The backup checks that all content really arrived.
	err := ctx.Err()
	if err == nil {
		err = b.keep(files)
	}
	if err == nil {
		err = b.save()
	}
	if err != nil {
		undo()
		return Done{}, err
	}
	b.index()
	return done, nil
}

// goodName accepts tidy paths inside the folder only.
func goodName(name string) bool {
	return name != "" && len(name) < 2000 && path.Clean(name) == name && !strings.HasPrefix(name, "/") && name != "." && name != ".." &&
		!strings.HasPrefix(name, "../") && !strings.ContainsAny(name, "\\\x00") && !ours(path.Base(name))
}

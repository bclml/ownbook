package box

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/bclml/ownbook/src/backup"
	"github.com/bclml/ownbook/src/convert"
	"github.com/bclml/ownbook/src/home"
	"github.com/bclml/ownbook/src/media"
	"github.com/bclml/ownbook/src/same"
)

// This file is for what a person's computers do together: one folder that is
// the same on all of them, and big jobs that a stronger one does for the box.

// What a linked computer may take part in, see same.Book.
const (
	SameFolder = "folder"
	BigJobs    = "jobs"
)

const jobTime = 6 * time.Hour // then another computer may try

// SameBook is the list of the person's shared folder.
func (b *Box) SameBook() *same.Book { return b.same }

func (b *Box) openSame() (err error) {
	b.same, err = same.OpenBook(b.home.Path(home.SameFile), b.lock, func(files []backup.File) error {
		return b.AcceptBackup(backup.Snapshot{Source: "The same on all my computers", Files: files})
	})
	return err
}

// SameHost lets the computer a box runs on have the folder too.
func (b *Box) SameHost(device string) same.Host { return sameHost{b, device} }

type sameHost struct {
	box    *Box
	device string
}

func (h sameHost) Has(backup.PieceID) bool { return false }
func (h sameHost) Put(ctx context.Context, data []byte) (backup.PieceID, bool, error) {
	return h.box.PutPiece(ctx, data)
}
func (h sameHost) Get(_ context.Context, id backup.PieceID) ([]byte, error) { return h.box.Piece(id) }
func (h sameHost) News(_ context.Context, epoch string, since int64) (same.News, error) {
	if _, err := h.box.mainStore(); err != nil {
		return same.News{}, err
	}
	return h.box.same.News(epoch, since), nil
}
func (h sameHost) PutChanges(ctx context.Context, changes []same.Change) (same.Done, error) {
	return h.box.same.Put(ctx, h.device, changes)
}

// Job is a video that needs a smaller copy, which this box is too slow to make.
type Job struct {
	ID   string      `json:"id"`
	File backup.File `json:"file"`
}

type given struct {
	device string
	until  time.Time
	pieces map[backup.PieceID]bool
}

type jobs struct {
	mu    sync.Mutex
	given map[string]given
}

// NextJob gives a linked computer something to do, or nil. It may then read
// that video, and nothing else.
func (b *Box) NextJob(ctx context.Context, device string) (*Job, error) {
	if convert.Quick(ctx) {
		return nil, nil // the box is as good at it
	}
	l, err := b.Library()
	if err != nil {
		return nil, nil
	}
	store, err := b.mainStore()
	if err != nil {
		return nil, err
	}
	b.jobs.mu.Lock()
	defer b.jobs.mu.Unlock()
	if b.jobs.given == nil {
		b.jobs.given = map[string]given{}
	}
	for id, g := range b.jobs.given {
		if g.device == device || time.Now().After(g.until) {
			delete(b.jobs.given, id) // a computer that asks again has stopped with its last one
		}
	}
	for _, i := range l.Videos() {
		if i.Linked || media.ShownAs(i.Name) != "" && i.Size < bigVideo {
			continue
		}
		if _, busy := b.jobs.given[i.ID]; busy {
			continue
		}
		if _, done := b.smallerVideo(store, i.ID); done {
			continue
		}
		g := given{device, time.Now().Add(jobTime), map[backup.PieceID]bool{}}
		for _, p := range i.File().Pieces {
			g.pieces[p] = true
		}
		b.jobs.given[i.ID] = g
		return &Job{i.ID, i.File()}, nil
	}
	return nil, nil
}

// JobPiece reads part of the video that a computer is working on.
func (b *Box) JobPiece(device string, id backup.PieceID) ([]byte, error) {
	b.jobs.mu.Lock()
	ok := false
	for _, g := range b.jobs.given {
		ok = ok || g.device == device && g.pieces[id]
	}
	b.jobs.mu.Unlock()
	if !ok {
		return nil, errors.New("that isn't part of this job")
	}
	return b.Piece(id)
}

// JobDone takes the smaller copy. Without a file, it can't be made.
func (b *Box) JobDone(device, id string, f *backup.File) error {
	b.jobs.mu.Lock()
	g, ok := b.jobs.given[id]
	if ok && g.device == device {
		delete(b.jobs.given, id)
	}
	b.jobs.mu.Unlock()
	if !ok || g.device != device {
		return errors.New("another computer does this now")
	}
	i, store, err := b.item(id)
	if err != nil {
		return err
	}
	if f != nil {
		f.Path, f.About = id+".mp4", nil
		if !store.Complete(*f) {
			return errors.New("the smaller copy did not arrive completely")
		}
	}
	return b.noteSmaller(store, i, f)
}

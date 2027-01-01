package box

import (
	"context"
	"errors"
	"path/filepath"

	"github.com/bclml/yourbook/src/older"
)

// CopyOld copies another program's backup to another drive, and checks it.
func (b *Box) CopyOld(ctx context.Context, from, into string) error {
	if !filepath.IsAbs(into) {
		return errors.New("choose a drive")
	}
	if !b.oldLock.TryLock() {
		return errors.New("another old backup is being copied")
	}
	defer b.oldLock.Unlock()
	tell := func(p older.Progress) {
		b.mu.Lock()
		b.oldCopy = p
		b.mu.Unlock()
	}
	tell(older.Progress{All: 1})
	err := older.Copy(ctx, from, into, tell)
	if err != nil {
		tell(older.Progress{Problem: err.Error()})
	}
	return err
}

// OldCopy is how the last copy of an old backup went.
func (b *Box) OldCopy() older.Progress {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.oldCopy
}

// ReadOld brings the files of another program's backup into the library.
func (b *Box) ReadOld(ctx context.Context, kind, from string) error {
	return b.exclusive(func() error {
		store, err := b.mainStore()
		if err != nil {
			return err
		}
		snap, err := older.Read(ctx, kind, from, store)
		if err != nil {
			return err
		}
		if len(snap.Files) == 0 {
			return errors.New("no files were found in that backup")
		}
		_, err = store.Save(snap)
		return err
	})
}

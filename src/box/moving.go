package box

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/bclml/yourbook/src/backup"
)

// Moving a backup to another folder. On the same drive the folder is simply
// renamed. To another drive, everything is copied beside the new place and read
// back first. Only then does the box switch over, and only after that is the
// old copy removed. So at every moment there is one whole backup, and a move
// that was interrupted goes on after a restart.

// Move is what the page shows about it.
type Move struct {
	To      string `json:"to"`
	Problem string `json:"problem"` // why it didn't work yet
}

const (
	// unfinishedMove marks a folder that isn't a whole backup yet.
	unfinishedMove = " (moving)"
	renameTries    = 5
)

// MoveBackup asks for the backup to be moved to a folder that is empty or
// doesn't exist. It starts at once, or when the running backup is done.
func (b *Box) MoveBackup(dir string) error {
	if !filepath.IsAbs(dir) {
		return errors.New("the new backup folder must be a full path")
	}
	dir = filepath.Clean(dir)
	b.mu.Lock()
	plan := b.settings.Backup
	b.mu.Unlock()
	if plan.Store == "" {
		return errors.New("no backup drive chosen")
	}
	if dir != filepath.Clean(plan.Store) {
		if within(dir, plan.Store) || within(plan.Store, dir) {
			return errors.New("the new folder can't be inside the backup that is there now; choose one beside it")
		}
		if plan.Second != "" && (within(dir, plan.Second) || within(plan.Second, dir)) {
			return errors.New("the second copy is there already; choose another folder")
		}
		for _, folder := range plan.Folders {
			if within(dir, folder) || within(folder, dir) {
				return fmt.Errorf("%s is backed up itself, so the backup can't be there", folder)
			}
		}
		if entries, err := os.ReadDir(dir); err == nil && len(entries) > 0 {
			return fmt.Errorf("%s is not empty", dir)
		}
		if err := os.MkdirAll(filepath.Dir(dir), 0o700); err != nil {
			return err
		}
	} else {
		dir = "" // it stays
	}
	err := b.change(func(s *settings) error { s.Moving = dir; return nil })
	b.mu.Lock()
	b.moveProblem = ""
	b.mu.Unlock()
	select {
	case b.moveNow <- struct{}{}:
	default:
	}
	return err
}

func within(path, parent string) bool {
	rel, err := filepath.Rel(filepath.Clean(parent), filepath.Clean(path))
	return err == nil && filepath.IsLocal(rel)
}

// moveIfAsked does what is left of a move.
func (b *Box) moveIfAsked(ctx context.Context) {
	b.mu.Lock()
	to, leftover := b.settings.Moving, b.settings.Leftover
	b.mu.Unlock()
	if to == "" && leftover == "" {
		return
	}
	err := b.exclusive(func() error {
		if to != "" {
			if err := b.move(ctx); err != nil {
				return err
			}
		}
		return b.discardOld()
	})
	if err != nil && ctx.Err() == nil {
		b.log.Warn("move the backup", "error", err)
	}
	b.mu.Lock()
	b.moveProblem = ""
	if err != nil {
		b.moveProblem = err.Error()
	}
	b.mu.Unlock()
}

func (b *Box) move(ctx context.Context) error {
	b.mu.Lock()
	from, to := b.settings.Backup.Store, b.settings.Moving
	b.mu.Unlock()
	if !backup.Exists(from) && backup.Exists(to) { // it stopped right after the rename
		if _, err := b.home.Open(to); err != nil {
			return err
		}
		return b.moved(to, "")
	}
	old, err := b.home.Open(from)
	if err != nil {
		return fmt.Errorf("the backup can't be reached now: %w", err)
	}
	partly := to + unfinishedMove
	if !backup.Exists(partly) {
		for try := 0; try < renameTries; try++ {
			if err = b.renameBackup(from, to); err == nil {
				return nil
			}
			if filepath.VolumeName(from) != filepath.VolumeName(to) || errors.Is(err, syscall.EXDEV) {
				break // another drive
			}
			select { // perhaps someone is watching a video from it
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(time.Second):
			}
		}
	}

	fresh, err := b.home.OpenOrCreate(partly)
	if err != nil {
		return err
	}
	pieces, bytes, err := old.Missing(fresh)
	if err != nil {
		return err
	}
	meter := &backup.Meter{}
	meter.Planned(pieces, bytes)
	b.mu.Lock()
	b.meter = meter
	b.mu.Unlock()
	if _, err := old.CopyAll(ctx, fresh, meter); err != nil {
		return err
	}
	left, err := fresh.Check(ctx)
	if err == nil && len(left) > 0 {
		left, err = fresh.Repair(ctx, old)
	}
	if err != nil {
		return err
	}

	// What arrived meanwhile. Nothing can be added until the box has switched.
	b.stopStoring()
	defer b.storing.Unlock()
	if _, err := old.CopyAll(ctx, fresh, nil); err != nil {
		return err
	}
	if err := b.home.Pack(fresh); err != nil {
		return err
	}
	if err := rename(partly, to); err != nil {
		return err
	}
	if len(left) > 0 { // some of the old one was damaged, so it stays
		return b.moved(to, "")
	}
	return b.moved(to, from)
}

// stopStoring waits for a moment when nothing is being added to the backup.
// Waiting in the usual way would hold up others behind one slow friend.
func (b *Box) stopStoring() {
	for range 3000 {
		if b.storing.TryLock() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	b.storing.Lock()
}

func (b *Box) renameBackup(from, to string) error {
	b.stopStoring()
	defer b.storing.Unlock()
	if err := rename(from, to); err != nil {
		return err
	}
	return b.moved(to, "")
}

// rename never replaces a folder that has something in it.
func rename(from, to string) error {
	if err := os.Remove(to); err != nil && !os.IsNotExist(err) {
		return err
	}
	return os.Rename(from, to)
}

// moved remembers the new place. Leftover is an old copy to remove.
func (b *Box) moved(to, leftover string) error {
	return b.change(func(s *settings) error {
		s.Backup.Store, s.Moving, s.Leftover = to, "", leftover
		return nil
	})
}

// discardOld removes the old copy once the new one is in use and opens.
func (b *Box) discardOld() error {
	b.mu.Lock()
	dir, now := b.settings.Leftover, b.settings.Backup.Store
	b.mu.Unlock()
	if dir == "" {
		return nil
	}
	if a, err := os.Stat(dir); err == nil {
		if c, err := os.Stat(now); err != nil || os.SameFile(a, c) {
			return errors.New("the old backup folder is in use")
		}
	}
	if _, err := b.home.Open(now); err != nil {
		return err
	}
	if v := filepath.VolumeName(dir); v != "" {
		if _, err := os.Stat(v + string(filepath.Separator)); err != nil {
			return nil // that drive is away; later
		}
	}
	if err := backup.Discard(dir); err != nil {
		return err
	}
	return b.change(func(s *settings) error { s.Leftover = ""; return nil })
}

package house

import (
	"errors"
	"os"
	"path/filepath"

	"github.com/bclml/yourbook/src/box"
	"github.com/bclml/yourbook/src/places"
)

// Everyone's backups can be kept in one folder, where each person has a folder
// with their own name. Each is still locked with its owner's own key.

// Folder is that folder, or "" if it was never chosen.
func (h *House) Folder() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.list.Folder
}

// PlaceIn is where a new person's backup goes inside a folder.
func (h *House) PlaceIn(folder, name string) string {
	return places.Inside(folder, name, h.promised())
}

// promised lists the folders that people's backups are still moving to.
func (h *House) promised() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := []string{}
	for _, p := range h.list.People {
		if p.MoveTo != "" {
			out = append(out, p.MoveTo)
		}
	}
	return out
}

// FirstFolder remembers the folder that the first person chose.
func (h *House) FirstFolder(folder string) error {
	return h.change(func(l *list) error {
		if l.Folder == "" && len(l.People) == 1 {
			l.Folder = filepath.Clean(folder)
		}
		return nil
	})
}

// SetFolder chooses the folder for everyone's backups, and brings the backups
// that exist to it. Someone who isn't signed in follows when they are.
func (h *House) SetFolder(by, folder string) error {
	if !filepath.IsAbs(folder) {
		return errors.New("choose a folder")
	}
	folder = filepath.Clean(folder)
	h.changing.Lock()
	defer h.changing.Unlock()
	if err := h.mayRun(by); err != nil {
		return err
	}
	if err := writable(folder); err != nil {
		return err
	}
	again := folder == h.Folder()
	taken, moves := []string{}, map[string]string{}
	for _, p := range h.People() {
		b, err := h.Box(p.ID)
		if p.Moved || err != nil && again {
			continue // gone, or there already
		}
		if err == nil {
			if now := b.Status().Plan.Store; now == "" || filepath.Dir(now) == folder {
				continue
			}
		}
		to := places.Inside(folder, p.Name, taken)
		taken = append(taken, to)
		if p.ID == by {
			// Whoever asks hears at once if it can't work, before anything changes.
			if err := b.MoveBackup(to); err != nil {
				return err
			}
			continue
		}
		moves[p.ID] = to
	}
	err := h.change(func(l *list) error {
		l.Folder = folder
		for i, p := range l.People {
			if to, ok := moves[p.ID]; ok {
				l.People[i].MoveTo = to
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	var errs []error
	for _, p := range h.People() {
		if b, err := h.Box(p.ID); err == nil {
			errs = append(errs, h.follow(p, b))
		}
	}
	return errors.Join(errs...)
}

// follow moves a person's backup to where the others are.
func (h *House) follow(p Person, b *box.Box) error {
	if p.MoveTo == "" {
		return nil
	}
	if now := b.Status().Plan.Store; now != "" && filepath.Dir(now) != filepath.Dir(p.MoveTo) {
		if err := b.MoveBackup(p.MoveTo); err != nil {
			return err
		}
	}
	return h.change(func(l *list) error { return l.set(p.ID, func(p *Person) { p.MoveTo = "" }) })
}

func (h *House) mayRun(id string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.list.runner(id)
}

// writable makes the folder if needed, and tries to write in it.
func writable(folder string) error {
	if err := os.MkdirAll(folder, 0o700); err != nil {
		return errors.New("YourBook can't make that folder; choose another one")
	}
	f, err := os.CreateTemp(folder, ".yourbook-*")
	if err != nil {
		return errors.New("YourBook can't write in that folder; choose another one")
	}
	return errors.Join(f.Close(), os.Remove(f.Name()))
}

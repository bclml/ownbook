package box

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"sync"

	"github.com/bclml/ownbook/src/archive"
	"github.com/bclml/ownbook/src/backup"
	"github.com/bclml/ownbook/src/library"
	"github.com/bclml/ownbook/src/media"
	"github.com/bclml/ownbook/src/talk"
)

// shelf remembers the library until there is a new backup.
type shelf struct {
	mu      sync.Mutex
	dir     string
	sources map[string]source // by snapshot, which never changes
	built   string
	library *library.Library
}

type source struct{ device, folder, site string }

// Library is everything in this person's newest backups and imports.
func (b *Box) Library() (*library.Library, error) {
	store, err := b.mainStore()
	if err != nil {
		return nil, err
	}
	b.shelf.mu.Lock()
	defer b.shelf.mu.Unlock()
	return b.shelf.open(store)
}

func (s *shelf) open(store *backup.Store) (*library.Library, error) {
	if s.dir != store.Dir() {
		s.dir, s.sources, s.library = store.Dir(), map[string]source{}, nil
	}
	ids, err := store.IDs()
	if err != nil {
		return nil, err
	}
	newest := map[source]string{}
	for _, id := range ids { // oldest first
		src, known := s.sources[id]
		if !known {
			snap, err := store.Snapshot(id)
			if err != nil {
				continue // the backup check reports it; the rest still shows
			}
			src = source{snap.Device, snap.Source, ""}
			if snap.Import != "" {
				src = source{"", id, snap.Import} // imports add up
			}
			s.sources[id] = src
		}
		newest[src] = id
	}
	wanted := []string{}
	for _, id := range ids {
		if src, ok := s.sources[id]; ok && newest[src] == id {
			wanted = append(wanted, id)
		}
	}
	key := strings.Join(wanted, " ")
	if s.library != nil && s.built == key {
		return s.library, nil
	}
	snaps := []backup.Snapshot{}
	for _, id := range wanted {
		snap, err := store.Snapshot(id)
		if err != nil {
			continue
		}
		snaps = append(snaps, snap)
	}
	s.library, s.built = library.Build(snaps), key
	return s.library, nil
}

func (b *Box) item(id string) (*library.Item, *backup.Store, error) {
	l, err := b.Library()
	if err != nil {
		return nil, nil, err
	}
	i, ok := l.Item(id)
	if !ok {
		return nil, nil, errors.New("this is not in your library")
	}
	store, err := b.mainStore()
	return i, store, err
}

// OpenItem reads something in the library.
func (b *Box) OpenItem(id string) (*library.Item, *backup.Reader, error) {
	i, store, err := b.item(id)
	if err != nil {
		return nil, nil, err
	}
	return i, store.Open(i.File()), nil
}

// SmallPicture returns a small version of a photo.
func (b *Box) SmallPicture(id string) ([]byte, error) {
	i, store, err := b.item(id)
	if err != nil {
		return nil, err
	}
	if i.Kind != media.Photo {
		return nil, media.ErrCannotDraw
	}
	return store.Cached("small/"+id, func() ([]byte, error) { return media.Small(store.Open(i.File())) })
}

// forFriends opens a photo or video as friends may see it: without the place
// and other notes the camera left in it, and photos in a smaller size.
func (b *Box) forFriends(id string) (io.ReadSeeker, error) {
	i, store, err := b.item(id)
	if err != nil {
		return nil, err
	}
	switch i.Kind {
	case media.Photo:
		data, err := store.Cached("friends/"+id, func() ([]byte, error) { return media.ForFriends(store.Open(i.File())) })
		return bytes.NewReader(data), err
	case media.Video:
		return media.MovieForFriends(store.Open(i.File()), i.Size)
	}
	return nil, errors.New("only photos and videos can be shared")
}

// Publish posts to friends, with photos and videos from this person's library.
func (b *Box) Publish(body string, items []string) (talk.Post, error) {
	kinds := []talk.Medium{}
	for _, id := range items {
		i, _, err := b.item(id)
		if err == nil {
			_, err = b.forFriends(id)
		}
		if err != nil {
			return talk.Post{}, err
		}
		kinds = append(kinds, talk.Medium(i.Kind))
	}
	return b.talk.Publish(strings.TrimSpace(body), kinds, items)
}

// Import brings in an archive from another site.
func (b *Box) Import(ctx context.Context, paths []string) (archive.Report, error) {
	var report archive.Report
	err := b.exclusive(func() error {
		store, err := b.mainStore()
		if err != nil {
			return err
		}
		snap, r, err := archive.Read(ctx, paths, store)
		report = r
		if err != nil {
			return err
		}
		_, err = store.Save(snap)
		return err
	})
	return report, err
}

// StartImport checks that an import can start, runs it with run, and keeps the
// outcome for the owner to see.
func (b *Box) StartImport(ctx context.Context, paths []string, run func(func())) error {
	if len(paths) == 0 {
		return errors.New("choose an archive first")
	}
	if b.Status().Busy {
		return errors.New("a backup or restore is already running")
	}
	run(func() {
		report, err := b.Import(ctx, paths)
		b.mu.Lock()
		defer b.mu.Unlock()
		b.imported = &ImportResult{Report: report}
		if err != nil {
			b.imported.Error = err.Error()
		}
	})
	return nil
}

// ImportResult is how the last import went.
type ImportResult struct {
	archive.Report
	Error string `json:"error,omitempty"`
}

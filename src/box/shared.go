package box

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/bclml/yourbook/src/albums"
	"github.com/bclml/yourbook/src/backup"
	"github.com/bclml/yourbook/src/media"
)

// AlbumKeys are the shared albums this person can open.
func (b *Box) AlbumKeys() []albums.Key {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Clone(b.settings.Albums)
}

// KeepAlbumKey remembers how to open an album.
func (b *Box) KeepAlbumKey(k albums.Key) error {
	return b.change(func(s *settings) error {
		s.Albums = slices.DeleteFunc(slices.Clone(s.Albums), func(o albums.Key) bool { return o.ID == k.ID })
		s.Albums = append(s.Albums, k)
		return nil
	})
}

// DropAlbumKey forgets an album.
func (b *Box) DropAlbumKey(id string) error {
	return b.change(func(s *settings) error {
		s.Albums = slices.DeleteFunc(slices.Clone(s.Albums), func(o albums.Key) bool { return o.ID == id })
		return nil
	})
}

// AlbumPlace is where this person's new albums go: beside their backup, never
// inside it.
func (b *Box) AlbumPlace() (string, error) {
	store, err := b.mainStore()
	if err != nil {
		return "", err
	}
	return filepath.Dir(store.Dir()), nil
}

// AddToAlbum copies something from the library into an album. What a young
// person adds is smaller, without the place, and only for looking at.
func (b *Box) AddToAlbum(ctx context.Context, a *albums.Album, by, id string) error {
	i, _, err := b.item(id)
	if err != nil {
		return err
	}
	out := albums.Item{Name: i.Name, Kind: i.Kind, Date: i.Date, By: by}
	var in io.ReadSeekCloser
	if out.ViewOnly = b.isYoung(); out.ViewOnly {
		in, err = b.forFriends(id)
	} else {
		in, err = b.justAsItIs(id)
	}
	if err != nil {
		return err
	}
	defer in.Close()
	return a.Add(ctx, out, in)
}

// KeepAlbum copies a shared album into this person's own library, for example
// before they move out. It returns how many items can't be copied, because a
// young person added them.
func (b *Box) KeepAlbum(ctx context.Context, a *albums.Album, by string) (left int, err error) {
	name, items, err := a.Items(by)
	if err != nil {
		return 0, err
	}
	return left, b.exclusive(func() error {
		store, err := b.mainStore()
		if err != nil {
			return err
		}
		snap := backup.Snapshot{Source: "album", Import: "Shared album", Time: time.Now().UTC()}
		used := map[string]bool{}
		for _, i := range items {
			if i.ViewOnly && i.By != by {
				left++
				continue
			}
			_, in, err := a.Read(by, i.ID)
			if err != nil {
				return err
			}
			f := backup.File{Path: i.File.Path, Size: i.File.Size, Modified: i.File.Modified, About: &backup.About{Albums: []string{name}}}
			if i.Kind == media.Photo || i.Kind == media.Video {
				f.Taken = i.Date
			}
			if used[f.Path] {
				f.Path = i.ID + "/" + f.Path
			}
			used[f.Path] = true
			if _, err := backup.Fill(ctx, &f, in, store); err != nil {
				return fmt.Errorf("%s: %w", i.Name, err)
			}
			snap.Files = append(snap.Files, f)
		}
		if len(snap.Files) == 0 {
			return errors.New("there is nothing to copy")
		}
		_, err = store.Save(snap)
		return err
	})
}

// usage is how much of the box a person's own backup takes.
type usage struct {
	mu    sync.Mutex
	dir   string
	at    time.Time
	bytes int64
}

const countAgain = 12 * time.Hour

// Space is how much room a person uses, and may use.
type Space struct {
	Used  int64 `json:"used"`
	Limit int64 `json:"limit"` // 0 for no limit
}

func (b *Box) limit() int64 {
	if b.opts.Limit == nil {
		return 0
	}
	return b.opts.Limit()
}

// watchSpace makes a store refuse new content when its owner's room is used up.
// Old backups stay, and nothing is ever deleted to make room.
func (b *Box) watchSpace(s *backup.Store) *backup.Store {
	s.Before = func(n int) error {
		limit := b.limit()
		if limit <= 0 {
			return nil
		}
		used, err := b.space.count(s)
		if err != nil {
			return err
		}
		if used+int64(n) > limit {
			return fmt.Errorf("your %d GB on this box are used up; whoever runs the box can give you more", limit>>30)
		}
		b.space.add(int64(n))
		return nil
	}
	return s
}

// Space counts what is used. The first time can take a while.
func (b *Box) Space() (Space, error) {
	s, err := b.mainStore()
	if err != nil {
		return Space{}, err
	}
	used, err := b.space.count(s)
	return Space{used, b.limit()}, err
}

func (u *usage) add(n int64) {
	u.mu.Lock()
	u.bytes += n
	u.mu.Unlock()
}

func (u *usage) count(s *backup.Store) (int64, error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.dir != s.Dir() || time.Since(u.at) > countAgain {
		n, err := s.Size()
		if err != nil {
			return 0, err
		}
		u.dir, u.at, u.bytes = s.Dir(), time.Now(), n
	}
	return u.bytes, nil
}

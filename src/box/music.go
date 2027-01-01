package box

import (
	"errors"
	"io"
	"path"
	"strings"

	"github.com/bclml/yourbook/src/media"
	"github.com/bclml/yourbook/src/music"
)

// Music is this person's playlists.
func (b *Box) Music() *music.Service { return b.music }

// track finds music in the library.
func (b *Box) track(id string) (music.Track, func() (io.ReadSeekCloser, error), error) {
	i, store, err := b.item(id)
	if err != nil {
		return music.Track{}, nil, err
	}
	if i.Kind != media.Music {
		return music.Track{}, nil, errors.New("that is not music")
	}
	t := music.Track{ID: id, Title: strings.TrimSuffix(i.Name, path.Ext(i.Name))}
	if s := i.Song; s != nil {
		t.Artist, t.Album = s.Artist, s.Album
		if s.Title != "" {
			t.Title = s.Title
		}
	}
	return t, func() (io.ReadSeekCloser, error) { return b.open(i, store) }, nil
}

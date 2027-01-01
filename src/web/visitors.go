package web

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"slices"

	"github.com/bclml/yourbook/src/box"
	"github.com/bclml/yourbook/src/library"
	"github.com/bclml/yourbook/src/media"
	"github.com/bclml/yourbook/src/smart"
	"github.com/bclml/yourbook/src/visitors"
)

// household gives guests what whoever runs the box chose. See package visitors.
type household struct {
	s      *Server
	things *smart.Home
}

var errAsleep = errors.New("whoever lives here has to sign in to YourBook first")

func (h household) box() (*box.Box, error) {
	for _, p := range h.s.house.People() {
		if p.Runner {
			if b, err := h.s.house.Box(p.ID); err == nil {
				return b, nil
			}
		}
	}
	return nil, errAsleep
}

func (h household) Ready() bool { _, err := h.box(); return err == nil }

func (h household) find(q library.Query) ([]visitors.File, int, error) {
	b, err := h.box()
	if err != nil {
		return nil, 0, err
	}
	l, err := b.Library()
	if err != nil {
		return nil, 0, err
	}
	a, out := l.Find(q), []visitors.File{}
	for _, i := range a.Items {
		f := visitors.File{ID: i.ID, Name: i.Name, Kind: string(i.Kind)}
		if i.Song != nil && i.Song.Title != "" {
			f.Name = i.Song.Title
			if i.Song.Artist != "" {
				f.Name += ", " + i.Song.Artist
			}
		}
		if i.Kind == media.Photo || i.Kind == media.Video || i.Kind == media.Music {
			out = append(out, f) // and never a document that is in an album
		}
	}
	return out, a.Total, nil
}

// heaps can be chosen like albums. Many people have no albums, and anyone can add
// photos by hand. A whole phone or computer can't be chosen, on purpose.
var heaps = []string{box.ByHand, box.ByGuests}

func (h household) Album(name string, skip, limit int) ([]visitors.File, int, error) {
	q := library.Query{Album: name, Skip: skip, Limit: limit}
	if slices.Contains(heaps, name) {
		q.Album, q.From = "", name
	}
	return h.find(q)
}

func (h household) Music(words string, skip, limit int) ([]visitors.File, int, error) {
	return h.find(library.Query{Kind: string(media.Music), Words: words, Skip: skip, Limit: limit})
}

// allowed checks every single file again, as anyone can write an address.
func (h household) allowed(id string, can visitors.Can) (*box.Box, *library.Item, error) {
	b, err := h.box()
	if err != nil {
		return nil, nil, err
	}
	l, err := b.Library()
	if err != nil {
		return nil, nil, err
	}
	i, ok := l.Item(id)
	if !ok {
		return nil, nil, errors.New("there is no such thing")
	}
	shown := slices.ContainsFunc(can.Albums, func(a string) bool {
		if slices.Contains(heaps, a) {
			return slices.Contains(i.From, a)
		}
		return slices.Contains(i.Albums, a)
	})
	if shown && (i.Kind == media.Photo || i.Kind == media.Video || i.Kind == media.Music) || can.Music && i.Kind == media.Music {
		return b, i, nil
	}
	return nil, nil, errors.New("that isn't for guests")
}

func (h household) Open(id string, can visitors.Can) (visitors.File, io.ReadSeekCloser, error) {
	b, i, err := h.allowed(id, can)
	if err != nil {
		return visitors.File{}, nil, err
	}
	in, err := b.ForGuests(id)
	return visitors.File{ID: id, Name: i.Name, Kind: string(i.Kind)}, in, err
}

func (h household) Small(id string, can visitors.Can) ([]byte, error) {
	b, _, err := h.allowed(id, can)
	if err != nil {
		return nil, err
	}
	return b.SmallPicture(id)
}

func (h household) Things() []visitors.Thing {
	things, _ := h.things.List()
	out := []visitors.Thing{}
	for _, t := range things {
		if !t.Hidden {
			out = append(out, visitors.Thing{ID: t.ID, Name: t.Name})
		}
	}
	return out
}

func (h household) Switch(ctx context.Context, id string, on bool) error {
	return h.things.Switch(ctx, []smart.Do{{ID: id, On: on}})
}

func (h household) Keep(ctx context.Context, name string, in io.Reader) error {
	b, err := h.box()
	if err != nil {
		return err
	}
	return b.FromGuests(ctx, name, in)
}

type guestPage struct {
	visitors.State
	Things []smart.Thing `json:"things"` // to choose from
}

type guestChoice struct {
	On  bool         `json:"on"`
	Can visitors.Can `json:"can"`
}

func (s *Server) visiting(mux *http.ServeMux, things *smart.Home) error {
	host, _, err := net.SplitHostPort(s.homeListen)
	if err != nil {
		host = ""
	}
	if s.guests, err = visitors.Open(filepath.Join(s.house.Root(), "visitors.json"), host, household{s, things}); err != nil {
		return err
	}
	only := errors.New("only the person who runs this box can do that")
	act(s, mux, "visitors", func(ctx context.Context, _ *box.Box, _ none) (guestPage, error) {
		if !s.runner(ctx) {
			return guestPage{}, only
		}
		all, _ := things.List()
		return guestPage{s.guests.State(), all}, nil
	})
	act(s, mux, "visitors-set", func(ctx context.Context, _ *box.Box, in guestChoice) (none, error) {
		if !s.runner(ctx) {
			return none{}, only
		}
		return none{}, s.guests.Set(in.On, in.Can)
	})
	return nil
}

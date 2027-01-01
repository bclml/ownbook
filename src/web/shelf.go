package web

import (
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/bclml/yourbook/src/books"
	"github.com/bclml/yourbook/src/box"
	"github.com/bclml/yourbook/src/maps"
)

const (
	bookPath   = "/api/book/"
	bookPolicy = "sandbox allow-same-origin allow-popups; default-src 'none'; img-src 'self' data:; style-src 'self' 'unsafe-inline'; font-src 'self' data:; media-src 'self'; form-action 'none'; base-uri 'none'; frame-ancestors 'none'"
)

type shelfRequest struct {
	Words  string     `json:"words"`
	Near   [2]float64 `json:"near"`
	Name   string     `json:"name"`
	Box    maps.Box   `json:"box"`
	Detail int        `json:"detail"`
	ID     string     `json:"id"`
	Path   string     `json:"path"`
}

type mapsState struct {
	Maps   []maps.Map    `json:"maps"`
	Now    maps.Progress `json:"now"`
	Folder string        `json:"folder,omitempty"`
	May    bool          `json:"may"` // change what is there
}

type booksState struct {
	Books  []books.Book `json:"books"`
	Folder string       `json:"folder,omitempty"`
	May    bool         `json:"may"`
}

// shelf adds maps and books, which everyone in the house shares.
func (s *Server) shelf(mux *http.ServeMux) {
	mapsDir, booksDir := filepath.Join(s.house.Root(), "maps"), filepath.Join(s.house.Root(), "books")
	s.maps, s.books = maps.Open(mapsDir), books.Open(booksDir)
	runs := func(ctx context.Context) error {
		if !s.runner(ctx) {
			return errors.New("only the person who runs this box can do that")
		}
		return nil
	}
	act(s, mux, "maps", func(ctx context.Context, _ *box.Box, _ none) (mapsState, error) {
		s.maps.Look()
		all, now := s.maps.List()
		out := mapsState{Maps: all, Now: now, May: s.runner(ctx)}
		if out.May && !s.elsewhere(ctx) {
			out.Folder = mapsDir
		}
		return out, nil
	})
	act(s, mux, "maps-find", func(_ context.Context, _ *box.Box, in shelfRequest) ([]maps.Spot, error) {
		return s.maps.Find(in.Words, in.Near), nil
	})
	act(s, mux, "maps-count", func(_ context.Context, _ *box.Box, in shelfRequest) (int, error) {
		return s.maps.Tiles(in.Box, in.Detail)
	})
	act(s, mux, "maps-fetch", func(ctx context.Context, _ *box.Box, in shelfRequest) (none, error) {
		if err := runs(ctx); err != nil {
			return none{}, err
		}
		return none{}, s.maps.Fetch(s.ctx, in.Name, in.Box, in.Detail)
	})
	act(s, mux, "maps-stop", func(ctx context.Context, _ *box.Box, _ none) (none, error) {
		if err := runs(ctx); err != nil {
			return none{}, err
		}
		s.maps.Stop()
		return none{}, nil
	})
	act(s, mux, "maps-drop", func(ctx context.Context, _ *box.Box, in shelfRequest) (none, error) {
		if err := runs(ctx); err != nil {
			return none{}, err
		}
		return none{}, s.maps.Drop(in.ID)
	})
	s.reads(mux, "maps-tile", func(_ *box.Box, w http.ResponseWriter, r *http.Request) error {
		at := [3]uint32{}
		for i, name := range []string{"z", "x", "y"} {
			n, err := strconv.ParseUint(r.URL.Query().Get(name), 10, 32)
			if err != nil {
				return errors.New("no such place")
			}
			at[i] = uint32(n)
		}
		data, err := s.maps.Tile(at[0], at[1], at[2])
		if err != nil {
			return err
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		if len(data) > 0 { // a place without a map may have one soon
			w.Header().Set("Cache-Control", "private, max-age=3600")
		}
		_, _ = w.Write(data) // the reader may be gone
		return nil
	})

	act(s, mux, "books", func(ctx context.Context, _ *box.Box, _ none) (booksState, error) {
		s.books.Look()
		out := booksState{Books: s.books.List(), May: s.runner(ctx) && !s.elsewhere(ctx)}
		for i := range out.Books {
			if !out.May {
				out.Books[i].Path = ""
			}
		}
		if out.May {
			out.Folder = booksDir
		}
		return out, nil
	})
	act(s, mux, "books-find", func(_ context.Context, _ *box.Box, in shelfRequest) ([]books.Found, error) {
		return s.books.Find(in.Words), nil
	})
	act(s, mux, "books-add", func(ctx context.Context, _ *box.Box, in shelfRequest) (none, error) {
		if err := runs(ctx); err != nil {
			return none{}, err
		}
		return none{}, s.books.Add(in.Path)
	})
	act(s, mux, "books-remove", func(ctx context.Context, _ *box.Box, in shelfRequest) (none, error) {
		if err := runs(ctx); err != nil {
			return none{}, err
		}
		return none{}, s.books.Remove(in.ID)
	})
	s.reads(mux, "book/{id}/{page...}", func(_ *box.Box, w http.ResponseWriter, r *http.Request) error {
		kind, in, err := s.books.Page(r.PathValue("id"), r.PathValue("page"))
		if err != nil {
			return err
		}
		// Books are made by others: their scripts never run here.
		if strings.Contains(kind, "javascript") || strings.Contains(kind, "wasm") {
			return errors.New("scripts are left out")
		}
		w.Header().Set("Content-Security-Policy", bookPolicy)
		w.Header().Set("Content-Type", kind)
		w.Header().Set("Cache-Control", "private, max-age=3600")
		http.ServeContent(w, r, "", time.Time{}, in)
		return nil
	})
}

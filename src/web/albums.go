package web

import (
	"context"
	"errors"
	"mime"
	"net/http"
	"time"

	"github.com/bclml/yourbook/src/albums"
	"github.com/bclml/yourbook/src/box"
	"github.com/bclml/yourbook/src/media"
)

type albumRequest struct {
	Album  string   `json:"album"`
	Name   string   `json:"name"`
	People []string `json:"people"`
	Who    string   `json:"who"`
	Items  []string `json:"items"`
	Body   string   `json:"body"`
}

type housemate struct {
	ID string `json:"id"`
	GB int    `json:"gb"`
	On bool   `json:"on"`
}

// albums adds what the people on this box share with each other, and what
// whoever runs it can decide.
func (s *Server) albums(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/albums", func(w http.ResponseWriter, r *http.Request) {
		all, err := s.house.Albums(signedIn(r.Context()))
		if err != nil {
			answer(w, http.StatusUnprocessableEntity, map[string]string{"error": err.Error()})
			return
		}
		answer(w, http.StatusOK, all)
	})
	mux.HandleFunc("GET /api/space", func(w http.ResponseWriter, r *http.Request) {
		b, err := s.house.Box(signedIn(r.Context()))
		var space box.Space
		if err == nil {
			space, err = b.Space()
		}
		if err != nil {
			answer(w, http.StatusUnprocessableEntity, map[string]string{"error": err.Error()})
			return
		}
		answer(w, http.StatusOK, space)
	})
	mux.HandleFunc("GET /api/album/small", func(w http.ResponseWriter, r *http.Request) {
		me, q := signedIn(r.Context()), r.URL.Query()
		a, _, err := s.house.Album(me, q.Get("album"))
		var data []byte
		if err == nil {
			data, err = a.Small(me, q.Get("id"))
		}
		if err != nil {
			answer(w, http.StatusUnprocessableEntity, map[string]string{"error": err.Error()})
			return
		}
		w.Header().Set("Content-Type", "image/jpeg")
		w.Write(data)
	})
	mux.HandleFunc("GET /api/album/file", func(w http.ResponseWriter, r *http.Request) {
		me, q := signedIn(r.Context()), r.URL.Query()
		a, _, err := s.house.Album(me, q.Get("album"))
		if err != nil {
			answer(w, http.StatusUnprocessableEntity, map[string]string{"error": err.Error()})
			return
		}
		i, content, err := a.Read(me, q.Get("id"))
		how, kind := "inline", media.ShownAs(i.Name)
		if err == nil && i.ViewOnly {
			if i.Kind == media.Photo {
				kind = "image/jpeg" // it was drawn again when it was added
			}
			if i.By != me && (q.Has("save") || kind == "") {
				err = errors.New("this is only for looking at")
			}
		}
		if err != nil {
			answer(w, http.StatusUnprocessableEntity, map[string]string{"error": err.Error()})
			return
		}
		if kind == "" || q.Has("save") {
			how = "attachment"
		}
		if kind == "" {
			kind = "application/octet-stream"
		}
		w.Header().Set("Content-Type", kind)
		w.Header().Set("Content-Disposition", mime.FormatMediaType(how, map[string]string{"filename": i.Name}))
		http.ServeContent(w, r, "", time.Time{}, content)
	})
	act(s, mux, "album-new", func(ctx context.Context, _ *box.Box, in albumRequest) (named, error) {
		id, err := s.house.NewAlbum(signedIn(ctx), in.Name)
		return named{id}, err
	})
	act(s, mux, "album-keep", func(ctx context.Context, b *box.Box, in albumRequest) (map[string]int, error) {
		me := signedIn(ctx)
		a, _, err := s.house.Album(me, in.Album)
		if err != nil {
			return nil, err
		}
		left, err := b.KeepAlbum(ctx, a, me)
		return map[string]int{"left": left}, err
	})
	for path, do := range map[string]func(context.Context, string, albumRequest) error{
		"album-people": func(_ context.Context, me string, in albumRequest) error {
			return s.house.LetIn(me, in.Album, in.People)
		},
		"album-leave": func(_ context.Context, me string, in albumRequest) error {
			return s.house.LeaveAlbum(me, in.Album, in.Who)
		},
		"album-add": func(ctx context.Context, me string, in albumRequest) error {
			a, b, err := s.house.Album(me, in.Album)
			for _, id := range in.Items {
				if err != nil {
					break
				}
				err = b.AddToAlbum(ctx, a, me, id)
			}
			return err
		},
		"album-drop":  s.inAlbum(func(a *albums.Album, me string, in albumRequest) error { return a.Drop(me, in.Who) }),
		"album-say":   s.inAlbum(func(a *albums.Album, me string, in albumRequest) error { return a.Say(me, in.Body) }),
		"album-close": s.inAlbum(func(a *albums.Album, me string, _ albumRequest) error { return a.Shut(me) }),
	} {
		act(s, mux, path, func(ctx context.Context, _ *box.Box, in albumRequest) (none, error) {
			return none{}, do(ctx, signedIn(ctx), in)
		})
	}
	act(s, mux, "person-limit", func(ctx context.Context, _ *box.Box, in housemate) (none, error) {
		return none{}, s.house.SetLimit(signedIn(ctx), in.ID, in.GB)
	})
	act(s, mux, "person-leave", func(ctx context.Context, _ *box.Box, in housemate) (none, error) {
		return none{}, s.house.AskToLeave(signedIn(ctx), in.ID, in.On)
	})
	act(s, mux, "person-remove", func(ctx context.Context, _ *box.Box, in housemate) (none, error) {
		err := s.house.Expel(signedIn(ctx), in.ID)
		if err == nil {
			s.forget(in.ID)
		}
		return none{}, err
	})
}

func (s *Server) inAlbum(do func(*albums.Album, string, albumRequest) error) func(context.Context, string, albumRequest) error {
	return func(_ context.Context, me string, in albumRequest) error {
		a, _, err := s.house.Album(me, in.Album)
		if err != nil {
			return err
		}
		return do(a, me, in)
	}
}

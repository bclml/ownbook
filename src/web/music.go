package web

import (
	"context"
	"net/http"

	"github.com/bclml/yourbook/src/box"
	"github.com/bclml/yourbook/src/music"
)

// music adds playlists, and listening to friends' ones.
func (s *Server) music(mux *http.ServeMux) {
	act(s, mux, "music", func(_ context.Context, b *box.Box, _ none) ([]music.List, error) {
		return b.Music().Lists(), nil
	})
	act(s, mux, "music-put", func(_ context.Context, b *box.Box, in music.List) (music.List, error) {
		return b.Music().Put(in)
	})
	act(s, mux, "music-drop", func(_ context.Context, b *box.Box, in named) (none, error) {
		return none{}, b.Music().Drop(in.ID)
	})
	act(s, mux, "music-friends", func(ctx context.Context, b *box.Box, _ none) ([]music.Offer, error) {
		return b.Music().Friends(ctx), nil
	})
	s.reads(mux, "music-play", func(b *box.Box, w http.ResponseWriter, r *http.Request) error {
		q := r.URL.Query()
		s.playFar(w, r, func(w http.ResponseWriter, r *http.Request) error {
			return b.Music().Play(w, r, q.Get("owner"), q.Get("list"), q.Get("item"))
		})
		return nil
	})
}

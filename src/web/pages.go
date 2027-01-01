package web

import (
	"context"
	"net/http"
	"time"

	"github.com/bclml/yourbook/src/box"
	"github.com/bclml/yourbook/src/pages"
	"github.com/bclml/yourbook/src/webpage"
)

type findRequest struct {
	Words   string `json:"words"`
	Friends bool   `json:"friends"`
}

type pageRequest struct {
	ID     string    `json:"id"`
	URL    string    `json:"url"`
	Saved  bool      `json:"saved"`
	Shared bool      `json:"shared"`
	Since  time.Time `json:"since"`
	HTML   []byte    `json:"html"`
}

type seen struct {
	ID   string `json:"id"`
	Copy bool   `json:"copy"`
}

// maxCopy is a saved page as text inside a request.
const maxCopy = webpage.MaxSize/3*4 + 4096

// pages adds finding things, and the web pages a person read.
func (s *Server) pages(mux *http.ServeMux) {
	act(s, mux, "find", func(_ context.Context, b *box.Box, in findRequest) ([]box.Hit, error) { return b.Find(in.Words), nil })
	act(s, mux, "pages-find", func(ctx context.Context, b *box.Box, in findRequest) ([]pages.Found, error) {
		if in.Friends {
			return b.Pages().Friends(ctx, in.Words), nil
		}
		return b.Pages().Find(in.Words), nil
	})
	act(s, mux, "pages-seen", func(_ context.Context, b *box.Box, in pages.Visit) (seen, error) {
		id, want, err := b.Pages().Seen(in)
		return seen{id, want}, err
	})
	act(s, mux, "pages-copy", func(_ context.Context, b *box.Box, in pageRequest) (none, error) {
		return none{}, b.Pages().Keep(in.ID, in.HTML)
	})
	act(s, mux, "pages-save", func(ctx context.Context, b *box.Box, in pageRequest) (pages.Page, error) {
		return b.Pages().Save(ctx, in.URL)
	})
	act(s, mux, "pages-set", func(_ context.Context, b *box.Box, in pageRequest) (none, error) {
		return none{}, b.Pages().Set(in.ID, in.Saved, in.Shared)
	})
	act(s, mux, "pages-forget", func(_ context.Context, b *box.Box, in pageRequest) (none, error) {
		return none{}, b.Pages().Forget(in.ID, in.Since)
	})
	act(s, mux, "pages-rules", func(_ context.Context, b *box.Box, _ none) (pages.Rules, error) { return b.Pages().Rules(), nil })
	act(s, mux, "pages-rules-set", func(_ context.Context, b *box.Box, in pages.Rules) (none, error) {
		return none{}, b.Pages().SetRules(in)
	})
	s.reads(mux, "pages-read", func(b *box.Box, w http.ResponseWriter, r *http.Request) error {
		data, err := b.Pages().Read(r.URL.Query().Get("id"))
		if err != nil {
			return err
		}
		// Strangers wrote this page. It runs nothing and reaches nothing.
		w.Header().Set("Content-Security-Policy", webpage.Policy)
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, err = w.Write(data)
		if err != nil {
			return nil // the reader is gone
		}
		return nil
	})
}

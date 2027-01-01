package web

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"os"
	"strconv"

	"github.com/bclml/yourbook/src/box"
	"github.com/bclml/yourbook/src/dos"
	"github.com/bclml/yourbook/src/guest"
	"github.com/bclml/yourbook/src/podcast"
)

type madeRequest struct {
	ID      string   `json:"id"`
	IDs     []string `json:"ids"`
	To      string   `json:"to"`
	Stop    bool     `json:"stop"`
	Picture []byte   `json:"picture"`
	Title   string   `json:"title"`
	Hours   int      `json:"hours"`
}

type castRequest struct {
	Address string `json:"address"`
	Show    string `json:"show"`
	Episode string `json:"episode"`
	At      int    `json:"at"`
	Done    bool   `json:"done"`
	Forget  bool   `json:"forget"`
	Keep    int    `json:"keep"`
}

type casts struct {
	Shows []podcast.Show `json:"shows"`
	Busy  string         `json:"busy"`
}

// made adds the actions that make new files from others, and podcasts.
func (s *Server) made(mux *http.ServeMux) {
	act(s, mux, "pdf", func(_ context.Context, b *box.Box, in madeRequest) (box.PDFInfo, error) { return b.PDF(in.ID) })
	act(s, mux, "pdf-make", func(ctx context.Context, b *box.Box, in box.PDFOrder) (named, error) {
		id, err := b.MakePDF(ctx, in)
		return named{id}, err
	})
	act(s, mux, "pdf-sign", func(_ context.Context, b *box.Box, in madeRequest) (none, error) {
		return none{}, b.SetSignature(in.Picture)
	})
	s.reads(mux, "pdf-page", func(b *box.Box, w http.ResponseWriter, r *http.Request) error {
		n, err := strconv.Atoi(r.URL.Query().Get("page"))
		if err != nil || n < 0 {
			return errors.New("there is no such page")
		}
		data, err := b.PDFPage(r.Context(), r.URL.Query().Get("id"), n)
		if err != nil {
			return err
		}
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(data) // the page can be closed at any time
		return nil
	})
	act(s, mux, "library-batch", func(_ context.Context, b *box.Box, in madeRequest) (none, error) {
		return none{}, b.ChangeAll(s.ctx, in.IDs, in.To)
	})
	act(s, mux, "library-batch-now", func(_ context.Context, b *box.Box, in madeRequest) (box.Batch, error) {
		return b.BatchNow(in.Stop), nil
	})

	act(s, mux, "guests", func(_ context.Context, b *box.Box, _ none) ([]guest.Link, error) { return b.Guests().Links(), nil })
	act(s, mux, "guest-link", func(_ context.Context, b *box.Box, in madeRequest) (guest.Link, error) {
		return b.LinkFor(in.Title, in.IDs, in.Hours)
	})
	act(s, mux, "guest-stop", func(_ context.Context, b *box.Box, in madeRequest) (none, error) {
		return none{}, b.Guests().Stop(in.ID)
	})
	act(s, mux, "home-only", func(_ context.Context, b *box.Box, in recoveryRequest) (none, error) {
		return none{}, b.SetHomeOnly(in.On)
	})

	act(s, mux, "dos", func(_ context.Context, b *box.Box, _ none) ([]dos.Computer, error) { return b.Dos().Computers(), nil })
	act(s, mux, "dos-add", func(_ context.Context, b *box.Box, in madeRequest) (dos.Computer, error) {
		return b.Dos().Add(in.Title)
	})
	act(s, mux, "dos-remove", func(_ context.Context, b *box.Box, in madeRequest) (none, error) {
		return none{}, b.Dos().Remove(in.ID)
	})
	act(s, mux, "dos-give", func(_ context.Context, b *box.Box, in madeRequest) (none, error) {
		return none{}, b.GiveDos(in.To, in.ID)
	})
	s.reads(mux, "dos-disk", func(b *box.Box, w http.ResponseWriter, r *http.Request) error {
		path, err := s.download(r.Context(), "dos/sync", func(float64) {})
		if err != nil {
			return err
		}
		program, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		var disk bytes.Buffer
		if err := b.Dos().Disk(&disk, r.URL.Query().Get("id"), program); err != nil {
			return err
		}
		w.Header().Set("Content-Type", "application/zip")
		w.Header().Set("Content-Disposition", `attachment; filename="yourbook-dos.zip"`)
		_, _ = disk.WriteTo(w)
		return nil
	})

	act(s, mux, "podcasts", func(_ context.Context, b *box.Box, _ none) (out casts, _ error) {
		out.Shows, out.Busy = b.Podcasts().Shows()
		return out, nil
	})
	act(s, mux, "podcast-follow", func(ctx context.Context, b *box.Box, in castRequest) (none, error) {
		return none{}, b.Podcasts().Follow(ctx, in.Address)
	})
	act(s, mux, "podcast-fetch", func(_ context.Context, b *box.Box, in castRequest) (none, error) {
		return none{}, b.Podcasts().Fetch(s.ctx, in.Show, in.Episode) // also if the page is closed meanwhile
	})
	act(s, mux, "podcast-mark", func(_ context.Context, b *box.Box, in castRequest) (none, error) {
		return none{}, b.Podcasts().Mark(in.Show, in.Episode, in.At, in.Done, in.Forget)
	})
	act(s, mux, "podcast-change", func(_ context.Context, b *box.Box, in castRequest) (none, error) {
		return none{}, b.Podcasts().Change(in.Show, in.Keep)
	})
	s.reads(mux, "podcast-play", func(b *box.Box, w http.ResponseWriter, r *http.Request) error {
		return b.Podcasts().Serve(w, r, r.URL.Query().Get("show"), r.URL.Query().Get("episode"))
	})
}

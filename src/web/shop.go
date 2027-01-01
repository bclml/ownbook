package web

import (
	"context"
	"mime"
	"net/http"
	"strconv"

	"github.com/bclml/yourbook/src/box"
	"github.com/bclml/yourbook/src/shop"
)

type orderRequest struct {
	ID      string     `json:"id"`
	Seller  string     `json:"seller"`
	Listing string     `json:"listing"`
	Count   int        `json:"count"`
	Cents   int64      `json:"cents"`
	Note    string     `json:"note"`
	State   shop.State `json:"state"`
	Words   string     `json:"words"`
	Good    bool       `json:"good"`
}

// shop adds selling to and buying from friends.
func (s *Server) shop(mux *http.ServeMux) {
	act(s, mux, "shop", func(ctx context.Context, b *box.Box, _ none) (shop.Mine, error) {
		b.Shop().News(ctx)
		return b.Shop().Look(), nil
	})
	act(s, mux, "shop-visit", func(ctx context.Context, b *box.Box, _ none) ([]shop.Window, error) {
		return b.Shop().Visit(ctx), nil
	})
	act(s, mux, "shop-front", func(_ context.Context, b *box.Box, in shop.Front) (none, error) {
		return none{}, b.Shop().SetFront(in)
	})
	act(s, mux, "shop-put", func(_ context.Context, b *box.Box, in shop.Listing) (shop.Listing, error) {
		return b.PutListing(in)
	})
	act(s, mux, "shop-drop", func(_ context.Context, b *box.Box, in named) (none, error) {
		return none{}, b.Shop().Drop(in.ID)
	})
	act(s, mux, "shop-move", func(_ context.Context, b *box.Box, in orderRequest) (none, error) {
		return none{}, b.Shop().Move(in.ID, in.State, in.Words)
	})
	act(s, mux, "shop-buy", func(ctx context.Context, b *box.Box, in orderRequest) (shop.Order, error) {
		return b.Shop().Buy(ctx, in.Seller, in.Listing, in.Count, in.Cents, in.Note, in.ID)
	})
	act(s, mux, "shop-cancel", func(ctx context.Context, b *box.Box, in orderRequest) (none, error) {
		return none{}, b.Shop().Cancel(ctx, in.ID)
	})
	act(s, mux, "shop-rate", func(ctx context.Context, b *box.Box, in orderRequest) (none, error) {
		return none{}, b.Shop().Rate(ctx, in.ID, in.Good, in.Words)
	})
	s.reads(mux, "shop-photo", func(b *box.Box, w http.ResponseWriter, r *http.Request) error {
		q := r.URL.Query()
		n, err := strconv.Atoi(q.Get("n"))
		if err != nil {
			return err
		}
		return b.Shop().ServePhoto(w, r, q.Get("seller"), q.Get("listing"), n)
	})
	s.reads(mux, "shop-file", func(b *box.Box, w http.ResponseWriter, r *http.Request) error {
		return b.Shop().ServeFile(w, r, r.URL.Query().Get("id"), func(h http.Header, name string) {
			if name == "" {
				name = "download"
			}
			h.Set("Content-Type", "application/octet-stream")
			h.Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
		})
	})
}

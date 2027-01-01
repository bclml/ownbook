package web

import (
	"context"
	"net/http"

	"github.com/bclml/yourbook/src/box"
	"github.com/bclml/yourbook/src/desk"
)

// deskRequest names a document: one of this person's own, or with an owner, one
// on a friend's box.
type deskRequest struct {
	Owner   string   `json:"owner"`
	ID      string   `json:"id"`
	Version int      `json:"version"`
	With    []string `json:"with"`
}

type deskSave struct {
	Owner string     `json:"owner"`
	Paper desk.Paper `json:"paper"`
}

type deskAnswer struct {
	Paper desk.Paper `json:"paper"`
	// Newer means it was not saved, because someone else was faster. The page
	// puts both together and tries again.
	Newer bool `json:"newer"`
}

// desk adds a person's documents.
func (s *Server) desk(mux *http.ServeMux) {
	act(s, mux, "desk", func(_ context.Context, b *box.Box, _ none) ([]desk.Paper, error) {
		return b.Desk().List(), nil
	})
	act(s, mux, "desk-shared", func(ctx context.Context, b *box.Box, _ none) ([]desk.Theirs, error) {
		return b.Desk().Shared(ctx), nil
	})
	act(s, mux, "desk-dates", func(_ context.Context, b *box.Box, _ none) ([]desk.Paper, error) {
		return b.Desk().All("logbook", "warranties"), nil
	})
	act(s, mux, "desk-open", func(ctx context.Context, b *box.Box, in deskRequest) (desk.Paper, error) {
		if in.Owner != "" {
			return b.Desk().Look(ctx, in.Owner, in.ID)
		}
		return b.Desk().Get(in.ID)
	})
	act(s, mux, "desk-save", func(ctx context.Context, b *box.Box, in deskSave) (out deskAnswer, err error) {
		if in.Owner != "" {
			out.Paper, out.Newer, err = b.Desk().Write(ctx, in.Owner, in.Paper)
			return out, err
		}
		out.Paper, out.Newer, err = b.Desk().Save(in.Paper)
		return out, err
	})
	act(s, mux, "desk-share", func(_ context.Context, b *box.Box, in deskRequest) (none, error) {
		return none{}, b.Desk().Share(in.ID, in.With)
	})
	act(s, mux, "desk-delete", func(_ context.Context, b *box.Box, in deskRequest) (none, error) {
		return none{}, b.Desk().Delete(in.ID)
	})
	act(s, mux, "desk-earlier", func(_ context.Context, b *box.Box, in deskRequest) ([]desk.Paper, error) {
		return b.Desk().Earlier(in.ID)
	})
	act(s, mux, "desk-back", func(_ context.Context, b *box.Box, in deskRequest) (desk.Paper, error) {
		return b.Desk().GoBack(in.ID, in.Version)
	})
}

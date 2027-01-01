package house

import (
	"context"
	"errors"
	"net/http"

	"github.com/bclml/ownbook/src/box"
	"github.com/bclml/ownbook/src/home"
	"github.com/bclml/ownbook/src/homelink"
	"github.com/bclml/ownbook/src/keep"
)

// HandOver stops a section here and lets another box in this home fetch it. It
// returns the code for that box. Nothing here is deleted, and MoveBack undoes
// it.
func (h *House) HandOver(id, password, listen string) (string, error) {
	var code string
	err := h.moveAway(id, password, func(_ Person, open home.Home) error {
		dir, err := box.PackUp(open)
		if err != nil {
			return err
		}
		g, err := homelink.Give(h.root, listen, &keep.Keeper{Offer: func(*http.Request) (string, int64) { return dir, 1 }})
		if err != nil {
			return err
		}
		h.stopGiving(id)
		h.mu.Lock()
		h.giving[id] = g
		h.mu.Unlock()
		code = g.Code
		return nil
	})
	return code, err
}

func (h *House) stopGiving(id string) {
	h.mu.Lock()
	g := h.giving[id]
	delete(h.giving, id)
	h.mu.Unlock()
	if g != nil {
		g.Close()
	}
}

// Bring fetches a section from the box that handed it over, into a new backup
// folder. Import then opens it with the person's recovery code. Each is told
// how far it is, and it can be repeated to carry on.
func (h *House) Bring(ctx context.Context, code, join, dir string, each func(done, all int)) error {
	if err := h.allowed(join); err != nil {
		return err
	}
	dial, token, err := homelink.Take(code)
	if err != nil {
		return err
	}
	if err := box.CanBring(dir); err != nil {
		return err
	}
	from := keep.Friend{Dial: dial, Token: token}
	if _, err := from.Room(ctx); err != nil {
		return errors.New("could not reach the other box; check that it is on, that both are in the same home network, and that the code is from today")
	}
	return from.Fetch(ctx, dir, each)
}

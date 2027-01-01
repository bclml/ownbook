package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/bclml/yourbook/src/box"
	"github.com/bclml/yourbook/src/online"
)

type onlineList struct {
	Sites    []online.Site    `json:"sites"`
	Accounts []online.Account `json:"accounts"`
	Back     string           `json:"back"` // to enter when registering with a site
}

// backPage is where a site sends people after they allowed YourBook in. It does
// nothing by itself, so it needs no sign-in: the person copies its address.
// That also works from a computer that only uses the box.
const backPage = `<!DOCTYPE html><html lang="en"><meta charset="utf-8"><meta name="viewport" content="width=device-width"><title>YourBook</title><link rel="stylesheet" href="/style.css">
<main id="start"><h1>Almost done</h1><p>Copy the whole address of this page from the top of your browser. Then go back to YourBook and paste it there.</p></main></html>`

func (s *Server) backAddress() string { return "http://" + s.address + online.BackPath }

func (s *Server) online(mux *http.ServeMux) {
	act(s, mux, "online-list", func(_ context.Context, b *box.Box, _ none) (onlineList, error) {
		return onlineList{online.Sites(), b.Online().Accounts(), s.backAddress()}, nil
	})
	act(s, mux, "online-connect", func(ctx context.Context, b *box.Box, in online.Form) (map[string]string, error) {
		page, err := b.Online().Connect(ctx, in, s.backAddress())
		return map[string]string{"page": page}, err
	})
	act(s, mux, "online-finish", func(ctx context.Context, b *box.Box, in codeText) (none, error) {
		return none{}, b.Online().Finish(ctx, in.Code)
	})
	act(s, mux, "online-remove", func(_ context.Context, b *box.Box, in named) (none, error) {
		return none{}, b.Online().Disconnect(in.ID)
	})
	act(s, mux, "online-copy", func(_ context.Context, b *box.Box, in named) (none, error) {
		if b.Status().Busy {
			return none{}, errors.New("a backup or restore is already running")
		}
		s.tasks.Go(func() {
			for more := true; more && s.ctx.Err() == nil; {
				more, _ = b.CopyOnline(s.ctx, in.ID) // the list shows problems
			}
		})
		return none{}, nil
	})
}

func showBackPage(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	fmt.Fprint(w, backPage)
}

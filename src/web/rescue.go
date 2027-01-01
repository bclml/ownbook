package web

import (
	"context"
	"net/http"

	"github.com/bclml/yourbook/src/box"
)

type rescueRequest struct {
	ID       string   `json:"id"`
	Who      string   `json:"who"`
	PIN      string   `json:"pin"`
	Password string   `json:"password"`
	Friends  []string `json:"friends"`
	Family   []string `json:"family"`
}

type rescuer struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// rescues adds what to do about a forgotten password. The first three are for
// someone who isn't signed in.
func (s *Server) rescues(mux *http.ServeMux) {
	handle(mux, "forgot", func(_ http.ResponseWriter, _ *http.Request, in rescueRequest) ([]rescuer, error) {
		all, err := s.house.Rescuers(in.ID)
		out := []rescuer{}
		for _, r := range all {
			out = append(out, rescuer{r.ID, r.Name})
		}
		return out, err
	})
	handle(mux, "forgot-ask", func(_ http.ResponseWriter, r *http.Request, in rescueRequest) (none, error) {
		return none{}, s.house.AskRescuer(r.Context(), in.ID, in.Who)
	})
	handle(mux, "forgot-pin", func(w http.ResponseWriter, r *http.Request, in rescueRequest) (none, error) {
		if err := s.house.Rescued(r.Context(), in.ID, in.Who, in.PIN, in.Password); err != nil {
			return none{}, err
		}
		s.forget(in.ID) // wherever else they were signed in
		if err := s.house.SignIn(in.ID, in.Password); err != nil {
			return none{}, err
		}
		s.remember(w, r, in.ID)
		return none{}, nil
	})
	act(s, mux, "rescue-set", func(ctx context.Context, _ *box.Box, in rescueRequest) (none, error) {
		return none{}, s.house.SetRescue(signedIn(ctx), in.Password, in.Friends, in.Family)
	})
	act(s, mux, "rescue-refuse", func(_ context.Context, b *box.Box, in rescueRequest) (none, error) {
		b.Refuse(in.Who)
		return none{}, nil
	})
}

package web

import (
	"context"
	"crypto/rand"
	"errors"
	"net/http"
	"path/filepath"

	"github.com/bclml/ownbook/src/box"
	"github.com/bclml/ownbook/src/homelink"
)

// personKey finds who is signed in from a request's context.
type personKey struct{}

func signedIn(ctx context.Context) string {
	id, _ := ctx.Value(personKey{}).(string)
	return id
}

func (s *Server) sessionCookie(r *http.Request) string {
	if homelink.Marked(r.Context()) {
		return homelink.SessionCookie
	}
	return s.cookie + "-person"
}

// withPerson adds whoever this browser is signed in as.
func (s *Server) withPerson(r *http.Request) *http.Request {
	c, err := r.Cookie(s.sessionCookie(r))
	if err != nil {
		return r
	}
	s.mu.Lock()
	id, ok := s.sessions[c.Value]
	s.mu.Unlock()
	if !ok {
		return r
	}
	return r.WithContext(context.WithValue(r.Context(), personKey{}, id))
}

func (s *Server) remember(w http.ResponseWriter, r *http.Request, id string) {
	token := rand.Text()
	s.mu.Lock()
	s.sessions[token] = id
	s.mu.Unlock()
	http.SetCookie(w, &http.Cookie{
		Name: s.sessionCookie(r), Value: token, Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode,
	})
}

// forget signs a person out of every browser.
func (s *Server) forget(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for token, who := range s.sessions {
		if who == id {
			delete(s.sessions, token)
		}
	}
}

type entry struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Store    string `json:"store"`
	Folder   string `json:"folder"` // for everyone's backups, from the first person
	Code     string `json:"code"`
	Join     string `json:"join"`
	Old      string `json:"old"`
	Password string `json:"password"`
	Into     string `json:"into"`
}

type entered struct {
	Code    string `json:"code,omitempty"`
	Warning string `json:"warning,omitempty"`
}

// people adds the actions for joining, signing in and leaving.
func (s *Server) people(mux *http.ServeMux) {
	full := func(path string) error {
		if !filepath.IsAbs(path) {
			return errors.New("the backup folder must be a full path, such as D:\\ownbook-backup")
		}
		return nil
	}
	mux.HandleFunc("GET /api/places", s.places)
	handle(mux, "qr-read", readCode)
	handle(mux, "setup", func(w http.ResponseWriter, r *http.Request, in entry) (entered, error) {
		if homelink.Marked(r.Context()) {
			if len(s.house.People()) == 0 && s.machine == nil && !s.headless {
				return entered{}, errors.New("set up the box on its own computer first")
			}
			in.Store = s.placeFor(in.Name)
		} else if s.house.Folder() != "" {
			in.Store = s.placeFor(in.Name)
		} else if in.Folder != "" {
			if err := full(in.Folder); err != nil {
				return entered{}, err
			}
			in.Store = s.house.PlaceIn(in.Folder, in.Name)
		}
		if err := full(in.Store); err != nil {
			return entered{}, err
		}
		id, code, err := s.house.Add(in.Name, in.Store, in.Password, in.Join)
		if err != nil {
			return entered{}, err
		}
		// From here on the code must reach its owner, whatever else goes wrong.
		warning := s.begin(w, r, id, in)
		if in.Folder != "" && !homelink.Marked(r.Context()) {
			if err := s.house.FirstFolder(in.Folder); err != nil && warning == "" {
				warning = "The folder for backups was not remembered: " + err.Error()
			}
		}
		return entered{Code: code.String(), Warning: warning}, nil
	})
	// These all end with the person signed in.
	for path, do := range map[string]func(entry) error{
		"signin": func(in entry) error { return s.house.SignIn(in.ID, in.Password) },
		"back":   func(in entry) error { return s.house.MoveBack(in.ID, in.Password) },
		"first": func(in entry) error {
			if err := s.house.FirstPassword(in.ID, in.Password); err != nil {
				return err
			}
			return s.house.SignIn(in.ID, in.Password)
		},
		"reset": func(in entry) error {
			if err := s.house.ResetPassword(in.ID, in.Store, in.Code, in.Password); err != nil {
				return err
			}
			s.forget(in.ID)
			return s.house.SignIn(in.ID, in.Password)
		},
	} {
		handle(mux, path, func(w http.ResponseWriter, r *http.Request, in entry) (none, error) {
			err := do(in)
			if err == nil {
				s.remember(w, r, in.ID)
			}
			return none{}, err
		})
	}
	handle(mux, "delete", func(_ http.ResponseWriter, _ *http.Request, in entry) (none, error) {
		return none{}, s.house.Delete(in.ID, in.Password)
	})
	handle(mux, "signout", func(w http.ResponseWriter, r *http.Request, _ none) (none, error) {
		if c, err := r.Cookie(s.sessionCookie(r)); err == nil {
			s.mu.Lock()
			delete(s.sessions, c.Value)
			s.mu.Unlock()
		}
		return none{}, nil
	})

	act(s, mux, "join-code", func(ctx context.Context, _ *box.Box, in struct {
		Young bool `json:"young"`
	}) (entered, error) {
		code, err := s.house.JoinCode(signedIn(ctx), in.Young)
		return entered{Code: code}, err
	})
	act(s, mux, "young-answer", func(ctx context.Context, _ *box.Box, in struct {
		Young  string `json:"young"`
		Friend string `json:"friend"`
		Yes    bool   `json:"yes"`
	}) (none, error) {
		return none{}, s.house.Answer(signedIn(ctx), in.Young, in.Friend, in.Yes)
	})
	act(s, mux, "grown-up", func(ctx context.Context, _ *box.Box, in named) (none, error) {
		return none{}, s.house.GrownUp(signedIn(ctx), in.ID)
	})
	act(s, mux, "password", func(ctx context.Context, _ *box.Box, in entry) (none, error) {
		return none{}, s.house.ChangePassword(signedIn(ctx), in.Old, in.Password)
	})
	act(s, mux, "move-over", func(ctx context.Context, _ *box.Box, in entry) (entered, error) {
		id := signedIn(ctx)
		code, err := s.house.HandOver(id, in.Password, s.homeListen)
		if err == nil {
			s.forget(id)
		}
		return entered{Code: code}, err
	})
	act(s, mux, "move-out", func(ctx context.Context, _ *box.Box, in entry) (none, error) {
		id := signedIn(ctx)
		// Closing the page must not stop it half way.
		err := s.house.MoveOut(s.ctx, id, in.Password, in.Into)
		if err == nil {
			s.forget(id)
		}
		return none{}, err
	})
}

// begin wakes a new section and signs its owner in. It returns a warning
// instead of failing.
func (s *Server) begin(w http.ResponseWriter, r *http.Request, id string, in entry) string {
	if err := s.house.SignIn(id, in.Password); err != nil {
		return "Your section was saved, but it could not start: " + err.Error()
	}
	s.remember(w, r, id)
	if in.Store == "" {
		return "" // recovered with friends, without a backup
	}
	b, err := s.house.Box(id)
	if err == nil {
		err = b.SetPlan(box.BackupPlan{Store: in.Store, Hours: 24})
	}
	if err != nil {
		return "Your section is running, but the backup folder was not saved: " + err.Error()
	}
	return ""
}

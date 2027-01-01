package web

import (
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"slices"
	"time"

	"github.com/bclml/yourbook/src/box"
	"github.com/bclml/yourbook/src/home"
	"github.com/bclml/yourbook/src/homelink"
	"github.com/bclml/yourbook/src/house"
	"github.com/bclml/yourbook/src/places"
	"github.com/bclml/yourbook/src/qr"
	"github.com/bclml/yourbook/src/recovery"
	"github.com/bclml/yourbook/src/startup"
)

type recoveryRequest struct {
	Friends  []string `json:"friends"`
	Friend   string   `json:"friend"`
	Ask      string   `json:"ask"`
	Password string   `json:"password"`
	On       bool     `json:"on"`
}

// recovery adds trusted friends, replacing an identity, helping other boxes,
// and starting with the computer.
func (s *Server) recovery(mux *http.ServeMux) {
	act(s, mux, "safety", func(_ context.Context, b *box.Box, _ none) (box.Safety, error) { return b.Safety(), nil })
	// Checked by the house first, which slows down guessing.
	sure := func(ctx context.Context, in recoveryRequest) error {
		_, err := s.house.Unlock(signedIn(ctx), in.Password)
		return err
	}
	act(s, mux, "trusted", func(ctx context.Context, b *box.Box, in recoveryRequest) (none, error) {
		if err := sure(ctx, in); err != nil {
			return none{}, err
		}
		return none{}, b.SetTrusted(in.Password, in.Friends)
	})
	act(s, mux, "heir", func(_ context.Context, b *box.Box, in box.Heir) (none, error) { return none{}, b.SetHeir(in) })
	act(s, mux, "help-number", func(_ context.Context, _ *box.Box, in recoveryRequest) (codeText, error) {
		number, err := recovery.CheckNumber(in.Ask)
		return codeText{Code: number}, err
	})
	act(s, mux, "help-answer", func(_ context.Context, b *box.Box, in recoveryRequest) (codeText, error) {
		text, err := b.HelpRecover(in.Friend, in.Ask)
		return codeText{Code: text}, err
	})
	act(s, mux, "replace-begin", func(ctx context.Context, b *box.Box, in recoveryRequest) (none, error) {
		if err := sure(ctx, in); err != nil {
			return none{}, err
		}
		return none{}, b.BeginReplacing(in.Password)
	})
	act(s, mux, "replace-finish", func(ctx context.Context, _ *box.Box, in recoveryRequest) (none, error) {
		return none{}, s.house.FinishReplacing(signedIn(ctx), in.Password)
	})
	act(s, mux, "carrying", func(_ context.Context, b *box.Box, in box.Carrying) (none, error) { return none{}, b.SetCarrying(in) })
	act(s, mux, "holding", func(_ context.Context, b *box.Box, in recoveryRequest) (none, error) {
		return none{}, b.SetHolding(in.On)
	})
	act(s, mux, "qr", func(_ context.Context, _ *box.Box, in codeText) (codeText, error) {
		dark, err := qr.Draw(in.Code)
		if err != nil {
			return codeText{}, errors.New("this code is too long for a picture; send the text instead")
		}
		rows := ""
		for i, row := range dark {
			if i > 0 {
				rows += "\n"
			}
			for _, d := range row {
				if d {
					rows += "#"
				} else {
					rows += " "
				}
			}
		}
		return codeText{Code: rows}, nil
	})

	// Before signing in. These name folders, so only for this computer, or for
	// a NAS where there is no other screen: then only backups that it found.
	allowed := func(r *http.Request, dir string) error {
		if dir == "" {
			return nil
		}
		if !filepath.IsAbs(dir) {
			return errors.New("the backup folder must be a full path, such as D:\\yourbook-backup")
		}
		if homelink.Marked(r.Context()) && !slices.ContainsFunc(places.Backups(), func(f places.Found) bool { return f.YourBook && f.Path == dir }) {
			return errors.New("connect the backup drive to the box, and choose it from the list")
		}
		return nil
	}
	mux.HandleFunc("GET /api/backups-here", func(w http.ResponseWriter, r *http.Request) {
		found := places.Backups()
		if homelink.Marked(r.Context()) {
			found = slices.DeleteFunc(found, func(f places.Found) bool { return !f.YourBook })
		}
		answer(w, http.StatusOK, map[string]any{"found": found})
	})
	handle(mux, "recover", func(w http.ResponseWriter, r *http.Request, in entry) (entered, error) {
		if in.Store == "" {
			return entered{}, errors.New("choose the folder with your backup")
		}
		s.mu.Lock()
		fetched := s.brought.Ready && s.brought.Store == in.Store
		s.mu.Unlock()
		if err := allowed(r, in.Store); err != nil && !fetched {
			return entered{}, err
		}
		id, err := s.house.Import(in.Store, in.Password, in.Code, in.Join)
		if err != nil {
			return entered{}, err
		}
		return entered{Warning: s.begin(w, r, id, in)}, nil
	})
	// A section that comes straight from another box in this home.
	handle(mux, "bring", func(_ http.ResponseWriter, r *http.Request, in entry) (brought, error) {
		if homelink.Marked(r.Context()) {
			s.mu.Lock()
			in.Store = s.brought.Store // carry on after a problem
			again := s.brought.Problem != ""
			s.mu.Unlock()
			if !again {
				in.Store = s.placeFor("moved " + time.Now().Format("2006-01-02"))
			}
		}
		return brought{Store: in.Store}, s.bring(in)
	})
	mux.HandleFunc("GET /api/bring", func(w http.ResponseWriter, _ *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		answer(w, http.StatusOK, s.brought)
	})
	handle(mux, "ask-friends", func(_ http.ResponseWriter, _ *http.Request, in recoveryRequest) (house.Asked, error) {
		return s.house.AskFriends(in.Ask)
	})
	handle(mux, "recover-friends", func(w http.ResponseWriter, r *http.Request, in entry) (entered, error) {
		if err := allowed(r, in.Store); err != nil {
			return entered{}, err
		}
		if err := home.CheckPassword(in.Password); err != nil {
			return entered{}, err
		}
		id, err := s.house.ImportWithFriends(in.Store, in.Password, in.Join)
		if err != nil {
			return entered{}, err
		}
		s.forget(id) // whoever was signed in as them
		return entered{Warning: s.begin(w, r, id, in)}, nil
	})
	mux.HandleFunc("GET /api/startup", func(w http.ResponseWriter, _ *http.Request) {
		answer(w, http.StatusOK, map[string]bool{"on": startup.On()})
	})
	handle(mux, "startup-set", func(_ http.ResponseWriter, _ *http.Request, in recoveryRequest) (none, error) {
		return none{}, startup.Set(in.On)
	})
}

// brought is how far fetching a section from another box is.
type brought struct {
	Store   string `json:"store"`
	Done    int    `json:"done"`
	All     int    `json:"all"`
	Ready   bool   `json:"ready"`
	Problem string `json:"problem,omitempty"`
	busy    bool
}

// bring starts fetching. It can take hours, so the page asks how it goes.
func (s *Server) bring(in entry) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.brought.busy {
		return errors.New("an account is being fetched already")
	}
	set := func(change func(*brought)) {
		s.mu.Lock()
		change(&s.brought)
		s.mu.Unlock()
	}
	s.brought = brought{Store: in.Store, busy: true}
	s.tasks.Go(func() {
		err := s.house.Bring(s.ctx, in.Code, in.Join, in.Store, func(done, all int) { set(func(b *brought) { b.Done, b.All = done, all }) })
		set(func(b *brought) {
			b.busy, b.Ready = false, err == nil
			if err != nil {
				b.Problem = err.Error()
			}
		})
	})
	return nil
}

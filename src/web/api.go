package web

import (
	"context"
	"errors"
	"net/http"
	"path/filepath"

	"github.com/bclml/ownbook/src/box"
	"github.com/bclml/ownbook/src/share"
	"github.com/bclml/ownbook/src/talk"
)

type none struct{}

type setupRequest struct {
	Name  string `json:"name"`
	Store string `json:"store"`
	Code  string `json:"code"`
}

type setupAnswer struct {
	Code    string `json:"code,omitempty"`
	Warning string `json:"warning,omitempty"`
}

type page struct {
	Ready    bool            `json:"ready"`
	Me       talk.PersonID   `json:"me"`
	Status   box.Status      `json:"status"`
	Friends  []box.Friend    `json:"friends"`
	Features []share.Feature `json:"features"`
	Feed     []talk.Post     `json:"feed"`
	Chat     []talk.Message  `json:"chat"`
	Mail     []talk.Message  `json:"mail"`
	Waiting  int             `json:"waiting"`
}

type codeText struct {
	Code     string         `json:"code"`
	Switches share.Switches `json:"switches,omitempty"`
}

type friendRequest struct {
	ID       string         `json:"id"`
	Switches share.Switches `json:"switches"`
}

type letter struct {
	Kind    talk.Kind       `json:"kind"`
	To      []talk.PersonID `json:"to"`
	Subject string          `json:"subject"`
	Body    string          `json:"body"`
}

type restoreRequest struct {
	ID   string `json:"id"`
	Path string `json:"path"`
	Into string `json:"into"`
}

type restoreAnswer struct {
	Files    int      `json:"files"`
	Problems []string `json:"problems"`
}

func (s *Server) api(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/page", func(w http.ResponseWriter, _ *http.Request) {
		p, err := s.page()
		if err != nil {
			answer(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		answer(w, http.StatusOK, p)
	})
	mux.HandleFunc("GET /api/versions", func(w http.ResponseWriter, _ *http.Request) {
		b, err := s.running()
		var versions []box.Version
		if err == nil {
			versions, err = b.Versions()
		}
		if err != nil && versions == nil {
			answer(w, http.StatusUnprocessableEntity, map[string]string{"error": err.Error()})
			return
		}
		warning := ""
		if err != nil {
			warning = err.Error()
		}
		answer(w, http.StatusOK, map[string]any{"versions": versions, "warning": warning})
	})
	post(mux, "setup", func(_ context.Context, in setupRequest) (setupAnswer, error) { return s.doSetup(in) })
	post(mux, "recover", func(_ context.Context, in setupRequest) (setupAnswer, error) { return s.doRecover(in) })

	act(s, mux, "plan", func(_ context.Context, b *box.Box, in box.BackupPlan) (none, error) {
		return none{}, b.SetPlan(in)
	})
	act(s, mux, "backup", func(_ context.Context, b *box.Box, _ none) (none, error) {
		if b.Status().Busy {
			return none{}, errors.New("a backup or restore is already running")
		}
		// It can take hours, so it must outlive this request. The page shows
		// the result, including any problems.
		s.tasks.Go(func() { b.BackUp(s.ctx) })
		return none{}, nil
	})
	act(s, mux, "restore", func(ctx context.Context, b *box.Box, in restoreRequest) (restoreAnswer, error) {
		n, problems, err := b.Restore(ctx, in.ID, in.Path, in.Into)
		return restoreAnswer{n, problems}, err
	})
	act(s, mux, "helper", func(_ context.Context, b *box.Box, in struct {
		On bool `json:"on"`
	}) (none, error) {
		return none{}, b.SetHelper(in.On)
	})
	act(s, mux, "invite", func(_ context.Context, b *box.Box, in codeText) (codeText, error) {
		if err := known(in.Switches); err != nil {
			return codeText{}, err
		}
		code, err := b.Invite(in.Switches)
		return codeText{Code: code}, err
	})
	act(s, mux, "join", func(_ context.Context, b *box.Box, in codeText) (codeText, error) {
		if err := known(in.Switches); err != nil {
			return codeText{}, err
		}
		code, err := b.Join(in.Code, in.Switches)
		return codeText{Code: code}, err
	})
	act(s, mux, "accept", func(_ context.Context, b *box.Box, in codeText) (none, error) {
		return none{}, b.Accept(in.Code)
	})
	act(s, mux, "switches", func(_ context.Context, b *box.Box, in friendRequest) (none, error) {
		if err := known(in.Switches); err != nil {
			return none{}, err
		}
		return none{}, b.SetSwitches(in.ID, in.Switches)
	})
	act(s, mux, "remove", func(_ context.Context, b *box.Box, in friendRequest) (none, error) {
		return none{}, b.Remove(in.ID)
	})
	act(s, mux, "post", func(_ context.Context, b *box.Box, in letter) (talk.Post, error) {
		return b.Talk().Publish(in.Body)
	})
	act(s, mux, "send", func(_ context.Context, b *box.Box, in letter) (talk.Message, error) {
		m, err := b.Talk().Send(in.Kind, in.To, in.Subject, in.Body)
		if err == nil {
			b.Wake()
		}
		return m, err
	})
}

// act is post for actions that need a running box.
func act[In, Out any](s *Server, mux *http.ServeMux, path string, do func(context.Context, *box.Box, In) (Out, error)) {
	post(mux, path, func(ctx context.Context, in In) (Out, error) {
		b, err := s.running()
		if err != nil {
			var nothing Out
			return nothing, err
		}
		return do(ctx, b, in)
	})
}

func known(s share.Switches) error {
	for f := range s {
		if _, err := f.Port(); err != nil {
			return err
		}
	}
	return nil
}

func (s *Server) page() (page, error) {
	b, err := s.running()
	if err != nil {
		return page{}, nil // not set up yet
	}
	me, err := b.Owner().Fingerprint()
	if err != nil {
		return page{}, err
	}
	friends, err := b.Friends()
	if err != nil {
		return page{}, err
	}
	t := b.Talk()
	return page{
		Ready: true, Me: talk.PersonID(me), Status: b.Status(), Friends: friends, Features: share.All(),
		Feed: t.Feed(), Chat: t.Messages(talk.Chat), Mail: t.Messages(talk.Mail), Waiting: t.Waiting(),
	}, nil
}

func (s *Server) doSetup(in setupRequest) (setupAnswer, error) {
	s.setup.Lock()
	defer s.setup.Unlock()
	if !filepath.IsAbs(in.Store) {
		return setupAnswer{}, errors.New("the backup folder must be a full path, such as D:\\ownbook-backup")
	}
	code, err := s.home.Setup(in.Name, in.Store)
	if err != nil {
		return setupAnswer{}, err
	}
	// From here on the code must reach the owner, whatever else goes wrong.
	return setupAnswer{Code: code.String(), Warning: s.begin(in.Store)}, nil
}

func (s *Server) doRecover(in setupRequest) (setupAnswer, error) {
	s.setup.Lock()
	defer s.setup.Unlock()
	if !filepath.IsAbs(in.Store) {
		return setupAnswer{}, errors.New("the backup folder must be a full path, such as E:\\ownbook-backup")
	}
	if _, err := s.home.Recover(in.Store, in.Code); err != nil {
		return setupAnswer{}, err
	}
	return setupAnswer{Warning: s.begin(in.Store)}, nil
}

// begin starts the box after setup. It returns a warning instead of failing.
func (s *Server) begin(store string) string {
	b, err := box.Start(s.home, s.options)
	if err != nil {
		return "Your identity was saved, but the box could not start: " + err.Error()
	}
	s.mu.Lock()
	s.box = b
	s.mu.Unlock()
	if err := b.SetPlan(box.BackupPlan{Store: store}); err != nil {
		return "The box is running, but the backup drive was not saved: " + err.Error()
	}
	return ""
}

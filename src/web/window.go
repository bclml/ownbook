package web

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/bclml/yourbook/src/browser"
	"github.com/bclml/yourbook/src/homelink"
	"github.com/bclml/yourbook/src/pages"
	"github.com/bclml/yourbook/src/startup"
	"github.com/bclml/yourbook/src/store"
	"github.com/bclml/yourbook/src/webpage"
)

const windowFile = "no-window" // exists if YourBook should open in the usual browser

// window is YourBook's own browser window on this computer. What is read in it
// belongs to whoever is signed in there.
type window struct {
	mu   sync.Mutex
	open *browser.Window
	who  *reader
}

// reader is the person at the window.
type reader struct {
	seen   func(context.Context, pages.Visit) (seen, error)
	keep   func(context.Context, pageRequest) error
	save   func(ctx context.Context, address string) error
	backup func(path string)
}

var errNobody = errors.New("nobody is signed in")

func (v *window) reader() (*reader, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.who == nil {
		return nil, errNobody
	}
	return v.who, nil
}

func (v *window) set(r *reader) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.who = r
}

// PrefersWindow reports whether YourBook should open in its own window.
func (s *Server) PrefersWindow() bool {
	_, err := os.Stat(filepath.Join(s.house.Root(), windowFile))
	return errors.Is(err, os.ErrNotExist) && browser.Found()
}

// OpenWindow opens it, or a tab in it. An empty address is YourBook itself.
func (s *Server) OpenWindow(ctx context.Context, address string) error {
	if address == "" {
		address = s.URL() + "#window"
	} else if !strings.HasPrefix(address, "https://") && !strings.HasPrefix(address, "http://") {
		return errors.New("that is not a web address")
	}
	v := &s.window
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.open != nil && v.open.Running() {
		return v.open.Go(ctx, address)
	}
	w, err := browser.Open(filepath.Join(s.house.Root(), "browser"), s.URL()+"#window", browser.Sink{
		Seen: func(ctx context.Context, address, title, text string) (string, bool, error) {
			// Ask only here: pages that are never remembered don't even leave
			// this computer.
			if pages.Clean(address) == "" {
				return "", false, nil
			}
			r, err := v.reader()
			if err != nil {
				return "", false, err
			}
			out, err := r.seen(ctx, pages.Visit{URL: address, Title: title, Text: text})
			return out.ID, out.Copy, err
		},
		Copy: func(ctx context.Context, id, address string, data []byte) error {
			r, err := v.reader()
			if err != nil {
				return err
			}
			page, err := webpage.Snapshot(data, address)
			if err != nil {
				return err
			}
			return r.keep(ctx, pageRequest{ID: id, HTML: page.HTML})
		},
		Save: func(address string) error {
			r, err := v.reader()
			if err != nil {
				return err
			}
			ctx, cancel := context.WithTimeout(s.ctx, time.Minute)
			defer cancel()
			return r.save(ctx, address)
		},
		Saved: func(path string) {
			if r, err := v.reader(); err == nil {
				r.backup(path)
			}
		},
	})
	if err != nil {
		return err
	}
	v.open = w
	if address != s.URL()+"#window" {
		return w.Go(ctx, address)
	}
	return nil
}

type windowState struct {
	Default bool `json:"default"` // it can become the browser of this computer
	Found   bool `json:"found"`
	Open    bool `json:"open"`
	Always  bool `json:"always"`
}

type windowRequest struct {
	URL string `json:"url"`
	On  bool   `json:"on"`
}

// covers reports whether a plan backs up the folder a file is in.
func covers(folders []string, path string) bool {
	return slices.ContainsFunc(folders, func(f string) bool {
		rel, err := filepath.Rel(f, path)
		return err == nil && filepath.IsLocal(rel)
	})
}

// browsing adds the window's actions, on the computer where it opens.
func (s *Server) browsing(mux *http.ServeMux, who func(*http.Request) (*reader, error)) {
	handle(mux, "window", func(_ http.ResponseWriter, r *http.Request, _ none) (windowState, error) {
		if _, err := who(r); err != nil {
			return windowState{}, err
		}
		s.window.mu.Lock()
		defer s.window.mu.Unlock()
		return windowState{startup.CanInstall() && browser.HasOwn(), browser.Found(), s.window.open != nil && s.window.open.Running(), s.PrefersWindow()}, nil
	})
	handle(mux, "window-open", func(_ http.ResponseWriter, r *http.Request, in windowRequest) (none, error) {
		if _, err := who(r); err != nil {
			return none{}, err
		}
		return none{}, s.OpenWindow(r.Context(), in.URL)
	})
	handle(mux, "window-default", func(_ http.ResponseWriter, r *http.Request, _ none) (none, error) {
		if _, err := who(r); err != nil {
			return none{}, err
		}
		return none{}, startup.ChooseBrowser()
	})
	handle(mux, "window-always", func(_ http.ResponseWriter, r *http.Request, in windowRequest) (none, error) {
		if _, err := who(r); err != nil {
			return none{}, err
		}
		file := filepath.Join(s.house.Root(), windowFile)
		if !in.On {
			return none{}, store.Replace(file, nil)
		}
		if err := os.Remove(file); err != nil && !errors.Is(err, os.ErrNotExist) {
			return none{}, err
		}
		return none{}, nil
	})
	// The page in the window says who sits at it.
	handle(mux, "window-mine", func(_ http.ResponseWriter, r *http.Request, in windowRequest) (none, error) {
		if !in.On {
			s.window.set(nil)
			return none{}, nil
		}
		me, err := who(r)
		if err != nil {
			s.window.set(nil)
			return none{}, err
		}
		s.window.set(me)
		return none{}, nil
	})
}

// readerHere is someone whose section is on this computer.
func (s *Server) readerHere(r *http.Request) (*reader, error) {
	me := signedIn(r.Context())
	if _, err := s.house.Box(me); err != nil || homelink.Marked(r.Context()) {
		return nil, errNobody
	}
	return &reader{
		seen: func(_ context.Context, in pages.Visit) (seen, error) {
			b, err := s.house.Box(me)
			if err != nil {
				return seen{}, err
			}
			id, want, err := b.Pages().Seen(in)
			return seen{id, want}, err
		},
		keep: func(_ context.Context, in pageRequest) error {
			b, err := s.house.Box(me)
			if err != nil {
				return err
			}
			return b.Pages().Keep(in.ID, in.HTML)
		},
		save: func(ctx context.Context, address string) error {
			b, err := s.house.Box(me)
			if err != nil {
				return err
			}
			_, err = b.Pages().Save(ctx, address)
			return err
		},
		backup: func(path string) {
			if b, err := s.house.Box(me); err == nil && covers(b.Status().Plan.Folders, path) && !b.Status().Busy {
				s.tasks.Go(func() { b.BackUp(s.ctx) })
			}
		},
	}, nil
}

// readerAway is someone whose section is on the household's box.
func readerAway(u *using, id string, session http.Header) *reader {
	return &reader{
		seen: func(ctx context.Context, in pages.Visit) (out seen, err error) {
			err = u.remote.Call(ctx, "pages-seen", session, in, &out)
			return out, err
		},
		keep: func(ctx context.Context, in pageRequest) error {
			return u.remote.Call(ctx, "pages-copy", session, in, nil)
		},
		save: func(ctx context.Context, address string) error {
			return u.remote.Call(ctx, "pages-save", session, pageRequest{URL: address}, nil)
		},
		backup: func(path string) {
			if covers(u.agent.Status(id).Plan.Folders, path) {
				_ = u.agent.BackUp(id) // it may be busy; the next backup takes it along
			}
		},
	}
}

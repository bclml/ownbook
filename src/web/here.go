package web

import (
	"context"
	"errors"
	"net/http"
	"path/filepath"

	"github.com/bclml/yourbook/src/box"
	"github.com/bclml/yourbook/src/homelink"
	"github.com/bclml/yourbook/src/linked"
	"github.com/bclml/yourbook/src/places"
	"github.com/bclml/yourbook/src/startup"
)

// using is the house's box, as used from this computer.
type using struct {
	remote *homelink.Remote
	proxy  http.Handler
	agent  *linked.Agent
	away   *linked.Away
	local  *http.ServeMux // what this computer answers itself
	routes http.Handler
}

// use sends the page's requests to the house's box from now on, or back to this
// computer if there is none. Only things about this computer's own files stay.
func (s *Server) use(remote *homelink.Remote) error {
	var u *using
	if remote != nil {
		agent, err := linked.Start(s.house.Root(), remote, s.able())
		if err != nil {
			return err
		}
		elsewhere, err := linked.StartAway(s.house.Root(), remote)
		if err != nil {
			agent.Close()
			return err
		}
		u = &using{remote: remote, agent: agent, away: elsewhere, local: http.NewServeMux()}
		u.proxy = remote.Handler(s.cookie+"-person", away)
		s.here(u)
		u.routes = http.NewCrossOriginProtection().Handler(u.local)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.using = u
	return nil
}

// able is what this computer can do for a box it helps.
func (s *Server) able() linked.Able {
	return linked.Able{
		Calm:   func() bool { return s.tools.Watch == nil || s.tools.Watch.Calm() },
		Strong: func() bool { return s.tools.Watch == nil || s.tools.Watch.Ready() },
		Hear:   s.ear.Hear,
		Hears:  s.ear.Ready,
		Place: func() string {
			if s.copyIn != "" {
				return s.copyIn
			}
			drives := places.Drives("")
			if len(drives) == 0 {
				return ""
			}
			return places.Inside(drives[0].Folder, "Copy of my box", nil)
		},
		Free: freeAt,
	}
}

// freeAt is how much fits into a folder, which may not exist yet.
func freeAt(folder string) int64 {
	for ; filepath.Dir(folder) != folder; folder = filepath.Dir(folder) {
		if free, err := places.Free(folder); err == nil {
			return free
		}
	}
	free, _ := places.Free(folder)
	return free
}

func away(w http.ResponseWriter, why string) {
	answer(w, http.StatusBadGateway, map[string]any{"error": why, "away": true})
}

func (s *Server) usingNow() *using {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.using
}

func (s *Server) here(u *using) {
	// who asks the box whose browser this is.
	who := func(r *http.Request) (string, http.Header, error) {
		session := homelink.WithSession(r, s.cookie+"-person")
		var me named
		err := u.remote.Call(r.Context(), "whoami", session, nil, &me)
		return me.ID, session, err
	}
	u.local.HandleFunc("GET /api/here", func(w http.ResponseWriter, r *http.Request) {
		id, session, err := who(r)
		if err != nil {
			answer(w, http.StatusUnprocessableEntity, map[string]string{"error": err.Error()})
			return
		}
		go func() {
			if s.app {
				u.away.Auto(s.ctx, id, session)
			}
			u.away.Renew(s.ctx, id, session)
		}()
		answer(w, http.StatusOK, hereStatus{u.agent.Status(id), u.away.Status(id)})
	})
	u.local.HandleFunc("GET /api/places", s.places)
	s.pocketRadio(u.local, s.askBox(u))
	// Whoever is signed in to this computer may look after it.
	s.hardware(u.local, "gear-here", func(r *http.Request) bool { _, _, err := who(r); return err == nil })
	s.browsing(u.local, func(r *http.Request) (*reader, error) {
		id, session, err := who(r)
		if err != nil {
			return nil, err
		}
		return readerAway(u, id, session), nil
	})
	u.local.HandleFunc("GET /api/talk-key", s.talkKey)
	handle(u.local, "qr-read", readCode)
	u.local.HandleFunc("GET /api/startup", func(w http.ResponseWriter, _ *http.Request) {
		answer(w, http.StatusOK, map[string]bool{"on": startup.On()})
	})
	handle(u.local, "startup-set", func(_ http.ResponseWriter, _ *http.Request, in recoveryRequest) (none, error) {
		return none{}, startup.Set(in.On)
	})
	onHere(u, "away-set", who, func(ctx context.Context, id string, session http.Header, in recoveryRequest) (none, error) {
		return none{}, u.away.Set(ctx, id, session, in.On)
	})
	s.togetherHere(u, who)
	onHere(u, "plan", who, func(ctx context.Context, id string, session http.Header, in box.BackupPlan) (none, error) {
		return none{}, u.agent.SetPlan(ctx, id, session, in)
	})
	onHere(u, "free-look", who, func(ctx context.Context, id string, _ http.Header, in freeRequest) (linked.Room, error) {
		return u.agent.Room(ctx, id, in.Days)
	})
	onHere(u, "free-check", who, func(_ context.Context, id string, _ http.Header, in freeRequest) (none, error) {
		return none{}, u.agent.Free(id, in.Days)
	})
	onHere(u, "free-ready", who, func(_ context.Context, id string, _ http.Header, _ none) (linked.Freeing, error) {
		return u.agent.Freeing(id), nil
	})
	onHere(u, "backup", who, func(_ context.Context, id string, _ http.Header, _ none) (none, error) {
		return none{}, u.agent.BackUp(id)
	})
	onHere(u, "import", who, func(ctx context.Context, id string, session http.Header, in importRequest) (none, error) {
		return none{}, u.agent.Import(ctx, id, session, in.Paths)
	})
	onHere(u, "restore", who, func(ctx context.Context, _ string, session http.Header, in restoreRequest) (restoreAnswer, error) {
		n, problems, err := u.agent.Restore(ctx, session, in.ID, in.Path, in.Into)
		return restoreAnswer{n, problems}, err
	})
	// Stopping must work even when the box is gone.
	handle(u.local, "unlink", func(http.ResponseWriter, *http.Request, none) (none, error) {
		if s.usingNow() != u {
			return none{}, errors.New("already stopped")
		}
		if err := errors.Join(u.away.Forget(), u.agent.Forget(), u.remote.Forget()); err != nil {
			return none{}, err
		}
		for _, person := range s.folders.People() { // the files stay
			if err := s.folders.Set(person, ""); err != nil {
				return none{}, err
			}
		}
		return none{}, s.use(nil)
	})
}

type freeRequest struct {
	Days int `json:"days"` // at least this old
}

type hereStatus struct {
	linked.Status
	Away linked.AwayStatus `json:"elsewhere"`
}

func onHere[In, Out any](u *using, path string, who func(*http.Request) (string, http.Header, error), do func(context.Context, string, http.Header, In) (Out, error)) {
	handle(u.local, path, func(_ http.ResponseWriter, r *http.Request, in In) (Out, error) {
		id, session, err := who(r)
		if err != nil {
			var nothing Out
			return nothing, err
		}
		return do(r.Context(), id, session, in)
	})
}

// passOn answers for a computer that uses the house's box.
func (s *Server) passOn(w http.ResponseWriter, r *http.Request) bool {
	u := s.usingNow()
	if u == nil {
		return false
	}
	if _, pattern := u.local.Handler(r); pattern != "" {
		u.routes.ServeHTTP(w, r)
		return true
	}
	if len(r.URL.Path) < 5 || r.URL.Path[:5] != "/api/" {
		return false
	}
	// What plays is fetched ahead, and kept a while. The sign-in keeps people apart.
	person := ""
	if c, err := r.Cookie(s.cookie + "-person"); err == nil {
		person = c.Value
	}
	s.replay.Serve(w, r, person, u.proxy)
	return true
}

// places lists this computer's folders, drives and downloaded archives.
func (s *Server) places(w http.ResponseWriter, r *http.Request) {
	answer(w, http.StatusOK, map[string]any{
		"folders": places.Folders(), "drives": places.Drives(r.URL.Query().Get("name")), "archives": places.Archives(), "network": places.Network(), "cloud": places.Cloud(),
	})
}

package web

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/bclml/ownbook/src/homelink"
)

// fromHome lists everything a linked computer may ask for. Ownbook can read any
// folder on the computer it runs on, so nothing that names a folder is here:
// otherwise people could open each other's files through it.
var fromHome = map[string]bool{}

func init() {
	for _, name := range strings.Fields(`page setup signin first back signout join-code password
		backup helper invite join accept switches remove post send`) {
		fromHome["/api/"+name] = true
	}
}

// device serves a linked computer, whose connection was already checked.
func (s *Server) device(w http.ResponseWriter, r *http.Request) {
	if !fromHome[r.URL.Path] {
		answer(w, http.StatusForbidden, map[string]string{"error": "that only works on the computer the box runs on"})
		return
	}
	secure(w.Header())
	r.Body = http.MaxBytesReader(w, r.Body, maxRequest)
	s.routes.ServeHTTP(w, s.withPerson(r.WithContext(homelink.Mark(r.Context()))))
}

type homeStatus struct {
	On      bool              `json:"on"`
	Devices []homelink.Device `json:"devices"`
}

// homeStatus is only for whoever runs the box.
func (s *Server) homeStatus(ctx context.Context) *homeStatus {
	if homelink.Marked(ctx) || !s.runner(ctx) {
		return nil
	}
	on, devices := s.door.Status()
	return &homeStatus{on, devices}
}

func (s *Server) runner(ctx context.Context) bool {
	me := signedIn(ctx)
	if _, err := s.house.Box(me); err != nil {
		return false
	}
	for _, p := range s.house.People() {
		if p.ID == me {
			return p.Runner
		}
	}
	return false
}

type homeRequest struct {
	On   bool   `json:"on"`
	ID   string `json:"id"`
	Code string `json:"code"`
}

// athome adds the actions about other computers at home.
func (s *Server) athome(mux *http.ServeMux) {
	for path, do := range map[string]func(homeRequest) (string, error){
		"home-open":   func(in homeRequest) (string, error) { return "", s.door.Set(in.On) },
		"home-code":   func(homeRequest) (string, error) { return s.door.Code() },
		"home-remove": func(in homeRequest) (string, error) { return "", s.door.Remove(in.ID) },
	} {
		handle(mux, path, func(_ http.ResponseWriter, r *http.Request, in homeRequest) (entered, error) {
			if !s.runner(r.Context()) {
				return entered{}, errors.New("only the person who runs this box can do that")
			}
			code, err := do(in)
			return entered{Code: code}, err
		})
	}
	handle(mux, "link", func(_ http.ResponseWriter, r *http.Request, in homeRequest) (none, error) {
		if len(s.house.People()) > 0 {
			return none{}, errors.New("this computer is a box itself")
		}
		remote, err := homelink.Link(r.Context(), s.house.Root(), in.Code)
		if err != nil {
			return none{}, err
		}
		s.use(remote)
		return none{}, nil
	})
}

// use sends the page's requests to the house's box from now on, or back to this
// computer if there is none.
func (s *Server) use(remote *homelink.Remote) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.remote, s.proxy = remote, nil
	if remote != nil {
		s.proxy = remote.Handler(s.cookie+"-person", func(w http.ResponseWriter, why string) {
			answer(w, http.StatusBadGateway, map[string]any{"error": why, "away": true})
		})
	}
}

// passOn hands a request to the house's box, if this computer uses one.
func (s *Server) passOn(w http.ResponseWriter, r *http.Request) bool {
	s.mu.Lock()
	remote, proxy := s.remote, s.proxy
	s.mu.Unlock()
	if proxy == nil || !strings.HasPrefix(r.URL.Path, "/api/") {
		return false
	}
	if r.URL.Path != "/api/unlink" {
		proxy.ServeHTTP(w, r)
		return true
	}
	// The same protection as for every other action.
	http.NewCrossOriginProtection().Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "use POST", http.StatusMethodNotAllowed)
			return
		}
		if err := remote.Forget(); err != nil {
			answer(w, http.StatusUnprocessableEntity, map[string]string{"error": err.Error()})
			return
		}
		s.use(nil)
		answer(w, http.StatusOK, none{})
	})).ServeHTTP(w, r)
	return true
}

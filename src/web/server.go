// Package web serves the owner's page. It only accepts the owner's own browser
// on the same computer.
package web

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"sync"

	"github.com/bclml/ownbook/src/box"
	"github.com/bclml/ownbook/src/home"
)

//go:embed static
var static embed.FS

const maxRequest = 1 << 20

// Server is the owner's page and the box behind it.
type Server struct {
	home    home.Home
	address string
	options box.Options
	key     string
	cookie  string // browsers share cookies between ports, so this names ours
	routes  http.Handler
	ctx     context.Context
	stop    context.CancelFunc
	tasks   sync.WaitGroup

	setup sync.Mutex // one setup or recovery at a time
	mu    sync.Mutex
	box   *box.Box // nil until an identity exists
}

// New prepares the page, and starts the box if it has been set up already.
func New(h home.Home, address net.Addr, o box.Options) (*Server, error) {
	tcp, ok := address.(*net.TCPAddr)
	if !ok || !tcp.IP.IsLoopback() {
		return nil, errors.New("your page must stay on this computer: use a 127.0.0.1 address")
	}
	s := &Server{home: h, address: tcp.String(), options: o, key: rand.Text(), cookie: fmt.Sprintf("ownbook-%d", tcp.Port)}
	s.ctx, s.stop = context.WithCancel(context.Background())
	files, err := fs.Sub(static, "static")
	if err != nil {
		return nil, err
	}
	mux := http.NewServeMux()
	mux.Handle("GET /", http.FileServerFS(files))
	s.api(mux)
	s.routes = http.NewCrossOriginProtection().Handler(mux)
	if h.Ready() {
		if s.box, err = box.Start(h, o); err != nil {
			return nil, err
		}
	}
	return s, nil
}

// URL opens the page and signs this browser in. It changes on every start.
func (s *Server) URL() string { return "http://" + s.address + "/?key=" + s.key }

// Close stops the box.
func (s *Server) Close() error {
	s.stop()
	s.mu.Lock()
	b := s.box
	s.box = nil
	s.mu.Unlock()
	s.tasks.Wait()
	if b == nil {
		return nil
	}
	return b.Close()
}

func (s *Server) matches(key string) bool {
	return subtle.ConstantTimeCompare([]byte(key), []byte(s.key)) == 1
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; connect-src 'self'; img-src 'self'; form-action 'none'; base-uri 'none'; frame-ancestors 'none'")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Cache-Control", "no-store")
	// A website can point its own name at this computer, so check ours was used.
	if r.Host != s.address {
		http.Error(w, "wrong address", http.StatusForbidden)
		return
	}
	if r.Method == http.MethodGet && r.URL.Path == "/" && s.matches(r.URL.Query().Get("key")) {
		http.SetCookie(w, &http.Cookie{
			Name: s.cookie, Value: s.key, Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode,
		})
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	cookie, err := r.Cookie(s.cookie)
	if err != nil || !s.matches(cookie.Value) {
		http.Error(w, "Open your page with the link Ownbook printed when it started.", http.StatusUnauthorized)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxRequest)
	s.routes.ServeHTTP(w, r)
}

func (s *Server) running() (*box.Box, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.box == nil {
		return nil, errors.New("set up your box first")
	}
	return s.box, nil
}

// post adds an action that reads a JSON request and answers with JSON.
func post[In, Out any](mux *http.ServeMux, path string, do func(context.Context, In) (Out, error)) {
	mux.HandleFunc("POST /api/"+path, func(w http.ResponseWriter, r *http.Request) {
		var in In
		d := json.NewDecoder(r.Body)
		d.DisallowUnknownFields()
		if err := d.Decode(&in); err != nil {
			answer(w, http.StatusBadRequest, map[string]string{"error": "the request was not understood"})
			return
		}
		out, err := do(r.Context(), in)
		if err != nil {
			answer(w, http.StatusUnprocessableEntity, map[string]string{"error": err.Error()})
			return
		}
		answer(w, http.StatusOK, out)
	})
}

func answer(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

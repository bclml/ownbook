// Package web serves the page people use. It only accepts browsers on the same
// computer, and each person signs in to their own section.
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
	"github.com/bclml/ownbook/src/house"
)

//go:embed static
var static embed.FS

const maxRequest = 1 << 20

// Server is the page and the sections behind it.
type Server struct {
	house   *house.House
	address string
	key     string
	cookie  string // browsers share cookies between ports, so this names ours
	routes  http.Handler
	ctx     context.Context
	stop    context.CancelFunc
	tasks   sync.WaitGroup

	mu       sync.Mutex
	sessions map[string]string // person, by secret cookie
}

// New prepares the page for the people who share a box.
func New(h *house.House, address net.Addr) (*Server, error) {
	tcp, ok := address.(*net.TCPAddr)
	if !ok || !tcp.IP.IsLoopback() {
		return nil, errors.New("your page must stay on this computer: use a 127.0.0.1 address")
	}
	s := &Server{house: h, address: tcp.String(), sessions: map[string]string{}, key: rand.Text(), cookie: fmt.Sprintf("ownbook-%d", tcp.Port)}
	s.ctx, s.stop = context.WithCancel(context.Background())
	files, err := fs.Sub(static, "static")
	if err != nil {
		return nil, err
	}
	mux := http.NewServeMux()
	mux.Handle("GET /", http.FileServerFS(files))
	s.api(mux)
	s.people(mux)
	s.routes = http.NewCrossOriginProtection().Handler(mux)
	return s, nil
}

// URL opens the page and signs this browser in. It changes on every start.
func (s *Server) URL() string { return "http://" + s.address + "/?key=" + s.key }

// Close stops every section.
func (s *Server) Close() error {
	s.stop()
	s.tasks.Wait()
	return s.house.Close()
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
	s.routes.ServeHTTP(w, s.withPerson(r))
}

// handle adds an action that reads a JSON request and answers with JSON.
func handle[In, Out any](mux *http.ServeMux, path string, do func(http.ResponseWriter, *http.Request, In) (Out, error)) {
	mux.HandleFunc("POST /api/"+path, func(w http.ResponseWriter, r *http.Request) {
		var in In
		d := json.NewDecoder(r.Body)
		d.DisallowUnknownFields()
		if err := d.Decode(&in); err != nil {
			answer(w, http.StatusBadRequest, map[string]string{"error": "the request was not understood"})
			return
		}
		out, err := do(w, r, in)
		if err != nil {
			answer(w, http.StatusUnprocessableEntity, map[string]string{"error": err.Error()})
			return
		}
		answer(w, http.StatusOK, out)
	})
}

// act is handle for actions in the signed-in person's own section.
func act[In, Out any](s *Server, mux *http.ServeMux, path string, do func(context.Context, *box.Box, In) (Out, error)) {
	handle(mux, path, func(_ http.ResponseWriter, r *http.Request, in In) (Out, error) {
		b, err := s.house.Box(signedIn(r.Context()))
		if err != nil {
			var nothing Out
			return nothing, err
		}
		return do(r.Context(), b, in)
	})
}

func answer(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

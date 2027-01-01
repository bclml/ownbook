// Package guest shows a few photos or files to someone without Ownbook, through
// a link that stops working by itself.
//
// There is no central server, so a link works in two places:
//
//   - at home, from any browser on the same network;
//   - anywhere, in Tor Browser, which is free. Every link has its own private
//     address there, so two links can't be matched to one person, and it works
//     behind Starlink and other restricted internet too.
//
// The link holds a long random word. Whoever has it can look, so the page says
// so. Nothing else of the box can be reached through this server.
package guest

import (
	"crypto/ed25519"
	"crypto/rand"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"io/fs"
	"mime"
	"net"
	"net/http"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/bclml/ownbook/src/netinfo"
	"github.com/bclml/ownbook/src/store"
)

const (
	label     = "guests"
	mostLinks = 50
	mostFiles = 200
	longest   = 90 * 24 * time.Hour
)

// File is one thing behind a link.
type File struct {
	ID   string `json:"id"` // in the library
	Name string `json:"name"`
	Kind string `json:"kind"`
}

// Link is one link, as its owner sees it.
type Link struct {
	ID     string    `json:"id"`
	Title  string    `json:"title"`
	Files  []File    `json:"files"`
	Until  time.Time `json:"until"`
	Opened int       `json:"opened"`
	Home   string    `json:"home"`
	Tor    string    `json:"tor"`
}

type kept struct {
	Link
	Seed []byte `json:"seed"` // of its Tor address
}

type saved struct {
	Port  int    `json:"port"` // stays the same, so links do too
	Links []kept `json:"links"`
}

// Onions makes private Tor addresses. It may be nil.
type Onions interface {
	Publish(seed []byte, to string) (string, error)
	Unpublish(onion string) error
}

// Opener reads something in the library, the way others may see it.
type Opener func(id string) (io.ReadSeekCloser, error)

// Service keeps one person's links.
type Service struct {
	path, host string
	lock       store.Lock
	onions     Onions
	open       Opener

	mu      sync.Mutex
	saved   saved
	server  *http.Server
	timer   *time.Timer
	address map[string]string // Tor addresses, by link
	closed  bool
}

// Open starts again with the links that still work. Host is where to listen.
func Open(file, host string, lock store.Lock, onions Onions, open Opener) (*Service, error) {
	s := &Service{path: file, host: host, lock: lock, onions: onions, open: open, address: map[string]string{}}
	data, err := lock.Read(file, label)
	if err == nil {
		err = json.Unmarshal(data, &s.saved)
	} else if errors.Is(err, fs.ErrNotExist) {
		err = nil
	}
	if err != nil {
		return nil, fmt.Errorf("links for guests: %w", err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.tidy()
	if err := s.serve(); err != nil {
		s.server = nil // another program has the port; a new link tries again
	}
	return s, nil
}

// Close stops all links until the box runs again.
func (s *Service) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed = true
	if s.timer != nil {
		s.timer.Stop()
	}
	return s.stop()
}

func (s *Service) stop() error {
	var errs []error
	for id, onion := range s.address {
		errs = append(errs, s.onions.Unpublish(onion))
		delete(s.address, id)
	}
	if s.server != nil {
		errs = append(errs, s.server.Close())
		s.server = nil
	}
	return errors.Join(errs...)
}

func (s *Service) save() error {
	data, err := json.Marshal(s.saved)
	if err != nil {
		return err
	}
	return s.lock.Write(s.path, label, data)
}

// tidy forgets links whose time is over, and looks again when the next ends.
func (s *Service) tidy() {
	now, next := time.Now(), time.Time{}
	s.saved.Links = slices.DeleteFunc(s.saved.Links, func(k kept) bool { return !now.Before(k.Until) })
	for _, k := range s.saved.Links {
		if next.IsZero() || k.Until.Before(next) {
			next = k.Until
		}
	}
	for id, onion := range s.address {
		if !slices.ContainsFunc(s.saved.Links, func(k kept) bool { return k.ID == id }) {
			_ = s.onions.Unpublish(onion) // the link itself is gone already
			delete(s.address, id)
		}
	}
	if s.timer != nil {
		s.timer.Stop()
	}
	if s.closed {
		return
	}
	if next.IsZero() {
		_ = s.stop()
		return
	}
	s.timer = time.AfterFunc(time.Until(next), func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if !s.closed {
			s.tidy()
			_ = s.save() // it is tidied again at the next start
		}
	})
}

// serve makes sure that every link can be opened.
func (s *Service) serve() error {
	if len(s.saved.Links) == 0 {
		return nil
	}
	if s.server == nil {
		l, err := net.Listen("tcp", net.JoinHostPort(s.host, strconv.Itoa(s.saved.Port)))
		if err != nil {
			return fmt.Errorf("links for guests can't be opened: %w", err)
		}
		s.saved.Port = l.Addr().(*net.TCPAddr).Port
		s.server = &http.Server{Handler: s, ReadHeaderTimeout: 20 * time.Second, IdleTimeout: 2 * time.Minute, MaxHeaderBytes: 16 << 10}
		go s.server.Serve(l)
	}
	if s.onions == nil {
		return nil
	}
	for _, k := range s.saved.Links {
		if s.address[k.ID] == "" {
			to := "127.0.0.1"
			if ip := net.ParseIP(s.host); ip != nil && ip.IsLoopback() {
				to = s.host
			}
			if onion, err := s.onions.Publish(k.Seed, net.JoinHostPort(to, strconv.Itoa(s.saved.Port))); err == nil {
				s.address[k.ID] = onion // without Tor it still works at home
			}
		}
	}
	return nil
}

// Links lists what works now.
func (s *Service) Links() []Link {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []Link{}
	for _, k := range s.saved.Links {
		out = append(out, s.shown(k))
	}
	return out
}

func (s *Service) shown(k kept) Link {
	l := k.Link
	if s.server != nil {
		host := s.host
		if ip := net.ParseIP(host); ip == nil || ip.IsUnspecified() {
			host = ""
			for _, p := range netinfo.Addresses() {
				if a := p.Addr().Unmap(); a.Is4() && a.IsPrivate() {
					host = a.String()
					break
				}
			}
		}
		if host != "" {
			l.Home = "http://" + net.JoinHostPort(host, strconv.Itoa(s.saved.Port)) + "/" + l.ID + "/"
		}
	}
	if onion := s.address[l.ID]; onion != "" {
		l.Tor = "http://" + onion + "/" + l.ID + "/"
	}
	return l
}

// Make starts a new link.
func (s *Service) Make(title string, files []File, hours int) (Link, error) {
	title = strings.TrimSpace(title)
	until := time.Now().Add(time.Duration(hours) * time.Hour)
	if title == "" || len(title) > 200 || len(files) == 0 || len(files) > mostFiles {
		return Link{}, fmt.Errorf("give it a name, and choose 1 to %d files", mostFiles)
	}
	if hours < 1 || time.Duration(hours)*time.Hour > longest {
		return Link{}, errors.New("a link can work for an hour up to 90 days")
	}
	seed := make([]byte, ed25519.SeedSize)
	rand.Read(seed)
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.saved.Links) >= mostLinks {
		return Link{}, errors.New("stop a few older links first")
	}
	before := slices.Clone(s.saved.Links)
	k := kept{Link: Link{ID: rand.Text(), Title: title, Files: files, Until: until.UTC()}, Seed: seed}
	s.saved.Links = append(s.saved.Links, k)
	err := s.serve()
	if err == nil {
		err = s.save()
	}
	if err != nil {
		s.saved.Links = before
	}
	s.tidy()
	return s.shown(k), err
}

// Stop ends a link now.
func (s *Service) Stop(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.saved.Links = slices.DeleteFunc(s.saved.Links, func(k kept) bool { return k.ID == id })
	s.tidy()
	return s.save()
}

//go:embed page.html
var pageText string

//go:embed page.css
var style []byte

var page = template.Must(template.New("page").Parse(pageText))

// ServeHTTP shows a link's page at /WORD/ and its files at /WORD/NUMBER.
func (s *Service) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'self'; img-src 'self'; media-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Robots-Tag", "noindex")
	h.Set("Cache-Control", "no-store")
	word, rest, ok := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "only looking is possible here", http.StatusMethodNotAllowed)
		return
	}
	link, found := s.find(word, ok && rest == "" && r.Method == http.MethodGet)
	if !found {
		http.Error(w, "This link has ended, or is not complete.", http.StatusNotFound)
		return
	}
	switch {
	case !ok:
		http.Redirect(w, r, "/"+word+"/", http.StatusSeeOther)
	case rest == "":
		h.Set("Content-Type", "text/html; charset=utf-8")
		_ = page.Execute(w, link) // the guest can leave at any time
	case rest == "page.css":
		h.Set("Content-Type", "text/css")
		_, _ = w.Write(style)
	default:
		n, err := strconv.Atoi(rest)
		if err != nil || n < 0 || n >= len(link.Files) {
			http.NotFound(w, r)
			return
		}
		f := link.Files[n]
		in, err := s.open(f.ID)
		if err != nil {
			http.Error(w, "This can't be shown now.", http.StatusNotFound)
			return
		}
		defer in.Close()
		kind, name := mime.TypeByExtension(strings.ToLower(path.Ext(f.Name))), f.Name
		how := "attachment"
		switch {
		case f.Kind == "photo":
			kind, how, name = "image/jpeg", "inline", strings.TrimSuffix(name, path.Ext(name))+".jpg"
		case f.Kind == "video" || f.Kind == "music":
			how = "inline"
		}
		if kind == "" || how == "attachment" {
			kind = "application/octet-stream" // never a page of its own
		}
		h.Set("Content-Type", kind)
		h.Set("Content-Disposition", mime.FormatMediaType(how, map[string]string{"filename": name}))
		http.ServeContent(w, r, "", time.Time{}, in)
	}
}

func (s *Service) find(word string, count bool) (Link, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for n := range s.saved.Links {
		k := &s.saved.Links[n]
		if k.ID == word && time.Now().Before(k.Until) {
			if count {
				k.Opened++ // saved with the next change; it is only a hint
			}
			return k.Link, true
		}
	}
	return Link{}, false
}

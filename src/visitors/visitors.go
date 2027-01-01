// Package visitors is a small page for guests on the home network. They need no
// account, no app and no permission each time: whoever runs the box chose what
// any guest can use, and everything else on the box is out of reach here.
//
// It is a server of its own, apart from the page for the people of the box. It
// knows only what Home gives it, so a mistake in the big page can't open
// anything to a guest. The pages need no JavaScript and work in old browsers.
//
// A browser can't check a box without a name on the internet, so this isn't
// encrypted. That is why it answers the home network only, and why only things
// that any guest may see belong here.
package visitors

import (
	"context"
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
	"net/netip"
	"net/url"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/bclml/yourbook/src/netinfo"
	"github.com/bclml/yourbook/src/store"
)

const (
	usualPort = 4754
	onePage   = 60
	// What guests can leave in one day, all of them together.
	mostFiles = 1000
	mostBytes = 20 << 30
	oneFile   = 4 << 30
)

// Can is what any guest can use.
type Can struct {
	Albums []string `json:"albums"` // of whoever runs the box
	Music  bool     `json:"music"`
	Things []string `json:"things"` // lights and plugs, by ID
	Leave  bool     `json:"leave"`  // photos and videos for the household
}

// File is a photo, video or piece of music.
type File struct{ ID, Name, Kind string }

// Thing is a light or a plug.
type Thing struct{ ID, Name string }

// Home is the household. Everything it gives has already been checked against Can.
type Home interface {
	// Ready is false while whoever runs the box isn't signed in.
	Ready() bool
	Album(name string, skip, limit int) ([]File, int, error)
	Music(words string, skip, limit int) ([]File, int, error)
	// Open reads something that is in one of the albums, or is music.
	Open(id string, can Can) (File, io.ReadSeekCloser, error)
	Small(id string, can Can) ([]byte, error)
	Things() []Thing
	Switch(ctx context.Context, id string, on bool) error
	Keep(ctx context.Context, name string, in io.Reader) error
}

type saved struct {
	On   bool `json:"on"`
	Port int  `json:"port"`
	Can  Can  `json:"can"`
}

// Service is the page for guests.
type Service struct {
	file, host string
	home       Home

	mu     sync.Mutex
	saved  saved
	server *http.Server
	day    string // that left counts for
	files  int
	bytes  int64
}

// Open starts the page again if it was on. Host is where to listen.
func Open(file, host string, home Home) (*Service, error) {
	s := &Service{file: file, host: host, home: home}
	data, err := os.ReadFile(file)
	if err == nil {
		err = json.Unmarshal(data, &s.saved)
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("the page for guests: %w", err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.saved.On {
		_ = s.listen() // another program has the port; Set says so
	}
	return s, nil
}

// Close stops it until the box runs again.
func (s *Service) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.stop()
}

func (s *Service) stop() (err error) {
	if s.server != nil {
		err = s.server.Close()
		s.server = nil
	}
	return err
}

func (s *Service) listen() error {
	if s.server != nil {
		return nil
	}
	port := s.saved.Port
	if port == 0 {
		port = usualPort
	}
	l, err := net.Listen("tcp", net.JoinHostPort(s.host, strconv.Itoa(port)))
	if err != nil && s.saved.Port == 0 {
		l, err = net.Listen("tcp", net.JoinHostPort(s.host, "0"))
	}
	if err != nil {
		return fmt.Errorf("the page for guests can't be opened: %w", err)
	}
	s.saved.Port = l.Addr().(*net.TCPAddr).Port // stays the same, so the address does too
	s.server = &http.Server{
		Handler:           http.NewCrossOriginProtection().Handler(s), // other websites can't switch the lights
		ReadHeaderTimeout: 20 * time.Second, IdleTimeout: 2 * time.Minute, MaxHeaderBytes: 16 << 10,
	}
	go s.server.Serve(l)
	return nil
}

// State is what whoever runs the box sees.
type State struct {
	On      bool   `json:"on"`
	Can     Can    `json:"can"`
	Address string `json:"address"`
}

// State says how it is now.
func (s *Service) State() State {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := State{On: s.server != nil, Can: s.saved.Can}
	if out.On {
		host := s.host
		if ip := net.ParseIP(host); ip == nil || ip.IsUnspecified() {
			host = netinfo.AtHome()
		}
		if host != "" {
			out.Address = "http://" + net.JoinHostPort(host, strconv.Itoa(s.saved.Port)) + "/"
		}
	}
	return out
}

// Set switches it on or off, and chooses what guests can use.
func (s *Service) Set(on bool, can Can) error {
	if len(can.Albums) > 100 || len(can.Things) > 200 {
		return errors.New("choose fewer things")
	}
	if on && len(can.Albums)+len(can.Things) == 0 && !can.Music && !can.Leave {
		return errors.New("choose something that guests can use")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	before := s.saved
	s.saved.On, s.saved.Can = on, can
	var err error
	if on {
		err = s.listen()
	} else {
		err = s.stop()
	}
	if err == nil {
		var data []byte
		if data, err = json.Marshal(s.saved); err == nil {
			err = store.Replace(s.file, data)
		}
	}
	if err != nil {
		s.saved = before
		if !before.On {
			_ = s.stop()
		}
	}
	return err
}

//go:embed page.html
var pageText string

//go:embed page.css
var style []byte

var page = template.Must(template.New("page").Parse(pageText))

type view struct {
	Title, Note, Words string
	Ready, Home        bool
	Can                Can
	Albums             []link
	Things             []Thing
	Files              []File
	Before, After      string
}

// shown is an album's name for guests.
func shown(album string) string {
	switch album {
	case "Added by hand":
		return "Photos"
	case "From guests":
		return "From other guests"
	}
	return album
}

type link struct{ Name, To string }

// atHome is false for anyone from elsewhere, for example if a router passes
// this port on to the internet.
func atHome(remote string) bool {
	a, err := netip.ParseAddrPort(remote)
	if err != nil {
		return false
	}
	ip := a.Addr().Unmap()
	return ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast()
}

func (s *Service) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'self'; img-src 'self'; media-src 'self'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "same-origin")
	h.Set("Cache-Control", "no-store")
	// A website can point its own name at this address, and then read along. So
	// only a plain address will do.
	host, _, err := net.SplitHostPort(r.Host)
	if err != nil || net.ParseIP(host) == nil || !atHome(r.RemoteAddr) {
		http.Error(w, "only for guests at home", http.StatusForbidden)
		return
	}
	s.mu.Lock()
	can, on := s.saved.Can, s.saved.On
	s.mu.Unlock()
	if !on {
		http.Error(w, "switched off", http.StatusNotFound)
		return
	}
	v := view{Title: "Welcome!", Ready: s.home.Ready(), Can: can, Home: r.URL.Path == "/"}
	q := r.URL.Query()
	skip, _ := strconv.Atoi(q.Get("skip"))
	skip = max(skip, 0)
	switch to := r.Method + " " + r.URL.Path; {
	case to == "GET /page.css":
		h.Set("Content-Type", "text/css")
		_, _ = w.Write(style)
		return
	case to == "GET /":
		switch q.Get("done") {
		case "left":
			v.Note = "Thank you! Your photos and videos are on the box now."
		case "switched":
			v.Note = "Done."
		}
		for _, a := range can.Albums {
			v.Albums = append(v.Albums, link{shown(a), "album?" + url.Values{"name": {a}}.Encode()})
		}
		for _, t := range s.home.Things() {
			if slices.Contains(can.Things, t.ID) {
				v.Things = append(v.Things, t)
			}
		}
	case to == "GET /album" && slices.Contains(can.Albums, q.Get("name")):
		v.Title = shown(q.Get("name"))
		var total int
		v.Files, total, err = s.home.Album(q.Get("name"), skip, onePage)
		v.turn(q, skip, total)
	case to == "GET /music" && can.Music:
		v.Title, v.Words = "Music", q.Get("words")
		var total int
		v.Files, total, err = s.home.Music(v.Words, skip, onePage)
		v.turn(q, skip, total)
	case to == "GET /file", to == "GET /small", to == "HEAD /file":
		if err = s.give(w, r, can, r.URL.Path == "/small"); err == nil {
			return
		}
		http.Error(w, "This can't be shown.", http.StatusNotFound)
		return
	case to == "POST /switch":
		r.Body = http.MaxBytesReader(w, r.Body, 4<<10)
		if id := r.PostFormValue("id"); slices.Contains(can.Things, id) {
			if err = s.home.Switch(r.Context(), id, r.PostFormValue("on") == "1"); err == nil {
				http.Redirect(w, r, "/?done=switched", http.StatusSeeOther)
				return
			}
		} else {
			err = errors.New("that isn't for guests")
		}
	case to == "POST /leave" && can.Leave:
		if err = s.leave(w, r); err == nil {
			http.Redirect(w, r, "/?done=left", http.StatusSeeOther)
			return
		}
	default:
		http.Error(w, "That isn't here.", http.StatusNotFound)
		return
	}
	h.Set("Content-Type", "text/html; charset=utf-8")
	if err != nil {
		v = view{Title: "That didn't work", Note: err.Error(), Ready: true}
		w.WriteHeader(http.StatusUnprocessableEntity)
	}
	_ = page.Execute(w, v) // the guest can leave at any time
}

// turn adds the ways to the pages before and after this one.
func (v *view) turn(q url.Values, skip, total int) {
	to := func(n int) string { q.Set("skip", strconv.Itoa(n)); return "?" + q.Encode() }
	if skip > 0 {
		v.Before = to(max(skip-onePage, 0))
	}
	if skip+onePage < total {
		v.After = to(skip + onePage)
	}
}

func (s *Service) give(w http.ResponseWriter, r *http.Request, can Can, small bool) error {
	id := r.URL.Query().Get("id")
	if small {
		data, err := s.home.Small(id, can)
		if err == nil {
			w.Header().Set("Content-Type", "image/jpeg")
			_, _ = w.Write(data)
		}
		return err
	}
	f, in, err := s.home.Open(id, can)
	if err != nil {
		return err
	}
	defer in.Close()
	kind := "image/jpeg" // photos are drawn again, without where they were taken
	if f.Kind != "photo" {
		kind = mime.TypeByExtension(strings.ToLower(path.Ext(f.Name)))
		if !strings.HasPrefix(kind, "video/") && !strings.HasPrefix(kind, "audio/") {
			kind = "application/octet-stream" // never a page of its own
		}
	}
	w.Header().Set("Content-Type", kind)
	http.ServeContent(w, r, "", time.Time{}, in)
	return nil
}

// leave keeps photos and videos that a guest brought.
func (s *Service) leave(w http.ResponseWriter, r *http.Request) error {
	if !s.home.Ready() {
		return errors.New("whoever lives here has to sign in to YourBook first")
	}
	parts, err := r.MultipartReader()
	if err != nil {
		return errors.New("choose photos or videos first")
	}
	kept := 0
	for {
		part, err := parts.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return errors.New("the connection was cut. Try again")
		}
		if part.FileName() == "" {
			continue
		}
		if err := s.room(0); err != nil {
			return err
		}
		in := &counted{in: part, s: s}
		if err := s.home.Keep(r.Context(), part.FileName(), in); err != nil {
			return err
		}
		kept++
	}
	if kept == 0 {
		return errors.New("choose photos or videos first")
	}
	return nil
}

// room counts what was left today. Zero bytes count a new file.
func (s *Service) room(n int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if today := time.Now().Format(time.DateOnly); s.day != today {
		s.day, s.files, s.bytes = today, 0, 0
	}
	if n == 0 {
		s.files++
	}
	s.bytes += n
	if s.files > mostFiles || s.bytes > mostBytes {
		return errors.New("guests can't leave more today")
	}
	return nil
}

type counted struct {
	in  io.Reader
	s   *Service
	had int64
}

func (c *counted) Read(p []byte) (int, error) {
	n, err := c.in.Read(p)
	c.had += int64(n)
	if c.had > oneFile {
		return 0, errors.New("that file is too big")
	}
	if n > 0 {
		if full := c.s.room(int64(n)); full != nil {
			return 0, full
		}
	}
	return n, err
}

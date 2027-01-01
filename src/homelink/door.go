package homelink

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/bclml/ownbook/src/store"
)

const (
	doorFile   = "computers.json"
	tokenLife  = time.Hour
	maxDevices = 50
	maxName    = 60
	linkPath   = "/link"
)

// Device is a computer that may use this box.
type Device struct {
	ID    string    `json:"id"` // its key
	Name  string    `json:"name"`
	Added time.Time `json:"added"`
}

type doorState struct {
	On      bool     `json:"on"`
	Devices []Device `json:"devices"`
	// Browsers allows devices that only have a browser. See visitor.go.
	Browsers bool `json:"browsers,omitempty"`
	// First is the hash of the code made by Prepare, until it is used.
	First string `json:"first,omitempty"`
}

// Door is where a box lets in computers at home. It is shut until opened.
type Door struct {
	dir, listen string
	handler     http.Handler
	cert        tls.Certificate
	pin         string

	changing sync.Mutex // opening and shutting
	mu       sync.Mutex
	state    doorState
	tokens   map[string]time.Time // expiry
	server   *http.Server
	finder   net.PacketConn
	hall     *hall // for devices elsewhere
	port     uint16

	browsers  *http.Server
	browserAt uint16
}

// NewDoor prepares the door, and opens it if it was open last time.
func NewDoor(dir, listen string, handler http.Handler) (*Door, error) {
	d := &Door{dir: dir, listen: listen, handler: handler, tokens: map[string]time.Time{}}
	data, err := os.ReadFile(filepath.Join(dir, doorFile))
	if err == nil {
		err = json.Unmarshal(data, &d.state)
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("read the linked computers: %w", err)
	}
	if d.state.On {
		if err := d.open(); err != nil {
			return d, err
		}
		if d.state.Browsers {
			if err := d.openBrowsers(); err != nil {
				return d, err
			}
		}
	}
	return d, nil
}

func (d *Door) change(edit func(*doorState) error) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	next := d.state
	next.Devices = slices.Clone(d.state.Devices)
	if err := edit(&next); err != nil {
		return err
	}
	data, err := json.MarshalIndent(next, "", "  ")
	if err != nil {
		return err
	}
	if err := store.Replace(filepath.Join(d.dir, doorFile), data); err != nil {
		return err
	}
	d.state = next
	return nil
}

// Status lists the linked computers, and whether they can connect.
func (d *Door) Status() (open bool, devices []Device) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.server != nil, append([]Device{}, d.state.Devices...)
}

// Set opens or shuts the door, now and after a restart.
func (d *Door) Set(on bool) error {
	d.changing.Lock()
	defer d.changing.Unlock()
	if on {
		if err := d.open(); err != nil {
			return err
		}
	} else if err := errors.Join(d.shutBrowsers(), d.shut()); err != nil {
		return err
	}
	return d.change(func(s *doorState) error { s.On, s.Browsers = on, on && s.Browsers; return nil })
}

func (d *Door) open() error {
	if open, _ := d.Status(); open {
		return nil
	}
	cert, pin, err := certificate(d.dir)
	if err != nil {
		return err
	}
	l, err := net.Listen("tcp4", d.listen)
	if err != nil {
		return fmt.Errorf("let computers at home connect: %w", err)
	}
	at := l.Addr().(*net.TCPAddr)
	finder, err := net.ListenPacket("udp4", at.String())
	if err != nil {
		return errors.Join(err, l.Close())
	}
	server := &http.Server{
		Handler: http.HandlerFunc(d.serve), ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 2 * time.Minute, MaxHeaderBytes: 32 << 10,
		TLSConfig:   &tls.Config{MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{cert}, ClientAuth: tls.RequireAnyClientCert},
		ErrorLog:    silent,
		ConnContext: markAway,
	}
	away := newHall()
	go server.ServeTLS(l, "", "")
	go server.ServeTLS(away, "", "")
	go answerFinders(finder, pin)
	d.mu.Lock()
	defer d.mu.Unlock()
	d.server, d.finder, d.hall, d.port, d.pin = server, finder, away, uint16(at.Port), pin
	return nil
}

func (d *Door) shut() error {
	d.mu.Lock()
	server, finder := d.server, d.finder
	away := d.hall
	d.server, d.finder, d.hall = nil, nil, nil
	clear(d.tokens)
	d.mu.Unlock()
	if server == nil {
		return nil
	}
	return errors.Join(away.Close(), server.Close(), finder.Close())
}

// Close shuts the door until the next start.
func (d *Door) Close() error {
	d.changing.Lock()
	defer d.changing.Unlock()
	return errors.Join(d.shutBrowsers(), d.shut())
}

// Code lets one more computer link within the hour.
func (d *Door) Code() (string, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.server == nil {
		return "", errors.New("let computers at home connect first")
	}
	for token, until := range d.tokens {
		if time.Now().After(until) {
			delete(d.tokens, token)
		}
	}
	if len(d.tokens)+len(d.state.Devices) >= maxDevices {
		return "", errors.New("too many computers are linked")
	}
	c := code{Pin: d.pin, Token: rand.Text(), Addresses: d.addresses()}
	d.tokens[c.Token] = time.Now().Add(tokenLife)
	return c.String(), nil
}

func (d *Door) addresses() []string {
	host, _ := netip.ParseAddrPort(d.listen)
	return addressesOn(host.Addr(), d.port)
}

// addressesOn lists where others at home find something that listens on host.
func addressesOn(host netip.Addr, port uint16) []string {
	if host.IsValid() && !host.IsUnspecified() {
		return []string{netip.AddrPortFrom(host, port).String()}
	}
	out := []string{}
	for _, p := range homeAddresses() {
		if a := p.Addr(); !a.IsLoopback() && len(out) < maxAddresses {
			out = append(out, netip.AddrPortFrom(a, port).String())
		}
	}
	return out
}

// Remove stops a computer from using the box, at once.
func (d *Door) Remove(id string) error {
	return d.change(func(s *doorState) error {
		before := len(s.Devices)
		s.Devices = slices.DeleteFunc(s.Devices, func(v Device) bool { return v.ID == id })
		if len(s.Devices) == before {
			return errors.New("no such computer")
		}
		return nil
	})
}

func (d *Door) serve(w http.ResponseWriter, r *http.Request) {
	from, err := netip.ParseAddrPort(r.RemoteAddr)
	pin := peerPin(r.TLS)
	if err != nil || !atHome(from.Addr()) && !isAway(r) || pin == "" {
		http.Error(w, "not from here", http.StatusForbidden)
		return
	}
	if r.URL.Path == linkPath && !isAway(r) {
		d.link(w, r, pin)
		return
	}
	// Checked on every request, so removing a computer works at once.
	d.mu.Lock()
	at := slices.IndexFunc(d.state.Devices, func(v Device) bool { return v.ID == pin })
	var device Device
	if at >= 0 {
		device = d.state.Devices[at]
	}
	d.mu.Unlock()
	if at < 0 {
		w.Header().Set(unlinkedHeader, "1")
		http.Error(w, "not linked", http.StatusForbidden)
		return
	}
	d.handler.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), deviceKey{}, device)))
}

type linkRequest struct {
	Token string `json:"token"`
	Name  string `json:"name"`
}

func (d *Door) link(w http.ResponseWriter, r *http.Request, pin string) {
	var in linkRequest
	if r.Method != http.MethodPost || json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&in) != nil {
		http.Error(w, "not understood", http.StatusBadRequest)
		return
	}
	d.mu.Lock()
	until, ok := d.tokens[in.Token]
	delete(d.tokens, in.Token) // works once, whatever happens next
	first := d.state.First != "" && subtle.ConstantTimeCompare([]byte(hashToken(in.Token)), []byte(d.state.First)) == 1
	d.mu.Unlock()
	if !first && (!ok || time.Now().After(until)) {
		http.Error(w, "this code was used already, or is too old", http.StatusForbidden)
		return
	}
	if err := d.change(func(s *doorState) error {
		s.Devices = slices.DeleteFunc(s.Devices, func(v Device) bool { return v.ID == pin })
		if first {
			if s.First == "" { // someone else was quicker
				return errors.New("used already")
			}
			s.First = ""
		}
		s.Devices = append(s.Devices, Device{ID: pin, Name: cleanName(in.Name), Added: time.Now().UTC()})
		return nil
	}); err != nil {
		http.Error(w, "the box could not save this computer", http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func cleanName(s string) string {
	s = strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsPrint(r) {
			return r
		}
		return -1
	}, s))
	if r := []rune(s); len(r) > maxName {
		s = string(r[:maxName])
	}
	if s == "" {
		return "A computer"
	}
	return s
}

type deviceKey struct{}

// From returns the linked computer a request came from, if it did.
func From(ctx context.Context) (Device, bool) {
	d, ok := ctx.Value(deviceKey{}).(Device)
	return d, ok
}

// Marked reports whether a request came from a linked computer.
func Marked(ctx context.Context) bool { _, ok := From(ctx); return ok }

package homelink

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/http/httputil"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/bclml/ownbook/src/store"
)

const (
	remoteFile     = "house-box.json"
	dialTimeout    = 3 * time.Second
	phoneStays     = 90 * 24 * 3600 // seconds someone stays signed in on a phone
	unlinkedHeader = "Ownbook-Not-Linked"
)

// Remote is the house's box, as seen from a linked computer.
type Remote struct {
	dir    string
	config *tls.Config
	client *http.Transport

	mu    sync.Mutex
	saved remoteState
	away  func(context.Context) (net.Conn, error) // see away.go
}

type remoteState struct {
	Addresses []string `json:"addresses"`
	Pin       string   `json:"pin"`
}

// Saved returns the box this computer is linked to, or nil if there is none.
func Saved(dir string) (*Remote, error) {
	data, err := os.ReadFile(filepath.Join(dir, remoteFile))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	var s remoteState
	if err == nil {
		err = json.Unmarshal(data, &s)
	}
	if err == nil && (!validPin(s.Pin) || !validAddresses(s.Addresses)) {
		err = errors.New("damaged")
	}
	if err != nil {
		return nil, fmt.Errorf("read which box this computer uses: %w", err)
	}
	return newRemote(dir, s)
}

func newRemote(dir string, s remoteState) (*Remote, error) {
	cert, _, err := certificate(dir)
	if err != nil {
		return nil, err
	}
	r := &Remote{dir: dir, saved: s}
	r.config = &tls.Config{
		MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{cert},
		// The box is known by its key, not by a name someone vouched for.
		InsecureSkipVerify: true,
		VerifyConnection: func(state tls.ConnectionState) error {
			if peerPin(&state) != s.Pin {
				return errors.New("this is not your house's box")
			}
			return nil
		},
	}
	r.client = &http.Transport{DialTLSContext: r.dial, ResponseHeaderTimeout: 5 * time.Minute, IdleConnTimeout: time.Minute}
	return r, nil
}

// Link introduces this computer to a box and remembers it.
func Link(ctx context.Context, dir, typed string) (*Remote, error) {
	c, err := parseCode(typed)
	if err != nil {
		return nil, err
	}
	r, err := newRemote(dir, remoteState{Addresses: c.Addresses, Pin: c.Pin})
	if err != nil {
		return nil, err
	}
	name := os.Getenv("OWNBOOK_NAME") // the phone app knows a better one
	if name == "" {
		name, _ = os.Hostname()
	}
	body, err := json.Marshal(linkRequest{Token: c.Token, Name: name})
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://box"+linkPath, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	res, err := r.client.RoundTrip(req)
	if err != nil {
		return nil, errors.New("could not reach the box; check that it is on and that both computers use the same home network")
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusNoContent {
		why, _ := io.ReadAll(io.LimitReader(res.Body, 200))
		return nil, errors.New(strings.TrimSpace(string(why)))
	}
	return r, r.save()
}

func (r *Remote) save() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	data, err := json.Marshal(r.saved)
	if err != nil {
		return err
	}
	return store.Replace(filepath.Join(r.dir, remoteFile), data)
}

// Forget makes this computer independent of the box.
func (r *Remote) Forget() error {
	r.client.CloseIdleConnections()
	return os.Remove(filepath.Join(r.dir, remoteFile))
}

// dialHome tries the addresses that worked before, then asks the network.
func (r *Remote) dialHome(ctx context.Context) (net.Conn, error) {
	r.mu.Lock()
	known, pin := r.saved.Addresses, r.saved.Pin
	r.mu.Unlock()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	type result struct {
		conn net.Conn
		err  error
	}
	results := make(chan result, len(known))
	for _, at := range known {
		go func() {
			c, err := r.try(ctx, at)
			results <- result{c, err}
		}()
	}
	err := errors.New("the box has no known address")
	for n := range known {
		got := <-results
		if got.err != nil {
			err = got.err
			continue
		}
		go func() { // close any that also got through
			for range len(known) - n - 1 {
				if late := <-results; late.conn != nil {
					late.conn.Close()
				}
			}
		}()
		return got.conn, nil
	}
	port := uint16(4751)
	if len(known) > 0 {
		port = netip.MustParseAddrPort(known[0]).Port()
	}
	at, ok := find(ctx, pin, port)
	if !ok {
		return nil, err
	}
	c, err := r.try(ctx, at.String())
	if err != nil {
		return nil, err
	}
	r.mu.Lock()
	r.saved.Addresses = append([]string{at.String()}, known[:min(len(known), maxAddresses-1)]...)
	r.mu.Unlock()
	return c, r.save()
}

func (r *Remote) try(ctx context.Context, at string) (net.Conn, error) {
	ctx, cancel := context.WithTimeout(ctx, dialTimeout)
	defer cancel()
	return (&tls.Dialer{Config: r.config}).DialContext(ctx, "tcp4", at)
}

// SessionCookie holds a sign-in between a linked computer and the box.
const SessionCookie = "ownbook-person"

// Handler passes the page's requests on to the box. Problems are given to fail.
// Browsers send a page every cookie of all programs on the same computer, so
// only the sign-in is passed on. In the browser it is called cookie.
func (r *Remote) Handler(cookie string, fail func(http.ResponseWriter, string)) http.Handler {
	return &httputil.ReverseProxy{
		Transport: r.client,
		Rewrite: func(p *httputil.ProxyRequest) {
			p.SetURL(&url.URL{Scheme: "https", Host: "box"})
			p.Out.Host = p.In.Host // the box compares it with where the page came from
			p.Out.Header.Del("Cookie")
			if c, err := p.In.Cookie(cookie); err == nil {
				p.Out.AddCookie(&http.Cookie{Name: SessionCookie, Value: c.Value})
			}
		},
		ModifyResponse: func(res *http.Response) error {
			if res.Header.Get(unlinkedHeader) != "" {
				return errNotLinked
			}
			given := res.Cookies()
			res.Header.Del("Set-Cookie")
			for _, c := range given {
				if c.Name == SessionCookie {
					c.Name = cookie
					if runtime.GOOS == "android" && c.MaxAge == 0 {
						c.MaxAge = phoneStays // only this app can read it
					}
					res.Header.Add("Set-Cookie", c.String())
				}
			}
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, err error) {
			if errors.Is(err, errNotLinked) {
				fail(w, err.Error())
				return
			}
			fail(w, "Can't reach your household's box. Check that it is on and that you're on your home network.")
		},
		ErrorLog: silent,
	}
}

var errNotLinked = errors.New("This computer was removed from your household's box.")

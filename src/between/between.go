// Package between is how one friend's box asks another for something over the
// private network. Each feature that uses it has a switch per friend, and who
// is asking always comes from the network, never from what they say.
package between

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/bclml/yourbook/src/identity"
	"github.com/bclml/yourbook/src/mesh"
	"github.com/bclml/yourbook/src/share"
)

const (
	boxNumber  = 1
	patience   = 15 * time.Second
	maxRequest = 700 << 10
	maxAnswer  = 2 << 20
	stalled    = time.Minute
)

// Refused is an answer a friend's box may show to the person who asked.
type Refused struct{ Why string }

func (r Refused) Error() string { return r.Why }

// ErrNewer makes a handler answer with a value that is newer than what was sent.
var ErrNewer = errors.New("newer")

// Door serves one feature to friends.
type Door struct {
	node    *mesh.Node
	feature share.Feature
	mux     *http.ServeMux
	server  *http.Server
}

// NewDoor prepares a door. Add what it answers, then open it.
func NewDoor(node *mesh.Node, f share.Feature) *Door {
	return &Door{node: node, feature: f, mux: http.NewServeMux()}
}

// Open starts answering.
func (d *Door) Open() error {
	l, err := d.node.Listen(d.feature)
	if err != nil {
		return err
	}
	d.server = &http.Server{Handler: d.mux, ReadTimeout: patience, WriteTimeout: patience, IdleTimeout: time.Minute, MaxHeaderBytes: 8 << 10}
	go d.server.Serve(l)
	return nil
}

// Close stops answering.
func (d *Door) Close() error {
	if d == nil || d.server == nil {
		return nil
	}
	return d.server.Close()
}

func (d *Door) who(w http.ResponseWriter, r *http.Request) (identity.Contact, string, bool) {
	at, err := netip.ParseAddrPort(r.RemoteAddr)
	if err == nil {
		if c, ok := d.node.FriendAt(at.Addr(), d.feature); ok {
			if fp, err := c.Fingerprint(); err == nil {
				return c, fp, true
			}
		}
	}
	http.Error(w, "not shared with you", http.StatusForbidden)
	return identity.Contact{}, "", false
}

// Who is a friend at the door.
type Who struct {
	ID      string
	Contact identity.Contact
}

// On adds something friends can ask.
func On[In, Out any](d *Door, path string, do func(context.Context, Who, In) (Out, error)) {
	d.mux.HandleFunc("POST "+path, func(w http.ResponseWriter, r *http.Request) {
		c, id, ok := d.who(w, r)
		if !ok {
			return
		}
		var in In
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, maxRequest)).Decode(&in) != nil {
			http.Error(w, "not understood", http.StatusBadRequest)
			return
		}
		out, err := do(r.Context(), Who{id, c}, in)
		var refused Refused
		switch {
		case errors.Is(err, ErrNewer):
			w.WriteHeader(http.StatusConflict)
		case errors.As(err, &refused):
			w.WriteHeader(http.StatusUnprocessableEntity)
			json.NewEncoder(w).Encode(refused.Why)
			return
		case err != nil: // what went wrong here is not their business
			http.Error(w, "not available", http.StatusNotFound)
			return
		}
		json.NewEncoder(w).Encode(out)
	})
}

// File adds a file friends can fetch, in parts if they like.
func File(d *Door, path string, open func(who Who, query func(string) string) (content io.ReadSeekCloser, err error)) {
	d.mux.HandleFunc("GET "+path, func(w http.ResponseWriter, r *http.Request) {
		c, id, ok := d.who(w, r)
		if !ok {
			return
		}
		in, err := open(Who{id, c}, r.URL.Query().Get)
		if err != nil {
			http.Error(w, "not available", http.StatusNotFound)
			return
		}
		defer in.Close()
		w.Header().Set("Content-Type", "application/octet-stream")
		http.ServeContent(steady{w}, r, "", time.Time{}, in)
	})
}

// steady lets a big file take its time, but gives up when nothing is taken.
type steady struct{ http.ResponseWriter }

func (s steady) Write(p []byte) (int, error) {
	http.NewResponseController(s.ResponseWriter).SetWriteDeadline(time.Now().Add(stalled))
	return s.ResponseWriter.Write(p)
}

// Friend finds someone this person trusts.
func Friend(node *mesh.Node, id string) (identity.Contact, error) {
	for _, c := range node.Friends() {
		if fp, err := c.Fingerprint(); err == nil && fp == id {
			return c, nil
		}
	}
	return identity.Contact{}, errors.New("you are not friends")
}

func transport(node *mesh.Node, c identity.Contact, f share.Feature) *http.Transport {
	return &http.Transport{DisableKeepAlives: true, DisableCompression: true, ResponseHeaderTimeout: patience, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return node.Dial(ctx, c.DeviceAddress(boxNumber), f)
	}}
}

// Ask asks a friend's box. Newer reports that it answered with ErrNewer.
func Ask(ctx context.Context, node *mesh.Node, c identity.Contact, f share.Feature, path string, in, out any) (newer bool, err error) {
	ctx, cancel := context.WithTimeout(ctx, patience)
	defer cancel()
	body, err := json.Marshal(in)
	if err != nil {
		return false, err
	}
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://friend"+path, bytes.NewReader(body))
	if err != nil {
		return false, err
	}
	res, err := transport(node, c, f).RoundTrip(r)
	if err != nil {
		return false, errors.New(c.Name() + "'s box can't be reached now")
	}
	defer res.Body.Close()
	answer := json.NewDecoder(io.LimitReader(res.Body, maxAnswer))
	switch res.StatusCode {
	case http.StatusOK, http.StatusConflict:
		return res.StatusCode == http.StatusConflict, answer.Decode(out)
	case http.StatusUnprocessableEntity:
		why := ""
		if answer.Decode(&why) == nil && why != "" {
			return false, errors.New(c.Name() + "'s box says: " + strings.ToValidUTF8(why[:min(len(why), 200)], ""))
		}
	case http.StatusForbidden, http.StatusNotFound:
		return false, errors.New("that is no longer shared with you")
	}
	return false, errors.New("their box did not accept it")
}

// Fetch passes a friend's file on to a browser. As sets how the browser must
// treat it, whatever the friend's box says.
func Fetch(w http.ResponseWriter, r *http.Request, node *mesh.Node, c identity.Contact, f share.Feature, path string, as func(http.Header)) error {
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://friend"+path, nil)
	if err != nil {
		return err
	}
	if part := r.Header.Get("Range"); part != "" {
		req.Header.Set("Range", part)
	}
	res, err := transport(node, c, f).RoundTrip(req)
	if err != nil {
		return errors.New(c.Name() + "'s box can't be reached now")
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK && res.StatusCode != http.StatusPartialContent {
		return errors.New("that is not available")
	}
	for _, h := range []string{"Content-Length", "Content-Range", "Accept-Ranges"} {
		if v := res.Header.Get(h); v != "" {
			w.Header().Set(h, v)
		}
	}
	as(w.Header())
	w.WriteHeader(res.StatusCode)
	watch := time.AfterFunc(stalled, cancel)
	defer watch.Stop()
	buf := make([]byte, 64<<10)
	for {
		n, err := res.Body.Read(buf)
		if n > 0 {
			watch.Reset(stalled)
			if _, err := w.Write(buf[:n]); err != nil {
				return nil // the browser went away
			}
		}
		if err != nil {
			return nil
		}
	}
}

// Everyone asks all friends' boxes that are connected at the same time, and
// leaves out those that don't answer.
func Everyone[Out any](ctx context.Context, node *mesh.Node, f share.Feature, path string, in any, each func(Who, Out)) {
	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	var mu sync.Mutex
	var all sync.WaitGroup
	for _, c := range slices.Clone(node.Friends()) {
		if !node.Connected(c) {
			continue
		}
		all.Go(func() {
			id, err := c.Fingerprint()
			if err != nil {
				return
			}
			var out Out
			if _, err := Ask(ctx, node, c, f, path, in, &out); err != nil {
				return
			}
			mu.Lock()
			defer mu.Unlock()
			each(Who{id, c}, out)
		})
	}
	all.Wait()
}

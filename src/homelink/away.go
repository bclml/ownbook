package homelink

import (
	"context"
	"crypto/tls"
	"errors"
	"net"
	"net/http"
	"sync"
	"time"
)

// Linked devices can also come in from elsewhere, through the private network
// of the person who uses them. The same key check as at home happens inside
// that connection, so unlinking a device also ends this.

// Enter lets in a connection that came through a person's private network.
func (d *Door) Enter(c net.Conn) {
	d.mu.Lock()
	hall := d.hall
	d.mu.Unlock()
	if hall == nil || !hall.put(fromAway{c}) {
		c.Close()
	}
}

// hall hands such connections to the door's server.
type hall struct {
	waiting chan net.Conn
	closed  chan struct{}
	once    sync.Once
}

func newHall() *hall { return &hall{waiting: make(chan net.Conn), closed: make(chan struct{})} }

func (h *hall) put(c net.Conn) bool {
	select {
	case h.waiting <- c:
		return true
	case <-h.closed:
	case <-time.After(5 * time.Second):
	}
	return false
}

func (h *hall) Accept() (net.Conn, error) {
	select {
	case c := <-h.waiting:
		return c, nil
	case <-h.closed:
		return nil, net.ErrClosed
	}
}

func (h *hall) Close() error   { h.once.Do(func() { close(h.closed) }); return nil }
func (h *hall) Addr() net.Addr { return &net.TCPAddr{} }

type fromAway struct{ net.Conn }

type awayKey struct{}

// markAway remembers for each request how its connection came in.
func markAway(ctx context.Context, c net.Conn) context.Context {
	if t, ok := c.(*tls.Conn); ok {
		if _, away := t.NetConn().(fromAway); away {
			return context.WithValue(ctx, awayKey{}, true)
		}
	}
	return ctx
}

func isAway(r *http.Request) bool { return r.Context().Value(awayKey{}) != nil }

// homeFirst is how long the home network gets before looking further.
const homeFirst = 800 * time.Millisecond

// SetAway gives a way to reach the box from elsewhere, or nil for none.
func (r *Remote) SetAway(dial func(context.Context) (net.Conn, error)) {
	r.mu.Lock()
	r.away = dial
	r.mu.Unlock()
	r.client.CloseIdleConnections()
}

// dial finds the box at home, or else from elsewhere.
func (r *Remote) dial(ctx context.Context, _, _ string) (net.Conn, error) {
	r.mu.Lock()
	away := r.away
	r.mu.Unlock()
	if away == nil {
		return r.dialHome(ctx)
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	type result struct {
		conn net.Conn
		err  error
	}
	results := make(chan result, 2)
	homeFailed := make(chan struct{})
	go func() {
		c, err := r.dialHome(ctx)
		if err != nil {
			close(homeFailed)
		}
		results <- result{c, err}
	}()
	go func() {
		select {
		case <-homeFailed:
		case <-time.After(homeFirst):
		}
		if ctx.Err() != nil {
			results <- result{nil, ctx.Err()}
			return
		}
		c, err := away(ctx)
		if err == nil {
			secure := tls.Client(c, r.config)
			hello, done := context.WithTimeout(ctx, 20*time.Second)
			err = secure.HandshakeContext(hello)
			done()
			if err != nil {
				c.Close()
			} else {
				results <- result{secure, nil}
				return
			}
		}
		results <- result{nil, err}
	}()
	var problems []error
	for n := range 2 {
		got := <-results
		if got.err != nil {
			problems = append(problems, got.err)
			continue
		}
		if n == 0 {
			go func() { // the other one may still get through
				if late := <-results; late.conn != nil {
					late.conn.Close()
				}
			}()
		}
		return got.conn, nil
	}
	return nil, errors.Join(problems...)
}

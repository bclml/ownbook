package mesh

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/netip"
	"reflect"
	"sync"
	"time"
	"unsafe"

	"github.com/bclml/yourbook/src/board"
	"github.com/bclml/yourbook/src/netinfo"
	"github.com/slackhq/nebula"
	"github.com/slackhq/nebula/udp"
)

// sharedConn lets YourBook ask an address service a question over the overlay's
// own connection. A home router, or an internet provider that shares addresses,
// gives every connection its own outside port, so asking from any other
// connection would return a port that friends cannot use.
type sharedConn struct {
	udp.Conn
	mu      sync.Mutex
	waiting map[string]chan netip.AddrPort // by question
	asks    chan boardAsk                  // nil unless this box keeps a notice board
	carry   carrying
}

type boardAsk struct {
	from   netip.AddrPort
	packet []byte
}

func (c *sharedConn) ListenOut(r udp.EncReader, flush func()) error {
	return c.Conn.ListenOut(func(from netip.AddrPort, packet []byte) {
		if board.IsPacket(packet) {
			select {
			case c.asks <- boardAsk{from, bytes.Clone(packet)}:
			default: // too busy, or no board here: they will try again
			}
			return
		}
		// Overlay packets never look like these answers.
		if !netinfo.IsAnswer(packet) {
			// Only helpers pass traffic on, and they never use helpers themselves.
			if c.asks != nil && carried(packet) && !c.carry.allow(len(packet)) {
				return
			}
			r(from, packet)
			return
		}
		id, outside, err := netinfo.ParseAnswer(packet)
		if err != nil {
			return
		}
		c.mu.Lock()
		defer c.mu.Unlock()
		// The question is a secret random number, so only the service asked can answer.
		if answer, ok := c.waiting[id]; ok {
			delete(c.waiting, id)
			answer <- outside
		}
	}, flush)
}

// answerAsks runs apart from the overlay, so that a flood of requests can't slow
// down friends.
func (c *sharedConn) answerAsks(stop <-chan struct{}, answer func([]byte) []byte) {
	for {
		select {
		case <-stop:
			return
		case a := <-c.asks:
			if out := answer(a.packet); out != nil {
				c.WriteTo(out, a.from)
			}
		}
	}
}

// Outside asks a service which internet address and port friends see this node
// at. Asking also keeps that address in use.
func (n *Node) Outside(ctx context.Context, service netip.AddrPort) (netip.AddrPort, error) {
	const tries, wait = 6, 500 * time.Millisecond
	c := n.conn
	question, id := netinfo.NewQuestion()
	answer := make(chan netip.AddrPort, 1)
	c.mu.Lock()
	c.waiting[id] = answer
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		delete(c.waiting, id)
		c.mu.Unlock()
	}()
	for range tries { // packets get lost
		if err := c.WriteTo(question, service); err != nil {
			return netip.AddrPort{}, err
		}
		select {
		case outside := <-answer:
			return outside, nil
		case <-ctx.Done():
			return netip.AddrPort{}, ctx.Err()
		case <-time.After(wait):
		}
	}
	return netip.AddrPort{}, errors.New("the address service did not answer")
}

// shareConn puts a sharedConn around the connection Nebula reads from. Nebula
// has no setting for this, so it reaches into unexported fields, before any
// traffic starts. It fails clearly if a new Nebula version moves them.
func shareConn(control *nebula.Control, listen string) (_ *sharedConn, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("this version of Nebula is not supported: %v", r)
		}
	}()
	overlay := field(reflect.ValueOf(control).Elem(), "f").Elem()
	outside := field(overlay, "outside")
	shared := &sharedConn{Conn: &guard{Conn: outside.Interface().(udp.Conn)}, waiting: map[string]chan netip.AddrPort{}}
	if behindRouter != nil {
		shared.Conn = behindRouter(listen, shared.Conn)
	}
	replacement := reflect.ValueOf(udp.Conn(shared))
	outside.Set(replacement)
	field(overlay, "writers").Index(0).Set(replacement)
	handshakes := field(overlay, "handshakeManager").Elem()
	field(handshakes, "outside").Set(replacement)
	punchy := field(field(overlay, "connectionManager").Elem(), "punchy").Elem()
	field(punchy, "punchConn").Set(replacement)
	return shared, nil
}

// behindRouter is set only in tests, to imitate a home router.
var behindRouter func(listen string, c udp.Conn) udp.Conn

func field(v reflect.Value, name string) reflect.Value {
	f := v.FieldByName(name)
	return reflect.NewAt(f.Type(), unsafe.Pointer(f.UnsafeAddr())).Elem()
}

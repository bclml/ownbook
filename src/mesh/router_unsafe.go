//go:build attacktest

package mesh

import (
	"errors"
	"net"
	"net/netip"
	"sync"

	"github.com/slackhq/nebula/udp"
)

var routers sync.Map // listen address to whether it has one outside port

// PutBehindRouter makes a node started on this address behave as if behind a
// strict shared address, as on Starlink: it gets a different outside port, and
// nobody gets in unless it contacted exactly their address and port first.
func PutBehindRouter(listen string) { routers.Store(listen, true) }

// PutBehindStrictestRouter is worse: each place that is contacted sees another
// outside port, so two such homes can never connect directly.
func PutBehindStrictestRouter(listen string) { routers.Store(listen, false) }

// KeepApart makes two nodes unable to reach each other directly, as if each was
// at its own home without internet. Anything else between them still works.
func KeepApart(a, b string) {
	apart.Store(a, netip.MustParseAddrPort(b))
	apart.Store(b, netip.MustParseAddrPort(a))
}

var apart sync.Map // listen address to the one it can't reach

type cut struct {
	udp.Conn
	other netip.AddrPort
}

func (c *cut) WriteTo(b []byte, to netip.AddrPort) error {
	if netip.AddrPortFrom(to.Addr().Unmap(), to.Port()) == c.other {
		return nil // lost on the way
	}
	return c.Conn.WriteTo(b, to)
}

func (c *cut) WriteBatch(packets [][]byte, to []netip.AddrPort) (int, error) {
	for i, p := range packets {
		if err := c.WriteTo(p, to[i]); err != nil {
			return i, err
		}
	}
	return len(packets), nil
}

func init() {
	behindRouter = func(listen string, c udp.Conn) udp.Conn {
		if other, ok := apart.Load(listen); ok {
			return &cut{c, other.(netip.AddrPort)}
		}
		one, ok := routers.Load(listen)
		if !ok {
			return c
		}
		if !one.(bool) {
			return &strictest{Conn: c, outside: map[netip.AddrPort]*net.UDPConn{}, in: make(chan packet, 1000), closed: make(chan struct{})}
		}
		outside, err := net.ListenUDP("udp4", net.UDPAddrFromAddrPort(netip.MustParseAddrPort("127.0.0.1:0")))
		if err != nil {
			panic(err)
		}
		return &router{Conn: c, outside: outside, contacted: map[netip.AddrPort]bool{}}
	}
}

type router struct {
	udp.Conn
	outside   *net.UDPConn
	mu        sync.Mutex
	contacted map[netip.AddrPort]bool
}

func (r *router) WriteTo(b []byte, to netip.AddrPort) error {
	to = netip.AddrPortFrom(to.Addr().Unmap(), to.Port())
	r.mu.Lock()
	r.contacted[to] = true
	r.mu.Unlock()
	_, err := r.outside.WriteToUDPAddrPort(b, to)
	return err
}

func (r *router) WriteBatch(packets [][]byte, to []netip.AddrPort) (int, error) {
	sent := 0
	for i, p := range packets {
		if r.WriteTo(p, to[i]) == nil {
			sent++
		}
	}
	return sent, nil
}

func (r *router) ListenOut(read udp.EncReader, flush func()) error {
	b := make([]byte, udp.MTU)
	for {
		n, from, err := r.outside.ReadFromUDPAddrPort(b)
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return err
			}
			continue // Windows reports unreachable peers here
		}
		from = netip.AddrPortFrom(from.Addr().Unmap(), from.Port())
		r.mu.Lock()
		ok := r.contacted[from]
		r.mu.Unlock()
		if ok {
			read(from, b[:n])
			flush()
		}
	}
}

func (r *router) Close() error {
	r.outside.Close()
	return r.Conn.Close()
}

type packet struct {
	data []byte
	from netip.AddrPort
}

type strictest struct {
	udp.Conn
	mu      sync.Mutex
	outside map[netip.AddrPort]*net.UDPConn // by the place it leads to
	in      chan packet
	closed  chan struct{}
	once    sync.Once
}

func (r *strictest) WriteTo(b []byte, to netip.AddrPort) error {
	to = netip.AddrPortFrom(to.Addr().Unmap(), to.Port())
	r.mu.Lock()
	defer r.mu.Unlock()
	c := r.outside[to]
	if c == nil {
		var err error
		if c, err = net.ListenUDP("udp4", net.UDPAddrFromAddrPort(netip.MustParseAddrPort("127.0.0.1:0"))); err != nil {
			return err
		}
		r.outside[to] = c
		go r.read(c, to)
	}
	_, err := c.WriteToUDPAddrPort(b, to)
	return err
}

func (r *strictest) read(c *net.UDPConn, only netip.AddrPort) {
	b := make([]byte, udp.MTU)
	for {
		n, from, err := c.ReadFromUDPAddrPort(b)
		if errors.Is(err, net.ErrClosed) {
			return
		}
		if err != nil || netip.AddrPortFrom(from.Addr().Unmap(), from.Port()) != only {
			continue
		}
		select {
		case r.in <- packet{append([]byte{}, b[:n]...), only}:
		case <-r.closed:
			return
		}
	}
}

func (r *strictest) WriteBatch(packets [][]byte, to []netip.AddrPort) (int, error) {
	sent := 0
	for i, p := range packets {
		if r.WriteTo(p, to[i]) == nil {
			sent++
		}
	}
	return sent, nil
}

func (r *strictest) ListenOut(read udp.EncReader, flush func()) error {
	for {
		select {
		case p := <-r.in:
			read(p.from, p.data)
			flush()
		case <-r.closed:
			return net.ErrClosed
		}
	}
}

func (r *strictest) Close() error {
	r.once.Do(func() { close(r.closed) })
	r.mu.Lock()
	for _, c := range r.outside {
		c.Close()
	}
	r.mu.Unlock()
	return r.Conn.Close()
}

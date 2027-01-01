//go:build attacktest

package mesh

import (
	"errors"
	"net"
	"net/netip"
	"sync"

	"github.com/slackhq/nebula/udp"
)

var routers sync.Map // listen address to true

// PutBehindRouter makes a node started on this address behave as if behind a
// strict shared address, as on Starlink: it gets a different outside port, and
// nobody gets in unless it contacted exactly their address and port first.
func PutBehindRouter(listen string) { routers.Store(listen, true) }

func init() {
	behindRouter = func(listen string, c udp.Conn) udp.Conn {
		if _, ok := routers.Load(listen); !ok {
			return c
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

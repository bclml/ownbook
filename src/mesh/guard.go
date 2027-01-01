package mesh

import (
	"net"
	"net/netip"
	"runtime"
	"sync"
	"sync/atomic"
	"time"

	"github.com/slackhq/nebula/udp"
)

// guard closes a connection only when nobody uses it any more.
//
// Nebula's connection on Windows shares memory with the system, and gives it
// back while closing. Whoever was still reading or sending then touched memory
// that was gone, which ends the whole program: one person's section going to
// sleep could take the box down for everybody. On Linux, closing under a reader
// can leave it waiting for ever. So first nothing new is sent, then the reader
// is woken and leaves, and only then the connection is closed.
type guard struct {
	udp.Conn
	using   sync.RWMutex // held for reading while something is sent
	closed  bool
	closing atomic.Bool
	reading chan struct{} // closed when the reader has left; nil without one
}

// patience is how long closing waits for a reader that is busy elsewhere. It
// then finds the connection closed by itself.
const patience = 5 * time.Second

type shutdowner interface{ Shutdown() error }

func (g *guard) WriteTo(b []byte, to netip.AddrPort) error {
	g.using.RLock()
	defer g.using.RUnlock()
	if g.closed {
		return net.ErrClosed
	}
	return g.Conn.WriteTo(b, to)
}

func (g *guard) WriteBatch(packets [][]byte, to []netip.AddrPort) (int, error) {
	g.using.RLock()
	defer g.using.RUnlock()
	if g.closed {
		return 0, net.ErrClosed
	}
	return g.Conn.WriteBatch(packets, to)
}

func (g *guard) ListenOut(read udp.EncReader, flush func()) (err error) {
	done := make(chan struct{})
	g.using.Lock()
	if g.closed {
		g.using.Unlock()
		return net.ErrClosed
	}
	g.reading = done
	g.using.Unlock()
	defer close(done)

	_, leavesByItself := g.Conn.(shutdowner)
	leaving := false
	defer func() {
		if leaving { // any other panic goes on
			_ = recover()
			err = net.ErrClosed
		}
	}()
	return g.Conn.ListenOut(func(from netip.AddrPort, packet []byte) {
		if !g.closing.Load() {
			read(from, packet)
			return
		}
		if !leavesByItself {
			// The loop around this has no other way out. It holds nothing now.
			leaving = true
			panic("the connection closes")
		}
	}, flush)
}

func (g *guard) Close() error {
	g.closing.Store(true)
	g.using.Lock() // waits for what is being sent
	before, reading := g.closed, g.reading
	g.closed = true
	g.using.Unlock()
	if before {
		return nil
	}
	if reading != nil {
		g.wake(reading)
	}
	return g.Conn.Close()
}

// wake gets the reader to leave.
func (g *guard) wake(reading <-chan struct{}) {
	late := time.After(patience)
	if s, ok := g.Conn.(shutdowner); ok {
		_ = s.Shutdown() // closing reports what matters
		select {
		case <-reading:
		case <-late:
		}
		return
	}
	if runtime.GOOS != "windows" {
		return // these can be closed under a reader
	}
	at, err := g.Conn.LocalAddr()
	if err != nil {
		return
	}
	if at.Addr().IsUnspecified() {
		at = netip.AddrPortFrom(netip.AddrFrom4([4]byte{127, 0, 0, 1}), at.Port())
	}
	c, err := net.DialUDP("udp", nil, net.UDPAddrFromAddrPort(at))
	if err != nil {
		return
	}
	defer c.Close()
	for {
		_, _ = c.Write([]byte{0}) // what it holds doesn't matter, and it is sent again
		select {
		case <-reading:
			return
		case <-late:
			return
		case <-time.After(50 * time.Millisecond):
		}
	}
}

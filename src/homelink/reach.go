package homelink

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Many computers have a firewall that lets nobody in, above all on Wi-Fi that
// Windows calls public. Then a phone can't connect to the box. But a firewall
// does let a computer connect to others, and lets their answers in. So the box
// then connects to the phone instead:
//
//  1. The phone can't reach the box. It waits at a port next to the box's.
//  2. The box sends a small packet to its own home network: to each address
//     while a code for connecting is fresh, and to linked devices it hasn't
//     heard from. The phone answers with the port where it takes connections.
//  3. The box connects there and leaves the connection waiting. When the phone
//     uses it, the box at once makes the next one.
//
// Inside such a connection everything is as usual: the phone is the one that
// asks, and both check each other's key. So nothing trusts these packets. The
// worst that a stranger at home can do with them is to get a connection that
// the box then refuses.
const (
	boxCalls     = "ownbook-box?"
	deviceWaits  = "ownbook-box!"
	pairingLasts = 10 * time.Minute // how long the box looks for a new device
	maxCalled    = maxDevices
	waitForBox   = 6 * time.Second
	waitToLink   = 15 * time.Second
)

// usable keeps the addresses where others can find this computer: a real home
// network if there is one. Adapters without a network give themselves 169.254.
func usable(all []netip.Prefix) []netip.Prefix {
	var home, other []netip.Prefix
	for _, p := range all {
		if a := p.Addr(); a.IsPrivate() {
			home = append(home, p)
		} else if a.IsLinkLocalUnicast() {
			other = append(other, p)
		}
	}
	if len(home) > 0 {
		return home
	}
	return other
}

// neighbours are the addresses next to this computer's own, at most 254 for
// each network.
func neighbours(host netip.Addr) []netip.Addr {
	if host.IsValid() && !host.IsUnspecified() {
		return []netip.Addr{host}
	}
	out, seen := []netip.Addr{}, map[netip.Addr]bool{}
	for _, p := range usable(homeAddresses()) {
		if p.Addr().IsLinkLocalUnicast() {
			continue
		}
		near := netip.PrefixFrom(p.Addr(), max(p.Bits(), 24)).Masked()
		for a := near.Addr().Next(); near.Contains(a) && near.Contains(a.Next()); a = a.Next() {
			if a != p.Addr() && !seen[a] {
				seen[a] = true
				out = append(out, a)
			}
		}
	}
	return out
}

// caller is the box's side.
type caller struct {
	door *Door
	hall *hall
	host netip.Addr
	port uint16 // where devices wait for a packet
	pin  string

	mu     sync.Mutex
	called map[netip.Addr]bool // devices with a connection that waits
}

func (c *caller) run(ctx context.Context) {
	from := netip.IPv4Unspecified()
	if c.host.IsValid() {
		from = c.host
	}
	out, err := net.ListenPacket("udp4", netip.AddrPortFrom(from, 0).String())
	if err != nil {
		return
	}
	defer out.Close()
	defer context.AfterFunc(ctx, func() { out.Close() })()
	go c.answers(ctx, out)
	last := map[netip.Addr]time.Time{}
	var lastAll time.Time
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		pairing, devices := c.door.missing()
		every := 10 * time.Minute
		if pairing {
			every = 3 * time.Second
		}
		for _, d := range devices {
			every = min(every, max(time.Minute, d.silent/10))
			if d.at.IsValid() && !c.has(d.at) && time.Since(last[d.at]) >= min(max(4*time.Second, d.silent/10), time.Minute) {
				last[d.at] = time.Now()
				c.ask(out, d.at)
			}
		}
		if (pairing || len(devices) > 0) && time.Since(lastAll) >= every {
			lastAll = time.Now()
			for _, a := range neighbours(c.host) {
				c.ask(out, a)
				time.Sleep(time.Millisecond) // gently
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func (c *caller) ask(out net.PacketConn, at netip.Addr) {
	out.WriteTo([]byte(boxCalls+c.pin), net.UDPAddrFromAddrPort(netip.AddrPortFrom(at, c.port)))
}

func (c *caller) has(at netip.Addr) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.called[at]
}

func (c *caller) answers(ctx context.Context, in net.PacketConn) {
	buf := make([]byte, 256)
	for {
		n, from, err := in.ReadFrom(buf)
		if ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
			return
		}
		if err != nil { // Windows reports closed ports of others here
			time.Sleep(10 * time.Millisecond)
			continue
		}
		port, ok := strings.CutPrefix(string(buf[:n]), deviceWaits+c.pin+" ")
		number, err := strconv.ParseUint(port, 10, 16)
		at, err2 := netip.ParseAddrPort(from.String())
		if !ok || err != nil || err2 != nil || number < 1024 || !atHome(at.Addr()) {
			continue
		}
		who := at.Addr().Unmap()
		c.mu.Lock()
		if !c.called[who] && len(c.called) < maxCalled {
			c.called[who] = true
			go c.call(ctx, netip.AddrPortFrom(who, uint16(number)))
		}
		c.mu.Unlock()
	}
}

// call keeps one connection waiting at a device, until it isn't there anymore.
func (c *caller) call(ctx context.Context, at netip.AddrPort) {
	defer func() {
		c.mu.Lock()
		delete(c.called, at.Addr())
		c.mu.Unlock()
	}()
	dialer := net.Dialer{Timeout: dialTimeout, KeepAlive: time.Minute} // rarely, as it wakes a phone
	for ctx.Err() == nil {
		conn, err := dialer.DialContext(ctx, "tcp4", at.String())
		if err != nil {
			return
		}
		stop := context.AfterFunc(ctx, func() { conn.Close() })
		first := make([]byte, 1)
		_, err = conn.Read(first)
		stop()
		if err != nil {
			conn.Close()
			return
		}
		go func() {
			if !c.hall.put(&calledBack{Conn: conn, first: first}) {
				conn.Close()
			}
		}()
		time.Sleep(5 * time.Millisecond) // nobody can make the box do this without end
	}
}

// calledBack is a connection that the box made, and the device uses. Its first
// byte was read already.
type calledBack struct {
	net.Conn
	first []byte
}

func (c *calledBack) Read(p []byte) (int, error) {
	if len(c.first) > 0 && len(p) > 0 {
		n := copy(p, c.first)
		c.first = c.first[n:]
		return n, nil
	}
	return c.Conn.Read(p)
}

// waiter is the device's side.
type waiter struct {
	packets net.PacketConn
	conns   net.Listener
	parked  chan net.Conn
}

func waitAt(host netip.Addr, port uint16, pin string) (*waiter, error) {
	packets, err := net.ListenPacket("udp4", netip.AddrPortFrom(host, port).String())
	if err != nil {
		return nil, err
	}
	conns, err := net.Listen("tcp4", netip.AddrPortFrom(host, 0).String())
	if err != nil {
		return nil, errors.Join(err, packets.Close())
	}
	w := &waiter{packets, conns, make(chan net.Conn, 4)}
	go w.answer(pin)
	go w.accept()
	return w, nil
}

func (w *waiter) answer(pin string) {
	buf := make([]byte, 256)
	reply := fmt.Appendf(nil, "%s%s %d", deviceWaits, pin, w.conns.Addr().(*net.TCPAddr).Port)
	for {
		n, from, err := w.packets.ReadFrom(buf)
		if errors.Is(err, net.ErrClosed) {
			return
		}
		if err != nil {
			time.Sleep(10 * time.Millisecond)
			continue
		}
		if at, err := netip.ParseAddrPort(from.String()); err == nil && atHome(at.Addr()) && string(buf[:n]) == boxCalls+pin {
			w.packets.WriteTo(reply, from)
		}
	}
}

func (w *waiter) accept() {
	for {
		c, err := w.conns.Accept()
		if errors.Is(err, net.ErrClosed) {
			return
		}
		if err != nil {
			time.Sleep(50 * time.Millisecond)
			continue
		}
		if at, err := netip.ParseAddrPort(c.RemoteAddr().String()); err != nil || !atHome(at.Addr()) {
			c.Close()
			continue
		}
		for placed := false; !placed; {
			select {
			case w.parked <- c:
				placed = true
			default: // the oldest one may be dead by now
				select {
				case old := <-w.parked:
					old.Close()
				default:
				}
			}
		}
	}
}

// take uses a connection that the box made.
func (w *waiter) take(ctx context.Context, config *tls.Config) (net.Conn, error) {
	for {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case c := <-w.parked:
			secure := tls.Client(c, config)
			hello, done := context.WithTimeout(ctx, dialTimeout)
			err := secure.HandshakeContext(hello)
			done()
			if err == nil {
				return secure, nil
			}
			c.Close()
		}
	}
}

func (w *waiter) Close() error {
	err := errors.Join(w.packets.Close(), w.conns.Close())
	for {
		select {
		case c := <-w.parked:
			c.Close()
		default:
			return err
		}
	}
}

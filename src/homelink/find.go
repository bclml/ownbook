package homelink

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log"
	"net"
	"net/netip"
	"os"
	"time"
)

// A box's address at home can change, so computers ask the network for it by
// name. The answer isn't trusted: the connection that follows checks the key.
const (
	askPrefix    = "ownbook-home?"
	answerPrefix = "ownbook-home!"
)

var silent = log.New(io.Discard, "", 0)

func answerFinders(c net.PacketConn, pin string) {
	ask, buf := []byte(askPrefix+pin), make([]byte, 256)
	for {
		n, from, err := c.ReadFrom(buf)
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return
			}
			time.Sleep(100 * time.Millisecond) // Windows reports other people's closed ports here
			continue
		}
		at, err := netip.ParseAddrPort(from.String())
		if err == nil && atHome(at.Addr()) && bytes.Equal(buf[:n], ask) {
			c.WriteTo([]byte(answerPrefix+pin), from)
		}
	}
}

// find asks every home network this computer is on.
func find(ctx context.Context, pin string, port uint16) (netip.AddrPort, bool) {
	c, err := net.ListenPacket("udp4", ":0")
	if err != nil {
		return netip.AddrPort{}, false
	}
	defer c.Close()
	stop := context.AfterFunc(ctx, func() { c.SetDeadline(time.Now()) })
	defer stop()
	c.SetDeadline(time.Now().Add(2 * time.Second))
	for _, p := range homeAddresses() {
		ip, mask := p.Addr().As4(), net.CIDRMask(p.Bits(), 32)
		for i := range ip {
			ip[i] |= ^mask[i]
		}
		c.WriteTo([]byte(askPrefix+pin), net.UDPAddrFromAddrPort(netip.AddrPortFrom(netip.AddrFrom4(ip), port)))
	}
	buf := make([]byte, 256)
	for {
		n, from, err := c.ReadFrom(buf)
		if errors.Is(err, os.ErrDeadlineExceeded) || errors.Is(err, net.ErrClosed) {
			return netip.AddrPort{}, false
		}
		if err != nil {
			continue
		}
		at, err := netip.ParseAddrPort(from.String())
		if err == nil && atHome(at.Addr()) && string(buf[:n]) == answerPrefix+pin {
			return at, true
		}
	}
}

func homeAddresses() []netip.Prefix {
	out := []netip.Prefix{}
	list, err := net.InterfaceAddrs()
	if err != nil {
		return out
	}
	for _, a := range list {
		if p, err := netip.ParsePrefix(a.String()); err == nil && atHome(p.Addr()) {
			out = append(out, p)
		}
	}
	return out
}

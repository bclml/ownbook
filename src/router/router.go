// Package router asks the router at home to let friends' boxes in, for people
// who chose that.
//
// It knows the two ways home routers understand: NAT-PMP, which is one small
// packet, and UPnP, which is a web page with commands. Neither helps behind a
// provider that shares one address between homes, such as Starlink: there the
// router itself can't be reached. Open says so.
package router

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"time"

	"github.com/bclml/yourbook/src/netinfo"
)

// Lease is how long a router keeps a port open without being asked again. So a
// box that is gone doesn't leave one open for long.
const Lease = time.Hour

// ErrShared means the router has no internet address of its own.
var ErrShared = errors.New("your internet provider shares one address between homes, so opening your router doesn't help")

// ErrNone means no router answered.
var ErrNone = errors.New("your router didn't answer; it may not allow this")

// Port is a port the router opened.
type Port struct {
	Outside netip.AddrPort
	close   func(context.Context) error
}

// Close asks the router to forget the port.
func (p Port) Close(ctx context.Context) error {
	if p.close == nil {
		return nil
	}
	return p.close(ctx)
}

var sharedByProvider = netip.MustParsePrefix("100.64.0.0/10")

func public(a netip.Addr) bool {
	return a.Is4() && a.IsGlobalUnicast() && !a.IsPrivate() && !sharedByProvider.Contains(a)
}

// Open asks for a UDP port to this computer, or asks to keep it open.
func Open(ctx context.Context, port uint16) (Port, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	p, err := open(ctx, port)
	if err != nil {
		return Port{}, err
	}
	if !public(p.Outside.Addr()) {
		p.Close(ctx)
		return Port{}, ErrShared
	}
	return p, nil
}

func open(ctx context.Context, port uint16) (Port, error) {
	p, err := openUPnP(ctx, port)
	if err == nil {
		return p, nil
	}
	refused := err
	for _, network := range netinfo.Addresses() {
		own := network.Addr()
		if !own.Is4() || !own.IsPrivate() || network.Bits() < 8 || network.Bits() > 30 {
			continue
		}
		// Home routers nearly always have the first address of their network.
		if p, err := openPMP(ctx, network.Masked().Addr().Next(), port); err == nil {
			return p, nil
		}
	}
	return Port{}, refused
}

const pmpPort = 5351

// askPMP sends a question until it is answered, as packets can get lost.
func askPMP(ctx context.Context, gateway netip.Addr, question []byte, size int) ([]byte, error) {
	conn, err := net.DialUDP("udp4", nil, net.UDPAddrFromAddrPort(netip.AddrPortFrom(gateway, pmpPort)))
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	answer := make([]byte, 64)
	for wait := 250 * time.Millisecond; wait <= time.Second && ctx.Err() == nil; wait *= 2 {
		if _, err := conn.Write(question); err != nil {
			return nil, err
		}
		conn.SetReadDeadline(time.Now().Add(wait))
		n, err := conn.Read(answer)
		if err != nil {
			continue
		}
		if n < size || answer[0] != 0 || answer[1] != question[1]|0x80 {
			return nil, ErrNone
		}
		if code := binary.BigEndian.Uint16(answer[2:]); code != 0 {
			return nil, fmt.Errorf("the router refused (%d)", code)
		}
		return answer[:n], nil
	}
	return nil, ErrNone
}

func openPMP(ctx context.Context, gateway netip.Addr, port uint16) (Port, error) {
	a, err := askPMP(ctx, gateway, []byte{0, 0}, 12)
	if err != nil {
		return Port{}, err
	}
	outside := netip.AddrFrom4([4]byte(a[8:12]))
	want := func(lease time.Duration) []byte {
		q := make([]byte, 12)
		q[1] = 1 // UDP
		binary.BigEndian.PutUint16(q[4:], port)
		if lease > 0 {
			binary.BigEndian.PutUint16(q[6:], port)
		}
		binary.BigEndian.PutUint32(q[8:], uint32(lease/time.Second))
		return q
	}
	a, err = askPMP(ctx, gateway, want(Lease), 16)
	if err != nil {
		return Port{}, err
	}
	return Port{
		Outside: netip.AddrPortFrom(outside, binary.BigEndian.Uint16(a[10:])),
		close: func(ctx context.Context) error {
			_, err := askPMP(ctx, gateway, want(0), 16)
			return err
		},
	}, nil
}

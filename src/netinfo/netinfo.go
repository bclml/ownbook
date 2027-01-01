// Package netinfo works out the internet addresses a friend could use to reach
// this box.
package netinfo

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"time"
)

// DefaultSTUN is a free public service that reports the address it is asked from.
const DefaultSTUN = "stun.cloudflare.com:3478"

const maxEndpoints = 8

const (
	stunRequest   = 0x0001
	stunSuccess   = 0x0101
	stunCookie    = 0x2112A442
	stunXorMapped = 0x0020
	stunHeader    = 20
)

// PublicIPv4 asks a STUN server which address this box appears to come from.
func PublicIPv4(ctx context.Context, server string) (netip.Addr, error) {
	conn, err := (&net.Dialer{}).DialContext(ctx, "udp4", server)
	if err != nil {
		return netip.Addr{}, err
	}
	defer conn.Close()
	request := make([]byte, stunHeader)
	binary.BigEndian.PutUint16(request, stunRequest)
	binary.BigEndian.PutUint32(request[4:], stunCookie)
	if _, err := rand.Read(request[8:]); err != nil {
		return netip.Addr{}, err
	}
	// Packets get lost, especially the first one a new program sends, so ask
	// again on the same connection until an answer comes.
	const tries, wait = 6, 500 * time.Millisecond
	answer := make([]byte, 1500)
	for range tries {
		if ctx.Err() != nil {
			return netip.Addr{}, ctx.Err()
		}
		if err = conn.SetDeadline(time.Now().Add(wait)); err != nil {
			return netip.Addr{}, err
		}
		if _, err = conn.Write(request); err != nil {
			return netip.Addr{}, err
		}
		var n int
		if n, err = conn.Read(answer); err == nil {
			return parseSTUN(answer[:n], request[4:stunHeader])
		}
	}
	return netip.Addr{}, err
}

func parseSTUN(b, id []byte) (netip.Addr, error) {
	bad := errors.New("unexpected STUN answer")
	if len(b) < stunHeader || binary.BigEndian.Uint16(b) != stunSuccess || !bytes.Equal(b[4:stunHeader], id) {
		return netip.Addr{}, bad
	}
	for b = b[stunHeader:]; len(b) >= 4; {
		kind, size := binary.BigEndian.Uint16(b), int(binary.BigEndian.Uint16(b[2:]))
		padded := (size + 3) &^ 3
		if len(b) < 4+size {
			return netip.Addr{}, bad
		}
		if value := b[4 : 4+size]; kind == stunXorMapped && size >= 8 && value[1] == 1 {
			var ip [4]byte
			binary.BigEndian.PutUint32(ip[:], binary.BigEndian.Uint32(value[4:])^stunCookie)
			return netip.AddrFrom4(ip), nil
		}
		if len(b) < 4+padded {
			return netip.Addr{}, bad
		}
		b = b[4+padded:]
	}
	return netip.Addr{}, bad
}

// Endpoints lists where this box may be reached on a port: home network
// addresses, public IPv6 addresses, and the public IPv4 address if known.
func Endpoints(public netip.Addr, port uint16, exclude netip.Prefix) []string {
	var out []string
	add := func(a netip.Addr) {
		s := netip.AddrPortFrom(a, port).String()
		if !slices.Contains(out, s) && len(out) < maxEndpoints {
			out = append(out, s)
		}
	}
	if public.IsValid() {
		add(public)
	}
	addresses, _ := net.InterfaceAddrs()
	for _, raw := range addresses {
		prefix, err := netip.ParsePrefix(raw.String())
		if err != nil {
			continue
		}
		if a := prefix.Addr().Unmap(); a.IsGlobalUnicast() && !exclude.Contains(a) {
			add(a)
		}
	}
	return out
}

// Clean keeps only plain, usable address:port pairs from a friend's list. Host
// names are refused, so a friend cannot make this box look them up.
func Clean(endpoints []string, exclude netip.Prefix) []string {
	var out []string
	for _, raw := range endpoints {
		ap, err := netip.ParseAddrPort(raw)
		if err != nil || ap.Port() == 0 || ap.Addr().Zone() != "" {
			continue
		}
		a := ap.Addr().Unmap()
		usable := (a.IsGlobalUnicast() || a.IsLoopback()) && !exclude.Contains(a)
		s := net.JoinHostPort(a.String(), strconv.Itoa(int(ap.Port())))
		if usable && !slices.Contains(out, s) && len(out) < maxEndpoints {
			out = append(out, s)
		}
	}
	return out
}

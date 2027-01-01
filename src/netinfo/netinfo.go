// Package netinfo works out the internet addresses a friend could use to reach
// this box.
package netinfo

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"net"
	"net/netip"
	"slices"
	"strconv"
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

// NewQuestion makes a packet that asks a STUN server which address and port it
// came from, and the identifier its answer will carry.
func NewQuestion() (packet []byte, id string) {
	packet = make([]byte, stunHeader)
	binary.BigEndian.PutUint16(packet, stunRequest)
	binary.BigEndian.PutUint32(packet[4:], stunCookie)
	rand.Read(packet[8:])
	return packet, string(packet[8:])
}

// IsAnswer reports whether a packet is a STUN answer.
func IsAnswer(b []byte) bool {
	return len(b) >= stunHeader && binary.BigEndian.Uint16(b) == stunSuccess && binary.BigEndian.Uint32(b[4:]) == stunCookie
}

// ParseAnswer reads the IPv4 address and port out of a STUN answer.
func ParseAnswer(b []byte) (id string, outside netip.AddrPort, err error) {
	bad := errors.New("unexpected STUN answer")
	if !IsAnswer(b) {
		return "", netip.AddrPort{}, bad
	}
	id = string(b[8:stunHeader])
	for b = b[stunHeader:]; len(b) >= 4; {
		kind, size := binary.BigEndian.Uint16(b), int(binary.BigEndian.Uint16(b[2:]))
		padded := (size + 3) &^ 3
		if len(b) < 4+size {
			return "", netip.AddrPort{}, bad
		}
		if value := b[4 : 4+size]; kind == stunXorMapped && size >= 8 && value[1] == 1 {
			var ip [4]byte
			binary.BigEndian.PutUint32(ip[:], binary.BigEndian.Uint32(value[4:])^stunCookie)
			port := binary.BigEndian.Uint16(value[2:]) ^ (stunCookie >> 16)
			return id, netip.AddrPortFrom(netip.AddrFrom4(ip), port), nil
		}
		if len(b) < 4+padded {
			return "", netip.AddrPort{}, bad
		}
		b = b[4+padded:]
	}
	return "", netip.AddrPort{}, bad
}

// Lookup finds the IPv4 address of a host:port service.
func Lookup(ctx context.Context, service string) (netip.AddrPort, error) {
	host, portText, err := net.SplitHostPort(service)
	if err != nil {
		return netip.AddrPort{}, err
	}
	port, err := strconv.ParseUint(portText, 10, 16)
	if err != nil {
		return netip.AddrPort{}, err
	}
	found, err := net.DefaultResolver.LookupNetIP(ctx, "ip4", host)
	if err != nil {
		return netip.AddrPort{}, err
	}
	return netip.AddrPortFrom(found[0].Unmap(), uint16(port)), nil
}

// Endpoints lists where this box may be reached: its outside address if known,
// the same address on its own port in case the router forwards it, and the
// addresses of this computer.
func Endpoints(outside netip.AddrPort, port uint16, exclude netip.Prefix) []string {
	var out []string
	addPort := func(ap netip.AddrPort) {
		s := ap.String()
		if !slices.Contains(out, s) && len(out) < maxEndpoints {
			out = append(out, s)
		}
	}
	add := func(a netip.Addr) { addPort(netip.AddrPortFrom(a, port)) }
	if outside.IsValid() {
		addPort(outside)
		add(outside.Addr())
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

package netinfo

import (
	"net"
	"net/netip"
	"slices"
)

// Private reports whether an address belongs to a home network, or to this
// computer itself.
func Private(a netip.Addr) bool {
	a = a.Unmap()
	return a.Is4() && (a.IsPrivate() || a.IsLoopback() || a.IsLinkLocalUnicast())
}

// AtHome is this computer's address on the home network, or "".
func AtHome() string {
	for _, p := range Addresses() {
		if a := p.Addr().Unmap(); a.Is4() && a.IsPrivate() {
			return a.String()
		}
	}
	return ""
}

// Everyone is the address that reaches all computers, on each network at home.
func Everyone(port uint16) []netip.AddrPort {
	out := []netip.AddrPort{}
	for _, p := range Addresses() {
		a := p.Addr().Unmap()
		if !a.Is4() || a.IsLoopback() || !Private(a) {
			continue
		}
		ip, mask := a.As4(), net.CIDRMask(p.Bits(), 32)
		for i := range ip {
			ip[i] |= ^mask[i]
		}
		if at := netip.AddrPortFrom(netip.AddrFrom4(ip), port); !slices.Contains(out, at) {
			out = append(out, at)
		}
	}
	return out
}

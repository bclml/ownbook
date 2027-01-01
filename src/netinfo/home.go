package netinfo

import "net/netip"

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

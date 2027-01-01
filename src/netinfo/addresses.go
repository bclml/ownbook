//go:build !android

package netinfo

import (
	"net"
	"net/netip"
)

// Addresses lists this computer's own addresses, with the size of each network.
func Addresses() []netip.Prefix {
	var out []netip.Prefix
	list, _ := net.InterfaceAddrs()
	for _, a := range list {
		if p, err := netip.ParsePrefix(a.String()); err == nil {
			out = append(out, p)
		}
	}
	return out
}

package netinfo

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"os"
	"strings"
	"time"
)

// Android doesn't let a program look at the network's settings. So the app
// writes them to a file, and again each time the phone changes networks. Each
// line is "address 192.168.0.20/24", "dns 192.168.0.1", "metered yes" or "vpn yes".

func lines(kind string) []string {
	data, err := os.ReadFile(os.Getenv("YOURBOOK_NETWORK"))
	if err != nil {
		return nil
	}
	var out []string
	for _, line := range strings.Split(string(data), "\n") {
		if what, ok := strings.CutPrefix(strings.TrimSpace(line), kind+" "); ok {
			out = append(out, what)
		}
	}
	return out
}

// Addresses lists this phone's own addresses, with the size of each network.
func Addresses() []netip.Prefix {
	var out []netip.Prefix
	for _, line := range lines("address") {
		if p, err := netip.ParsePrefix(line); err == nil {
			out = append(out, p)
		}
	}
	return out
}

func metered() bool { return len(lines("metered")) > 0 }

func init() {
	net.DefaultResolver = &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
		err := errors.New("the phone has no network")
		for _, server := range lines("dns") {
			var at netip.Addr
			if at, err = netip.ParseAddr(server); err != nil {
				continue
			}
			d := net.Dialer{Timeout: 3 * time.Second}
			var c net.Conn
			if c, err = d.DialContext(ctx, network, netip.AddrPortFrom(at, 53).String()); err == nil {
				return c, nil
			}
		}
		return nil, err
	}}
}

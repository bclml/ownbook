package servers

import (
	"cmp"
	"context"
	"net"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/miekg/dns"

	"github.com/bclml/yourbook/src/netinfo"
)

// Found is a server on the home network that shares folders.
type Found struct {
	Name    string `json:"name"`
	Address string `json:"address"`
}

const (
	sharing   = "_smb._tcp.local."
	sharePort = "445"
	atOnce    = 64
)

// Find looks for servers on the home network, when the owner asks. First it
// calls out, and then it tries the sharing port of each address in small
// networks, because many servers don't answer calls. It signs in nowhere.
func Find(ctx context.Context) []Found {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	var mu sync.Mutex
	names := map[netip.Addr]string{}
	var work sync.WaitGroup
	work.Go(func() {
		for a, name := range callOut(ctx) {
			mu.Lock()
			names[a] = name
			mu.Unlock()
		}
	})
	slots := make(chan struct{}, atOnce)
	own := map[netip.Addr]bool{}
	networks := netinfo.Addresses()
	for _, n := range networks {
		own[n.Addr().Unmap()] = true
	}
	for _, n := range networks {
		if !n.Addr().Is4() || !n.Addr().IsPrivate() || n.Bits() < 24 || n.Bits() > 30 {
			continue
		}
		for a := n.Masked().Addr().Next(); n.Contains(a); a = a.Next() {
			if own[a] {
				continue
			}
			work.Go(func() {
				slots <- struct{}{}
				defer func() { <-slots }()
				d := net.Dialer{Timeout: 700 * time.Millisecond}
				conn, err := d.DialContext(ctx, "tcp4", net.JoinHostPort(a.String(), sharePort))
				if err != nil {
					return
				}
				conn.Close()
				found, _ := net.DefaultResolver.LookupAddr(ctx, a.String())
				mu.Lock()
				defer mu.Unlock()
				if names[a] == "" {
					names[a] = ""
					if len(found) > 0 {
						names[a] = plainName(found[0])
					}
				}
			})
		}
	}
	work.Wait()
	out := []Found{}
	for a, name := range names {
		if !own[a] {
			out = append(out, Found{Name: cmp.Or(name, a.String()), Address: a.String()})
		}
	}
	slices.SortFunc(out, func(x, y Found) int { return cmp.Or(cmp.Compare(x.Name, y.Name), cmp.Compare(x.Address, y.Address)) })
	return out
}

func plainName(s string) string {
	return strings.TrimSuffix(strings.TrimSuffix(strings.TrimSuffix(s, "."), ".local"), ".lan")
}

// callOut asks by mDNS, the way computers and printers find each other.
func callOut(ctx context.Context) map[netip.Addr]string {
	out := map[netip.Addr]string{}
	conn, err := net.ListenUDP("udp4", nil)
	if err != nil {
		return out
	}
	defer conn.Close()
	question := new(dns.Msg)
	question.SetQuestion(sharing, dns.TypePTR)
	question.Question[0].Qclass |= 1 << 15 // answer to this computer only
	packet, err := question.Pack()
	if err != nil {
		return out
	}
	if _, err := conn.WriteToUDP(packet, &net.UDPAddr{IP: net.IPv4(224, 0, 0, 251), Port: 5353}); err != nil {
		return out
	}
	conn.SetReadDeadline(time.Now().Add(2500 * time.Millisecond))
	stop := context.AfterFunc(ctx, func() { conn.SetReadDeadline(time.Now()) })
	defer stop()
	buf := make([]byte, 9000)
	for {
		n, from, err := conn.ReadFromUDPAddrPort(buf)
		if err != nil {
			return out
		}
		answer := new(dns.Msg)
		if a := from.Addr().Unmap(); a.IsPrivate() && answer.Unpack(buf[:n]) == nil {
			for _, r := range slices.Concat(answer.Answer, answer.Extra) {
				if p, ok := r.(*dns.PTR); ok && strings.EqualFold(p.Hdr.Name, sharing) {
					name, _, _ := strings.Cut(p.Ptr, "."+sharing)
					out[a] = strings.ReplaceAll(name, `\ `, " ")
				}
			}
		}
	}
}

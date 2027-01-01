package box

import (
	"context"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"time"

	"github.com/bclml/yourbook/src/identity"
	"github.com/bclml/yourbook/src/netinfo"
)

// Routers and providers forget an unused outside port, some after 30 seconds.
const askEvery = 25 * time.Second

// addressLoop keeps this box's outside address in use and notices changes.
func (b *Box) addressLoop(ctx context.Context) {
	if b.opts.STUN == "" {
		return
	}
	tick := time.NewTicker(askEvery)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			if b.findEndpoints(ctx) {
				b.Wake() // tell friends at once
			}
		}
	}
}

// findEndpoints works out where friends can reach this box, and reports
// whether that changed.
func (b *Box) findEndpoints(ctx context.Context) bool {
	host, portText, err := net.SplitHostPort(b.opts.Listen)
	if err != nil {
		return false
	}
	port, err := strconv.ParseUint(portText, 10, 16)
	if err != nil {
		return false
	}
	outside := b.askOutside(ctx)
	b.mu.Lock()
	opened := b.opened
	b.mu.Unlock()
	var found []string
	if ip := net.ParseIP(host); ip == nil || ip.IsUnspecified() {
		found = netinfo.Endpoints(outside, uint16(port), identity.Overlay)
	} else {
		if outside.IsValid() {
			found = append(found, outside.String())
		}
		found = append(found, b.opts.Listen)
	}
	if opened.IsValid() && !slices.Contains(found, opened.String()) {
		found = append([]string{opened.String()}, found...)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	changed := !slices.Equal(found, b.endpoints)
	b.endpoints = found
	return changed
}

// askOutside keeps the last known answer when a lookup fails, so that one bad
// moment does not make friends forget a working address.
func (b *Box) askOutside(ctx context.Context) netip.AddrPort {
	var answer netip.AddrPort
	if b.opts.STUN != "" {
		ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		service, err := netinfo.Lookup(ctx, b.opts.STUN)
		if err == nil {
			answer, err = b.node.Outside(ctx, service)
		}
		if err != nil {
			b.log.Debug("could not learn the outside address", "error", err)
		}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if answer.IsValid() {
		b.outside, b.outsideAt = answer, time.Now()
	}
	return b.outside
}

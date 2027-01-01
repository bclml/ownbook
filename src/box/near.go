package box

import (
	"net"
	"net/netip"
	"slices"
	"strconv"
	"time"

	"github.com/bclml/yourbook/src/near"
)

// Friends on the same network are found without the internet, see package near.

const (
	nearLife = 5 * time.Minute // they call every minute
	maxNear  = 3               // ways to one friend, such as a cable and a radio
)

type nearby struct {
	at    netip.AddrPort
	heard time.Time
}

func (b *Box) openNear() {
	if b.opts.Near == nil {
		return
	}
	_, portText, _ := net.SplitHostPort(b.opts.Listen)
	port, err := strconv.ParseUint(portText, 10, 16)
	me, err2 := b.owner.Fingerprint()
	if err != nil || err2 != nil || port == 0 {
		return
	}
	b.leaveNear = b.opts.Near.Join(near.Who{ID: me, Port: uint16(port), Friends: b.friendIDs, Found: b.foundNear})
}

func (b *Box) friendIDs() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([]string, 0, len(b.settings.Friends))
	for id := range b.settings.Friends {
		out = append(out, id)
	}
	return out
}

// foundNear tries a friend's box there too, next to the addresses they gave.
func (b *Box) foundNear(id string, at netip.AddrPort) {
	now := time.Now()
	b.mu.Lock()
	list, known := b.near[id], false
	for i := range list {
		if list[i].at == at {
			list[i].heard, known = now, true
		}
	}
	old := len(list)
	list = slices.DeleteFunc(list, func(n nearby) bool { return now.Sub(n.heard) > nearLife })
	changed := len(list) != old
	if !known {
		list, changed = append([]nearby{{at, now}}, list...), true
		list = list[:min(len(list), maxNear)]
	}
	b.near[id] = list
	b.mu.Unlock()
	if !changed {
		return
	}
	c, err := b.find(id)
	if err != nil {
		return
	}
	ways := []string{}
	for _, n := range list {
		ways = append(ways, n.at.String())
	}
	if err := b.node.SetNear(c, ways); err != nil {
		b.log.Warn("could not use a friend's address nearby", "error", err)
	}
	b.Wake()
}

// isNear reports whether a friend's box is connected from where it answered on
// this network. The caller holds the lock.
func (b *Box) isNear(id string, at netip.AddrPort) bool {
	return slices.ContainsFunc(b.near[id], func(n nearby) bool { return n.at == netip.AddrPortFrom(at.Addr().Unmap(), at.Port()) })
}

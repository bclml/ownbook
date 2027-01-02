package box

import (
	"context"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"time"

	"github.com/bclml/yourbook/src/identity"
	"github.com/bclml/yourbook/src/near"
	"github.com/bclml/yourbook/src/neighbour"
)

// Friends on the same network are found without the internet, see package near.

const (
	nearLife = 5 * time.Minute // they call every minute
	// A connection over radios is slow. Once the internet or the Wi-Fi is back,
	// it is made again now and then, and the fastest way answers first.
	fasterEvery = 10 * time.Minute
	maxNear     = 3 // ways to one friend, such as a cable and a radio
)

type nearby struct {
	at    netip.AddrPort
	heard time.Time
	radio bool // through HopCell, see package neighbour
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
	b.leaveNear = b.opts.Near.Join(near.Who{ID: me, Port: uint16(port), Friends: b.friendIDs, Found: b.foundNear, OnCall: b.onCall, Radios: b.friendRadios, Helps: b.runningHelper})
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

// friendRadios are the radios of friends who have one. The box's own radio adds
// them as neighbours.
func (b *Box) friendRadios() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := []string{}
	for _, f := range b.settings.Friends {
		if f.Card.Radio != "" {
			out = append(out, f.Card.Radio)
		}
	}
	return out
}

// ownRadio is the radio that friends are told about. Someone who connects others
// over the internet stays off the radios.
func (b *Box) ownRadio() string {
	if b.runningHelper {
		return ""
	}
	return b.opts.Link.Radio()
}

func cleanRadio(radio string) string {
	if !neighbour.ValidRadio(radio) {
		return ""
	}
	return radio
}

// foundNear tries a friend's box there too, next to the addresses they gave.
func (b *Box) foundNear(id string, at netip.AddrPort, radio bool) {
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
		list, changed = append([]nearby{{at, now, radio}}, list...), true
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

// nearAt tells how a friend's box is connected, if it is from where it answered
// without the internet: near, radio, or empty. The caller holds the lock.
func (b *Box) nearAt(id string, at netip.AddrPort) string {
	for _, n := range b.near[id] {
		if n.at == netip.AddrPortFrom(at.Addr().Unmap(), at.Port()) {
			if n.radio {
				return "radio"
			}
			return "near"
		}
	}
	return ""
}

// overRadio lists the friends who are connected over radios now.
func (b *Box) overRadio() []identity.Contact {
	out := []identity.Contact{}
	for _, c := range b.node.Friends() {
		id, err := c.Fingerprint()
		b.mu.Lock()
		if err == nil && len(b.near[id]) > 0 && b.nearAt(id, b.node.At(c)) == "radio" {
			out = append(out, c)
		}
		b.mu.Unlock()
	}
	return out
}

// SlowLink reports that a friend is connected over radios, so a call should use
// less sound data.
func (b *Box) SlowLink() bool { return len(b.overRadio()) > 0 }

// fasterLoop moves friends off the radios once there is a better way. It leaves
// calls alone.
func (b *Box) fasterLoop(ctx context.Context) {
	tick := time.NewTicker(time.Minute)
	defer tick.Stop()
	tried := map[string]time.Time{}
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		if b.onCall() {
			continue
		}
		for _, c := range b.overRadio() {
			id, err := c.Fingerprint()
			if err != nil || time.Since(tried[id]) < fasterEvery {
				continue
			}
			b.mu.Lock()
			better := time.Since(b.outsideAt) < 2*time.Minute ||
				slices.ContainsFunc(b.near[id], func(n nearby) bool { return !n.radio && time.Since(n.heard) < 2*time.Minute })
			b.mu.Unlock()
			if better {
				tried[id] = time.Now()
				b.node.Again(c)
				b.Wake()
			}
		}
	}
}

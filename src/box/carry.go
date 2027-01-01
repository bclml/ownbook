package box

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/bclml/yourbook/src/identity"
	"github.com/bclml/yourbook/src/mesh"
	"github.com/bclml/yourbook/src/netinfo"
)

// Two friends whose routers let neither in need a box between them. If one of
// them has a friend who carries for friends of friends, that is enough:
//
//  1. Ann's box names Bob to Cleo's box, which can be reached ("vouch").
//  2. Cleo's box lets Bob's box connect, only to have traffic carried.
//  3. Ann's sealed note for Bob, on Cleo's notice board, says so ("via").
//  4. Bob's box finds the note, and both now meet at Cleo's.
//
// Cleo's box can't read what it carries, and Bob can't see anything of Cleo's.

const (
	vouchLife  = 30 * time.Minute
	viaLife    = time.Hour
	maxVouched = 20 // for each friend
	maxVia     = 10
)

// Carrying is the owner's choice of what to pass on.
type Carrying struct {
	Strangers bool `json:"strangers"` // friends of friends too
	Mbps      int  `json:"mbps"`      // 0 for no limit
	GB        int  `json:"gb"`        // each month, 0 for no limit
}

type carriedBytes struct {
	Month string `json:"month"`
	Bytes int64  `json:"bytes"`
}

// via tells a friend which box will carry.
type via struct {
	Contact   string   `json:"contact"`
	Endpoints []string `json:"endpoints"`
}

type guest struct {
	mesh.Guest
	from  string // the friend who vouched, or who told us
	until time.Time
}

// SetCarrying changes what this box passes on, effective at once.
func (b *Box) SetCarrying(c Carrying) error {
	if c.Mbps < 0 || c.Mbps > 100_000 || c.GB < 0 || c.GB > 1_000_000 {
		return errors.New("check the speed and the monthly limit")
	}
	if err := b.change(func(s *settings) error { s.Carrying = c; return nil }); err != nil {
		return err
	}
	b.applyCarrying()
	return nil
}

func (b *Box) applyCarrying() {
	b.mu.Lock()
	c, used := b.settings.Carrying, b.settings.Carried
	b.mu.Unlock()
	b.node.SetCarry(mesh.Carry{Speed: int64(c.Mbps) * 1_000_000 / 8, Monthly: int64(c.GB) * 1_000_000_000}, used.Month, used.Bytes)
}

// vouching lists friends this box has lost, for a helper to let in.
func (b *Box) vouching(helper string) []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := []string{}
	for id, f := range b.settings.Friends {
		if id != helper && !f.Card.Helper && time.Since(b.met[id]) > 2*b.opts.Every && len(out) < maxVouched {
			out = append(out, f.Card.Contact)
		}
	}
	return out
}

// vouched lets in the people a friend named, and says whether this box carries
// for them.
func (b *Box) vouched(from string, contacts []string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.runningHelper || !b.settings.Carrying.Strangers {
		return false
	}
	for _, pem := range contacts[:min(len(contacts), maxVouched)] {
		c, err := identity.ParseContact(pem)
		if err != nil {
			continue
		}
		if id, err := c.Fingerprint(); err == nil {
			b.addGuest(id, guest{mesh.Guest{Contact: c}, from, time.Now().Add(vouchLife)}, maxVouched)
		}
	}
	return true
}

// addGuest keeps a few guests for each friend. The caller holds mu.
func (b *Box) addGuest(id string, g guest, most int) {
	if _, friend := b.settings.Friends[id]; friend {
		return
	}
	count := 0
	for other, have := range b.guests {
		if have.from == g.from && other != id {
			count++
		}
	}
	if count >= most {
		return
	}
	old, known := b.guests[id]
	b.guests[id] = g
	if !known || !slices.Equal(old.Reach.Endpoints, g.Reach.Endpoints) {
		b.guestsChanged = true
	}
}

// viaFor is what to tell friends about a helper that carries for this box. The
// caller holds mu.
func (b *Box) viaFor(helper string) *via {
	f, ok := b.settings.Friends[helper]
	if !ok || time.Since(b.carriers[helper]) > vouchLife {
		return nil
	}
	out := &via{Contact: f.Card.Contact}
	for _, a := range public(f.Card.Endpoints) {
		out.Endpoints = append(out.Endpoints, a.String())
	}
	out.Endpoints = out.Endpoints[:min(len(out.Endpoints), 2)] // notes must stay short
	if len(out.Endpoints) == 0 {
		return nil
	}
	return out
}

// useVia starts meeting a friend at the box they named. The caller holds mu.
func (b *Box) useVia(from string, v *via) {
	c, err := identity.ParseContact(v.Contact)
	if err != nil {
		return
	}
	id, err := c.Fingerprint()
	endpoints := netinfo.Clean(v.Endpoints, identity.Overlay)
	if err != nil || len(endpoints) == 0 {
		return
	}
	b.addGuest(id, guest{mesh.Guest{Contact: c, Reach: mesh.Reach{Endpoints: endpoints, Helper: true}}, from, time.Now().Add(viaLife)}, maxVia)
}

// carryLoop applies changes in guests, and remembers how much was carried.
func (b *Box) carryLoop(ctx context.Context) {
	tick := time.NewTicker(min(b.opts.Every, 15*time.Second))
	defer tick.Stop()
	saved := time.Now()
	for {
		b.applyGuests()
		if time.Since(saved) > time.Hour {
			saved = time.Now()
			b.saveCarried()
		}
		select {
		case <-ctx.Done():
			b.saveCarried()
			return
		case <-tick.C:
		}
	}
}

func (b *Box) saveCarried() {
	month, bytes := b.node.Carried()
	b.mu.Lock()
	same := b.settings.Carried == carriedBytes{month, bytes} || bytes == 0
	b.mu.Unlock()
	if same {
		return
	}
	if err := b.change(func(s *settings) error { s.Carried = carriedBytes{month, bytes}; return nil }); err != nil {
		b.log.Error("could not save how much was carried", "error", err)
	}
}

func (b *Box) applyGuests() {
	b.mu.Lock()
	for id, g := range b.guests {
		_, friend := b.settings.Friends[id]
		_, known := b.settings.Friends[g.from]
		if friend || !known || time.Now().After(g.until) {
			delete(b.guests, id)
			b.guestsChanged = true
		}
	}
	changed := b.guestsChanged
	b.guestsChanged = false
	all := []mesh.Guest{}
	for _, g := range b.guests {
		all = append(all, g.Guest)
	}
	b.mu.Unlock()
	if !changed {
		return
	}
	if err := b.node.SetGuests(all); err != nil {
		b.log.Error("could not change who is carried for", "error", err)
		b.mu.Lock()
		b.guestsChanged = true
		b.mu.Unlock()
	}
}

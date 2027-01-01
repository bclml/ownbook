package box

import (
	"errors"
	"net"
	"slices"
	"time"

	"github.com/bclml/yourbook/src/identity"
	"github.com/bclml/yourbook/src/mesh"
	"github.com/bclml/yourbook/src/share"
)

// A person's phone or laptop can use the box from anywhere. It gets its own
// certificate for the person's private network, with which it can only reach
// this box's door for linked devices (see package homelink). Friends' boxes
// that help also help it connect.

const firstDevice = 100 // lower numbers are for boxes

// AwayCard is everything a linked device needs to find the box from elsewhere.
type AwayCard struct {
	Owner     string          `json:"owner"`
	Device    identity.Device `json:"device"`
	Endpoints []string        `json:"endpoints"`
	Helpers   []AwayHelper    `json:"helpers"`
	Made      time.Time       `json:"made"`
}

// AwayHelper is a friend's box that introduces devices to each other.
type AwayHelper struct {
	Contact   string   `json:"contact"`
	Endpoints []string `json:"endpoints"`
}

// AwayCard makes a card for a linked device. Without fresh it leaves out the
// certificate, for a device that has one.
func (b *Box) AwayCard(device string, fresh bool) (AwayCard, error) {
	if device == "" {
		return AwayCard{}, errors.New("only for linked devices")
	}
	pem, err := b.owner.PEM()
	if err != nil {
		return AwayCard{}, err
	}
	out := AwayCard{Owner: pem, Helpers: []AwayHelper{}, Made: time.Now().UTC()}
	if fresh {
		var number uint16
		if err := b.change(func(s *settings) error {
			if number = s.Devices[device]; number != 0 {
				return nil
			}
			next := map[string]uint16{}
			number = firstDevice
			for id, n := range s.Devices {
				next[id] = n
				number = max(number, n+1)
			}
			if number < firstDevice {
				return errors.New("too many devices")
			}
			next[device] = number
			s.Devices = next
			return nil
		}); err != nil {
			return AwayCard{}, err
		}
		if out.Device, err = b.issue(number); err != nil {
			return AwayCard{}, err
		}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	out.Endpoints = append([]string{}, b.endpoints...)
	for _, f := range b.settings.Friends {
		if f.Card.Helper && len(f.Card.Endpoints) > 0 {
			out.Helpers = append(out.Helpers, AwayHelper{f.Card.Contact, slices.Clone(f.Card.Endpoints)})
		}
	}
	for _, g := range b.guests {
		if g.Reach.Helper && len(g.Reach.Endpoints) > 0 {
			if pem, err := g.Contact.PEM(); err == nil {
				out.Helpers = append(out.Helpers, AwayHelper{pem, slices.Clone(g.Reach.Endpoints)})
			}
		}
	}
	return out, nil
}

// serveAway passes this person's own devices on to the door.
func (b *Box) serveAway() error {
	if b.opts.Enter == nil {
		return nil
	}
	l, err := b.node.Listen(share.Home)
	if err != nil {
		return err
	}
	b.loops.Go(func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return // the box is stopping
			}
			at, ok := c.RemoteAddr().(*net.TCPAddr)
			if !ok || !b.owner.Range().Contains(at.AddrPort().Addr().Unmap()) {
				c.Close()
				continue
			}
			go b.opts.Enter(c)
		}
	})
	return nil
}

// AwayNode starts the private network on a linked device.
func AwayNode(card AwayCard, listen string) (*mesh.Node, error) {
	owner, err := identity.ParseContact(card.Owner)
	if err != nil {
		return nil, err
	}
	n, err := mesh.Start(mesh.Options{Owner: &owner, Device: &card.Device, Listen: listen, HideLocalAddresses: true})
	if err != nil {
		return nil, err
	}
	if err := UpdateAway(n, card); err != nil {
		return nil, errors.Join(err, n.Close())
	}
	return n, nil
}

// UpdateAway tells a device's node where the box and its helpers are now.
func UpdateAway(n *mesh.Node, card AwayCard) error {
	guests := []mesh.Guest{}
	for _, h := range card.Helpers {
		c, err := identity.ParseContact(h.Contact)
		if err != nil {
			return err
		}
		guests = append(guests, mesh.Guest{Contact: c, Reach: mesh.Reach{Endpoints: h.Endpoints, Helper: true}})
	}
	return errors.Join(n.SetOwnBox(card.Endpoints), n.SetGuests(guests))
}

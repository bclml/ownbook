// Package mesh connects YourBook nodes over an embedded Nebula overlay and
// enforces each friend's share switches at the packet layer.
package mesh

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/netip"
	"slices"
	"sync"
	"time"

	"github.com/bclml/yourbook/src/identity"
	"github.com/bclml/yourbook/src/share"
	"github.com/slackhq/nebula"
	"github.com/slackhq/nebula/config"
	"github.com/slackhq/nebula/overlay"
	"github.com/slackhq/nebula/service"
)

// Rendezvous is the public server that helps nodes find each other, and that
// forwards their encrypted traffic when they cannot connect directly.
type Rendezvous struct {
	Contact  identity.Contact
	Endpoint string // public host:port
}

// Reach is how to find a friend's box.
type Reach struct {
	Endpoints []string // host:port, as last reported by the friend
	Helper    bool     // the friend offers to help others connect
}

// Options configures a node.
type Options struct {
	Identity     *identity.Identity
	Owner        *identity.Contact // instead of Identity, on a person's other devices
	DeviceNumber uint16
	Device       *identity.Device // optional; issued from Identity when nil
	Listen       string           // UDP host:port
	Via          *Rendezvous
	Helper       bool // introduce friends to each other and relay for them
	Logger       *slog.Logger
	// Board answers requests to the notice board a helper keeps, which can come
	// from strangers. See package board.
	Board func(request []byte) []byte

	Advertise          []string // extra host:port endpoints to publish
	HideLocalAddresses bool     // do not publish this machine's own addresses
	HomeOnly           bool     // only talk to addresses on the same network
	RelayOnly          bool     // never connect directly, hiding this box's internet address from friends
}

// Node is a running overlay endpoint.
type Node struct {
	opts   Options
	device identity.Device
	log    *slog.Logger

	mu      sync.Mutex
	friends map[string]friend // by authority fingerprint
	guests  map[string]Guest  // friends of friends, see guests.go
	ownBox  []string          // where this person's box is, for their other devices
	config  *config.C
	control *nebula.Control
	service *service.Service
	conn    *sharedConn
	stop    chan struct{}
	closing sync.Once
}

// Start brings up a node that trusts nobody but its owner.
func Start(opts Options) (*Node, error) {
	if opts.Identity != nil {
		owner := opts.Identity.Contact()
		opts.Owner = &owner
	}
	if opts.Owner == nil || opts.Identity == nil && opts.Device == nil {
		return nil, errors.New("identity is required")
	}
	log := opts.Logger
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	n := &Node{opts: opts, log: log, friends: map[string]friend{}, stop: make(chan struct{})}
	if opts.Device != nil {
		n.device = *opts.Device
	} else {
		device, err := opts.Identity.IssueDevice(opts.DeviceNumber)
		if err != nil {
			return nil, err
		}
		n.device = device
	}

	raw, err := n.render()
	if err != nil {
		return nil, err
	}
	n.config = config.NewC(log)
	if err := n.config.LoadString(raw); err != nil {
		return nil, fmt.Errorf("load overlay config: %w", err)
	}
	control, err := nebula.Main(n.config, false, "yourbook", log, overlay.NewUserDeviceFromConfig)
	if err != nil {
		return nil, fmt.Errorf("start overlay: %w", err)
	}
	n.control = control
	if n.conn, err = shareConn(control, opts.Listen); err != nil {
		control.Stop()
		return nil, err
	}
	if opts.Helper && opts.Board != nil {
		n.conn.asks = make(chan boardAsk, 64)
		go n.conn.answerAsks(n.stop, opts.Board)
	}
	if n.service, err = service.New(control); err != nil {
		control.Stop()
		return nil, fmt.Errorf("start overlay service: %w", err)
	}
	if opts.Device == nil {
		go n.keepFresh()
	}
	return n, nil
}

// renewEvery is well within the year that a device's certificate lasts.
const renewEvery = 120 * 24 * time.Hour

// keepFresh renews the certificate of a box that stays on for a long time.
func (n *Node) keepFresh() {
	last := time.Now().Round(0) // by the clock on the wall, as a computer can sleep
	tick := time.NewTicker(6 * time.Hour)
	defer tick.Stop()
	for {
		select {
		case <-n.stop:
			return
		case <-tick.C:
		}
		if time.Now().Round(0).Sub(last) < renewEvery {
			continue
		}
		if err := n.Renew(); err != nil {
			n.log.Warn("could not renew the certificate", "error", err)
			continue
		}
		last = time.Now().Round(0)
	}
}

// Renew gives this box a new certificate with the same address. Connections
// that are open stay open.
func (n *Node) Renew() error {
	if n.opts.Identity == nil {
		return errors.New("only a box can renew its own certificate")
	}
	device, err := n.opts.Identity.IssueDevice(n.opts.DeviceNumber)
	if err != nil {
		return err
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	previous := n.device
	n.device = device
	if err := n.reload(); err != nil {
		n.device = previous
		return errors.Join(err, n.reload())
	}
	return nil
}

// Address is this node's overlay address.
func (n *Node) Address() netip.Addr { return n.device.Address }

// SetFriend trusts a friend with exactly the given switches. Calling it again
// replaces the switches, and takes effect on connections already open.
func (n *Node) SetFriend(c identity.Contact, s share.Switches) error {
	return n.change(c, func(key string) {
		n.friends[key] = friend{contact: c, switches: s.Clone(), reach: n.friends[key].reach}
	})
}

// SetAsker lets in a key that isn't a friend. Its holder is somebody who forgot
// their password, and can only ask for help with that. None of the services see
// them as a friend.
func (n *Node) SetAsker(c identity.Contact, r Reach) error {
	return n.change(c, func(key string) { n.friends[key] = friend{contact: c, reach: r, asker: true} })
}

// AskerAt returns whose key that is.
func (n *Node) AskerAt(address netip.Addr) (identity.Contact, bool) {
	n.mu.Lock()
	defer n.mu.Unlock()
	for _, friend := range n.friends {
		if friend.asker && friend.contact.Range().Contains(address) {
			return friend.contact, true
		}
	}
	return identity.Contact{}, false
}

// SetReach updates where a friend's box can be found. It does nothing for
// someone who is not a friend.
func (n *Node) SetReach(c identity.Contact, r Reach) error {
	r.Endpoints = slices.Clone(r.Endpoints)
	return n.change(c, func(key string) {
		if f, ok := n.friends[key]; ok {
			f.reach = r
			n.friends[key] = f
		}
	})
}

// SetNear adds where a friend's box answered on this network. It is tried
// first, and what the friend says later doesn't replace it.
func (n *Node) SetNear(c identity.Contact, endpoints []string) error {
	endpoints = slices.Clone(endpoints)
	return n.change(c, func(key string) {
		if f, ok := n.friends[key]; ok {
			f.near = endpoints
			n.friends[key] = f
		}
	})
}

// At is where a friend's box is connected from now, if it is without a relay.
func (n *Node) At(c identity.Contact) netip.AddrPort {
	if info := n.control.GetHostInfoByVpnAddr(c.DeviceAddress(1), false); info != nil {
		return info.CurrentRemote
	}
	return netip.AddrPort{}
}

// Again lets go of the connection to a friend. The next thing that is sent
// makes it again, over whichever way answers first.
func (n *Node) Again(c identity.Contact) {
	n.control.CloseTunnel(c.DeviceAddress(1), false)
}

// RemoveFriend stops trusting a friend entirely.
func (n *Node) RemoveFriend(c identity.Contact) error {
	return n.change(c, func(key string) { delete(n.friends, key) })
}

// FriendAt returns the friend who owns an address, if that feature is switched
// on for them. Services call it on every request, as a second check behind the
// network rules.
func (n *Node) FriendAt(address netip.Addr, f share.Feature) (identity.Contact, bool) {
	n.mu.Lock()
	defer n.mu.Unlock()
	for _, friend := range n.friends {
		if friend.contact.Range().Contains(address) {
			return friend.contact, !friend.asker && friend.switches.Allows(f)
		}
	}
	return identity.Contact{}, false
}

// Friends lists everyone this node trusts.
func (n *Node) Friends() []identity.Contact {
	n.mu.Lock()
	defer n.mu.Unlock()
	out := make([]identity.Contact, 0, len(n.friends))
	for _, friend := range n.friends {
		if !friend.asker {
			out = append(out, friend.contact)
		}
	}
	return out
}

// Owner is the person this node belongs to.
func (n *Node) Owner() identity.Contact { return *n.opts.Owner }

// SetOwnBox tells one of a person's other devices where their box is.
func (n *Node) SetOwnBox(endpoints []string) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	previous := n.ownBox
	n.ownBox = slices.Clone(endpoints)
	if err := n.reload(); err != nil {
		n.ownBox = previous
		return errors.Join(fmt.Errorf("apply the box's address: %w", err), n.reload())
	}
	return nil
}

func (n *Node) change(c identity.Contact, apply func(key string)) error {
	key, err := c.Fingerprint()
	if err != nil {
		return err
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	previous, existed := n.friends[key]
	apply(key)
	if err := n.reload(); err != nil {
		delete(n.friends, key)
		if existed {
			n.friends[key] = previous
		}
		// Part of the change may have been applied, so put the old rules back.
		return errors.Join(fmt.Errorf("apply friend change: %w", err), n.reload())
	}
	return nil
}

// Listen serves a feature to the friends who have it switched on.
func (n *Node) Listen(f share.Feature) (net.Listener, error) {
	port, err := f.Port()
	if err != nil {
		return nil, err
	}
	return n.service.Listen("tcp6", fmt.Sprintf(":%d", port))
}

// Dial opens a connection to a feature on a friend's device.
func (n *Node) Dial(ctx context.Context, to netip.Addr, f share.Feature) (net.Conn, error) {
	port, err := f.Port()
	if err != nil {
		return nil, err
	}
	return n.service.DialContext(ctx, "tcp6", netip.AddrPortFrom(to, port).String())
}

// Close stops the node and waits for it to finish.
func (n *Node) Close() error {
	n.closing.Do(func() { close(n.stop) })
	err := n.service.Close()
	return errors.Join(err, n.service.Wait())
}

// reload applies a rendered configuration to the running overlay.
func (n *Node) reload() error {
	raw, err := n.render()
	if err != nil {
		return err
	}
	r := n.config.ReloadConfigString(raw)
	switch {
	case r.Err != nil:
		return r.Err
	case r.Failed:
		return errors.New("the overlay rejected part of the new settings")
	}
	return nil
}

// Connected reports whether there is a working connection to a friend's box.
func (n *Node) Connected(c identity.Contact) bool {
	return n.control.GetHostInfoByVpnAddr(c.DeviceAddress(1), false) != nil
}

// Relayed reports whether the tunnel to a peer currently goes through a relay.
func (n *Node) Relayed(peer netip.Addr) bool {
	info := n.control.GetHostInfoByVpnAddr(peer, false)
	return info != nil && !info.CurrentRemote.IsValid() && len(info.CurrentRelaysToMe) > 0
}

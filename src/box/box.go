// Package box is a running Ownbook box: it connects to friends, delivers
// messages and keeps the backups up to date.
package box

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"sync"
	"time"

	"github.com/bclml/ownbook/src/home"
	"github.com/bclml/ownbook/src/identity"
	"github.com/bclml/ownbook/src/mesh"
	"github.com/bclml/ownbook/src/netinfo"
	"github.com/bclml/ownbook/src/talk"
)

const boxNumber = 1

// Options configures a box.
type Options struct {
	Listen string // UDP address for friends' boxes
	STUN   string // service that reports this box's public address; empty to skip
	Logger *slog.Logger
	// Every is how often to exchange messages with friends.
	Every time.Duration
}

// Box is one person's running box.
type Box struct {
	opts  Options
	home  home.Home
	owner identity.Contact
	node  *mesh.Node
	talk  *talk.Service
	hello *http.Server
	log   *slog.Logger

	runningHelper bool
	stop          context.CancelFunc
	loops         sync.WaitGroup
	backupLock    sync.Mutex
	wakeUp        chan struct{}

	mu        sync.Mutex
	settings  *settings
	endpoints []string
	public    netip.Addr // as last reported from outside
	busy      bool       // a backup or restore is running
}

// Start runs the box whose identity is in h.
func Start(h home.Home, opts Options) (_ *Box, err error) {
	if opts.Every <= 0 {
		opts.Every = 30 * time.Second
	}
	if opts.Logger == nil {
		opts.Logger = slog.New(slog.DiscardHandler)
	}
	id, err := h.Identity()
	if err != nil {
		return nil, err
	}
	s, err := loadSettings(h.Path("settings.json"))
	if err != nil {
		return nil, err
	}
	b := &Box{
		opts: opts, home: h, owner: id.Contact(), log: opts.Logger,
		settings: s, runningHelper: s.Helper, wakeUp: make(chan struct{}, 1),
	}
	b.node, err = mesh.Start(mesh.Options{
		Identity: id, DeviceNumber: boxNumber, Listen: opts.Listen, Helper: s.Helper, Logger: opts.Logger,
	})
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	b.stop = cancel
	defer func() {
		if err != nil {
			err = errors.Join(err, b.Close())
		}
	}()
	for _, f := range s.Friends {
		c, err := identity.ParseContact(f.Card.Contact)
		if err != nil {
			return nil, err
		}
		if err := b.connect(c, f); err != nil {
			return nil, err
		}
	}
	if b.talk, err = talk.Open(b.node, h.Path("history.log")); err != nil {
		return nil, err
	}
	if err = b.serveHello(); err != nil {
		return nil, err
	}
	b.findEndpoints(ctx)
	b.loops.Go(func() { b.talkLoop(ctx) })
	b.loops.Go(func() { b.backupLoop(ctx) })
	return b, nil
}

// Close stops everything and waits for it to finish.
func (b *Box) Close() error {
	b.stop()
	var errs []error
	if b.hello != nil {
		errs = append(errs, b.hello.Close())
	}
	errs = append(errs, b.node.Close())
	b.loops.Wait()
	if b.talk != nil {
		errs = append(errs, b.talk.Close())
	}
	return errors.Join(errs...)
}

// Talk is the box's feed, messages and mail.
func (b *Box) Talk() *talk.Service { return b.talk }

// Owner is the person the box belongs to.
func (b *Box) Owner() identity.Contact { return b.owner }

// Wake exchanges messages now instead of at the next interval.
func (b *Box) Wake() {
	select {
	case b.wakeUp <- struct{}{}:
	default:
	}
}

// change edits the settings and saves them. If saving fails nothing changes.
func (b *Box) change(edit func(*settings) error) error {
	path := b.home.Path("settings.json")
	b.mu.Lock()
	defer b.mu.Unlock()
	err := edit(b.settings)
	if err == nil {
		err = b.settings.save(path)
	}
	if err != nil {
		if saved, loadErr := loadSettings(path); loadErr == nil {
			b.settings = saved
		}
	}
	return err
}

func (b *Box) talkLoop(ctx context.Context) {
	const lookupEvery = 10 * time.Minute
	tick := time.NewTicker(b.opts.Every)
	defer tick.Stop()
	looked := time.Now()
	for {
		if time.Since(looked) > lookupEvery {
			b.findEndpoints(ctx)
			looked = time.Now()
		}
		// Each step is independent: a friend may share messages but no feed.
		for name, step := range map[string]func(context.Context) error{
			"hello": b.greetFriends, "deliver": b.talk.Deliver, "feed": b.talk.Refresh,
		} {
			if err := step(ctx); err != nil && ctx.Err() == nil {
				b.log.Debug("could not reach every friend", "step", name, "error", err)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		case <-b.wakeUp:
		}
	}
}

func (b *Box) findEndpoints(ctx context.Context) {
	host, portText, err := net.SplitHostPort(b.opts.Listen)
	if err != nil {
		return
	}
	port, err := strconv.ParseUint(portText, 10, 16)
	if err != nil {
		return
	}
	found := []string{b.opts.Listen}
	if ip := net.ParseIP(host); ip == nil || ip.IsUnspecified() {
		found = netinfo.Endpoints(b.publicAddress(ctx), uint16(port), identity.Overlay)
	}
	b.mu.Lock()
	b.endpoints = found
	b.mu.Unlock()
}

// publicAddress keeps the last known answer when a lookup fails, so that one
// bad moment does not make friends forget a working address.
func (b *Box) publicAddress(ctx context.Context) netip.Addr {
	if b.opts.STUN == "" {
		return netip.Addr{}
	}
	a, err := netinfo.PublicIPv4(ctx, b.opts.STUN)
	b.mu.Lock()
	defer b.mu.Unlock()
	if err == nil {
		b.public = a
	}
	return b.public
}

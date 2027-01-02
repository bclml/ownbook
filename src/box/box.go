// Package box is a running YourBook box: it connects to friends, delivers
// messages and keeps the backups up to date.
package box

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"sync"
	"sync/atomic"
	"time"

	"github.com/bclml/yourbook/src/backup"
	"github.com/bclml/yourbook/src/channel"
	"github.com/bclml/yourbook/src/desk"
	"github.com/bclml/yourbook/src/dos"
	"github.com/bclml/yourbook/src/groups"
	links "github.com/bclml/yourbook/src/guest"
	"github.com/bclml/yourbook/src/home"
	"github.com/bclml/yourbook/src/identity"
	"github.com/bclml/yourbook/src/keep"
	"github.com/bclml/yourbook/src/mesh"
	"github.com/bclml/yourbook/src/meshcore"
	"github.com/bclml/yourbook/src/music"
	"github.com/bclml/yourbook/src/near"
	"github.com/bclml/yourbook/src/neighbour"
	"github.com/bclml/yourbook/src/older"
	"github.com/bclml/yourbook/src/online"
	"github.com/bclml/yourbook/src/pages"
	"github.com/bclml/yourbook/src/phone"
	"github.com/bclml/yourbook/src/podcast"
	"github.com/bclml/yourbook/src/same"
	"github.com/bclml/yourbook/src/shop"
	"github.com/bclml/yourbook/src/store"
	"github.com/bclml/yourbook/src/talk"
	"github.com/bclml/yourbook/src/voice"
	"github.com/bclml/yourbook/src/watch"
)

const boxNumber = 1

// Options configures a box.
type Options struct {
	Listen string // UDP address for friends' boxes
	STUN   string // service that reports this box's public address; empty to skip
	Onions Onions // last way to find friends; nil to go without
	Logger *slog.Logger
	// May says whether this person can use a feature. Nil allows everything.
	May   func(feature string) bool
	Young bool // an adult approves new friends
	// Limit is how many bytes this person's backups may take, or 0.
	Limit func() int64
	// Restart starts this box again, when a change reaches everything.
	Restart func()
	// Enter takes connections from this person's own devices elsewhere.
	Enter func(net.Conn)
	// Every is how often to exchange messages with friends.
	Every time.Duration
	// Wait reports that background work should wait, and Ready that this
	// computer can do big jobs now.
	Wait, Ready func() bool
	// Air is the MeshCore radio that everyone on the box shares, or nil.
	Air *meshcore.Hub
	// Near finds friends on the same network without the internet, or is nil.
	Near *near.Hub
	// Link is the HopCell radio that everyone on the box shares, or nil.
	Link *neighbour.Link
	// Desk connects the phone lines of everyone on the box, and Person is who
	// this is there.
	Desk   *phone.Desk
	Person string
}

// Box is one person's running box.
type Box struct {
	opts   Options
	home   home.Home
	lock   store.Lock
	owner  identity.Contact
	node   *mesh.Node
	issue  func(number uint16) (identity.Device, error)
	sign   func(label string, data []byte) []byte
	talk   *talk.Service
	groups *groups.Service
	desk   *desk.Service
	shop   *shop.Service
	music  *music.Service
	phone  *phone.Service
	casts  *podcast.Service
	air    *meshcore.Node
	pages  *pages.Service
	voice  *voice.Service
	hello  *http.Server
	door   *http.Server // for friends who come through Tor
	log    *slog.Logger

	runningHelper bool
	stop          context.CancelFunc
	loops         sync.WaitGroup
	backupLock    sync.Mutex
	wakeUp        chan struct{}
	greetNow      chan struct{}

	mu          sync.Mutex
	settings    *settings
	endpoints   []string
	outside     netip.AddrPort // as last reported from outside
	onion       string
	met         map[string]time.Time // last direct contact, by friend
	searched    map[string]time.Time // last search through Tor, by friend
	notes       map[string]note
	wanted      map[string]time.Time // labels friends asked for, and when
	helpers     map[string]*helper   // by friend
	busy        bool                 // a backup or restore is running
	arrived     int                  // see Status
	meter       *backup.Meter        // of the backup that runs now
	storing     sync.RWMutex         // held for reading while something is added to the backup
	moveNow     chan struct{}
	moveProblem string
	imported    *ImportResult
	young       bool // new friends need approval

	guests        map[string]guest // friends of friends, see carry.go
	guestsChanged bool
	carriers      map[string]time.Time // helpers that carry for friends of this box
	collected     map[string]time.Time // last time messages were picked up, by friend
	collectedFor  map[string]int       // for how many senders that was
	heldTried     map[string]time.Time // by held message
	gaveAt        map[string]time.Time // last time a trusted friend's copy was brought up to date

	online    *online.Service
	watch     *watch.Service
	channel   *channel.Channel // this person's own, if any
	space     usage
	visit     *voice.Visit // the room this person is in
	shelf     shelf
	servers   map[string]*serverState // by folder
	near      map[string][]nearby     // by friend
	outsideAt time.Time               // when the internet last worked
	leaveNear func()
	lookNow   chan struct{}

	router RouterStatus
	opened netip.AddrPort // at the router

	pleas     map[string]*plea // for a PIN, see rescue.go
	pleaWith  map[string]bool  // being looked for
	keeper    *keep.Keeper
	keepDoor  *http.Server
	keepNow   KeepStatus // progress and problem only
	sending   sync.Mutex
	quiet     []Quiet
	batch     Batch
	links     *links.Service
	dos       *dos.Service
	same      *same.Book
	jobs      jobs
	team      team
	live      live
	stopBatch context.CancelFunc
	oldLock   sync.Mutex
	oldCopy   older.Progress

	routerNow chan struct{}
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
	lock, err := h.Lock()
	if err != nil {
		return nil, err
	}
	s, err := loadSettings(h.Path(home.SettingsFile), lock)
	if err != nil {
		return nil, err
	}
	if s.HomeOnly {
		opts.STUN, opts.Onions, s.Helper = "", nil, false
	}
	b := &Box{
		opts: opts, home: h, lock: lock, owner: id.Contact(), issue: id.IssueDevice, sign: id.Sign, log: opts.Logger,
		settings: s, young: opts.Young, notes: map[string]note{}, wanted: map[string]time.Time{}, helpers: map[string]*helper{},
		guests: map[string]guest{}, carriers: map[string]time.Time{}, collected: map[string]time.Time{}, collectedFor: map[string]int{}, heldTried: map[string]time.Time{}, gaveAt: map[string]time.Time{},
		servers: map[string]*serverState{}, lookNow: make(chan struct{}, 1), routerNow: make(chan struct{}, 1),
		moveNow: make(chan struct{}, 1), team: newTeam(),
		near: map[string][]nearby{}, pleas: map[string]*plea{}, pleaWith: map[string]bool{},
		met: map[string]time.Time{}, searched: map[string]time.Time{}, runningHelper: s.Helper, wakeUp: make(chan struct{}, 1), greetNow: make(chan struct{}, 1),
	}
	if err := b.afterReplacing(); err != nil {
		return nil, err
	}
	b.node, err = mesh.Start(mesh.Options{
		Identity: id, DeviceNumber: boxNumber, Listen: opts.Listen, Helper: s.Helper, Logger: opts.Logger, Board: b.answerBoard, HomeOnly: s.HomeOnly,
	})
	if err != nil {
		return nil, err
	}
	b.applyCarrying()
	b.loadServers()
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
	if err = b.letAskersIn(); err != nil {
		return nil, err
	}
	if err = b.serveAway(); err != nil {
		return nil, err
	}
	if b.talk, err = talk.Open(b.node, h.Path(home.HistoryFile), lock, b.forFriends, b.justAsItIs); err != nil {
		return nil, err
	}
	if b.groups, err = groups.Open(b.node, h.Path(home.GroupsFile), lock, b.Wake); err != nil {
		return nil, err
	}
	if b.desk, err = desk.Open(b.node, h.Path(home.DeskFile), lock); err != nil {
		return nil, err
	}
	if err = b.openShop(); err != nil {
		return nil, err
	}
	if b.music, err = music.Open(b.node, h.Path(home.MusicFile), lock, b.track); err != nil {
		return nil, err
	}
	if b.phone, err = phone.Open(b.node, h.Path(home.PhoneFile), h.Path(home.PhoneDir), lock); err != nil {
		return nil, err
	}
	opts.Desk.Join(opts.Person, b.phone)
	if b.casts, err = podcast.Open(h.Path(home.PodcastFile), h.Path(home.PodcastDir), lock, channel.Internet()); err != nil {
		return nil, err
	}
	if b.air, err = meshcore.OpenNode(h.Path(home.RadioFile), lock, opts.Young); err != nil {
		return nil, err
	}
	if opts.Air != nil {
		opts.Air.Join(b.air)
	}
	if err = b.openGuests(); err != nil {
		return nil, err
	}
	if err = b.openDos(); err != nil {
		return nil, err
	}
	if err = b.openSame(); err != nil {
		return nil, err
	}
	if b.pages, err = pages.Open(b.node, h.Path(home.PagesFile), h.Path(home.PagesDir), lock); err != nil {
		return nil, err
	}
	if b.voice, err = voice.Open(b.node, b.groups, func(from talk.PersonID) {
		if err := b.talk.MissedCall(from); err != nil {
			b.log.Error("could not note a missed call", "error", err)
		}
	}); err != nil {
		return nil, err
	}
	if b.online, err = online.Open(h.Path("online.json"), lock, webClient()); err != nil {
		return nil, err
	}
	if err = b.openChannel(); err != nil {
		return nil, err
	}
	if b.watch, err = watch.Open(b.node, h.Path("watch"), lock, b.Channel); err != nil {
		return nil, err
	}
	if err = b.serveHello(); err != nil {
		return nil, err
	}
	if err = b.serveKeep(); err != nil {
		return nil, err
	}
	if err = b.openDoor(id); err != nil {
		return nil, err
	}
	b.findEndpoints(ctx)
	b.openNear()
	b.loops.Go(func() {
		// The password may have changed while this section was locked.
		if err := b.SavePassword(); err != nil {
			b.log.Warn("the backup still opens with the earlier password", "error", err)
		}
	})
	b.loops.Go(func() { b.addressLoop(ctx) })
	b.loops.Go(func() { b.routerLoop(ctx) })
	b.loops.Go(func() { b.fasterLoop(ctx) })
	b.loops.Go(func() { b.helloLoop(ctx) })
	b.loops.Go(func() { b.helperLoop(ctx) })
	b.loops.Go(func() { b.carryLoop(ctx) })
	b.loops.Go(func() { b.serverLoop(ctx) })
	b.loops.Go(func() { b.learnLoop(ctx) })
	b.loops.Go(func() { b.choresLoop(ctx) })
	b.loops.Go(func() { b.talkLoop(ctx) })
	b.loops.Go(func() { b.backupLoop(ctx) })
	b.loops.Go(func() { b.keepLoop(ctx) })
	b.loops.Go(func() { b.careLoop(ctx) })
	b.loops.Go(func() { b.onlineLoop(ctx) })
	return b, nil
}

// Close stops everything and waits for it to finish.
func (b *Box) Close() error {
	b.stop()
	if b.leaveNear != nil {
		b.leaveNear()
	}
	var errs []error
	if b.hello != nil {
		errs = append(errs, b.hello.Close())
	}
	if b.keepDoor != nil {
		errs = append(errs, b.keepDoor.Close())
	}
	if b.watch != nil {
		errs = append(errs, b.watch.Close())
	}
	if c := b.Channel(); c != nil {
		errs = append(errs, c.Close())
	}
	b.hangUp()
	if b.air != nil {
		errs = append(errs, b.air.Close())
	}
	if b.casts != nil {
		errs = append(errs, b.casts.Close())
	}
	b.BatchNow(true)
	if b.dos != nil {
		errs = append(errs, b.dos.Close())
	}
	if b.links != nil {
		errs = append(errs, b.links.Close())
	}
	if b.phone != nil {
		errs = append(errs, b.phone.Close())
	}
	if b.voice != nil {
		errs = append(errs, b.voice.Close())
	}
	errs = append(errs, b.closeDoor(), b.node.Close())
	b.loops.Wait()
	if b.groups != nil {
		errs = append(errs, b.groups.Close())
	}
	if b.desk != nil {
		errs = append(errs, b.desk.Close())
	}
	if b.shop != nil {
		errs = append(errs, b.shop.Close())
	}
	if b.pages != nil {
		errs = append(errs, b.pages.Close())
	}
	if b.music != nil {
		errs = append(errs, b.music.Close())
	}
	if b.talk != nil {
		errs = append(errs, b.talk.Close())
	}
	return errors.Join(errs...)
}

// Talk is the box's feed, messages and mail.
func (b *Box) Talk() *talk.Service { return b.talk }

// Radio is this person's own place on the box's MeshCore radio.
func (b *Box) Radio() *meshcore.Node { return b.air }

// Podcasts is what this person follows.
func (b *Box) Podcasts() *podcast.Service { return b.casts }

// Phone is this person's line for ordinary phone numbers.
func (b *Box) Phone() *phone.Service { return b.phone }

// Desk is this person's documents.
func (b *Box) Desk() *desk.Service { return b.desk }

// Owner is the person the box belongs to.
func (b *Box) Owner() identity.Contact { return b.owner }

// Wake exchanges messages now instead of at the next interval.
func (b *Box) Wake() {
	for _, c := range []chan struct{}{b.wakeUp, b.greetNow} {
		select {
		case c <- struct{}{}:
		default:
		}
	}
}

// change edits the settings and saves them. If saving fails nothing changes.
func (b *Box) change(edit func(*settings) error) error {
	path := b.home.Path(home.SettingsFile)
	b.mu.Lock()
	defer b.mu.Unlock()
	err := edit(b.settings)
	if err == nil {
		err = b.settings.save(path, b.lock)
	}
	if err != nil {
		if saved, loadErr := loadSettings(path, b.lock); loadErr == nil {
			b.settings = saved
		}
	}
	return err
}

func (b *Box) talkLoop(ctx context.Context) {
	tick := time.NewTicker(b.opts.Every)
	defer tick.Stop()
	var running sync.WaitGroup
	defer running.Wait()
	var leaving atomic.Bool // the other steps see to it themselves
	leave := func(ctx context.Context) error {
		if !leaving.CompareAndSwap(false, true) {
			return nil
		}
		defer leaving.Store(false)
		return b.leaveWithFriends(ctx)
	}
	for {
		// Each step is independent: a friend may share messages but no feed. And
		// nothing waits for a friend whose box is off.
		for name, step := range map[string]func(context.Context) error{
			"deliver": b.talk.Deliver, "groups": b.groups.Deliver, "feed": b.talk.Refresh, "leave": leave,
		} {
			running.Go(func() {
				if err := step(ctx); err != nil && ctx.Err() == nil {
					b.log.Debug("could not reach every friend", "step", name, "error", err)
				}
			})
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		case <-b.wakeUp:
		}
	}
}

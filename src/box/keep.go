package box

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"time"

	"github.com/bclml/yourbook/src/backup"
	"github.com/bclml/yourbook/src/identity"
	"github.com/bclml/yourbook/src/keep"
	"github.com/bclml/yourbook/src/netinfo"
	"github.com/bclml/yourbook/src/share"
)

const (
	sendEvery   = 24 * time.Hour
	sendRetry   = time.Hour
	keepMbps    = 5 // about a quarter of what Starlink can send
	maxKeepGB   = 1 << 20
	keeperCheck = 5 * time.Minute
)

// keeping is room on this box for a friend's copy.
type keeping struct {
	GB  int    `json:"gb"`
	Dir string `json:"dir"`
}

// keptBy is the friend who holds a copy of this person's backup.
type keptBy struct {
	Friend string    `json:"friend"` // fingerprint
	Mbps   int       `json:"mbps"`
	Last   time.Time `json:"last,omitzero"` // when it was last complete
}

// KeepStatus is both sides of keeping copies with friends.
type KeepStatus struct {
	By      string    `json:"by,omitempty"` // who keeps mine
	Mbps    int       `json:"mbps"`
	Last    time.Time `json:"last"`
	Done    int       `json:"done"`
	All     int       `json:"all"` // above Done while it is being sent or fetched
	Problem string    `json:"problem,omitempty"`
	For     []Kept    `json:"for"` // whose I keep
}

// Kept is one friend's copy on this box.
type Kept struct {
	Friend string `json:"friend"`
	GB     int    `json:"gb"`
	Used   int64  `json:"used"`
	Dir    string `json:"dir"`
}

func (b *Box) keepStatus() KeepStatus {
	b.mu.Lock()
	out := b.keepNow
	k := b.settings.KeptBy
	out.By, out.Mbps, out.Last, out.For = k.Friend, k.Mbps, k.Last, []Kept{}
	for id, o := range b.settings.Keeping {
		out.For = append(out.For, Kept{Friend: id, GB: o.GB, Dir: o.Dir})
	}
	b.mu.Unlock()
	for i := range out.For {
		out.For[i].Used, _ = b.keeper.Size(out.For[i].Dir)
	}
	return out
}

// serveKeep answers friends who have room here. The network lets any friend
// knock, and this decides.
func (b *Box) serveKeep() error {
	l, err := b.node.Listen(share.Keep)
	if err != nil {
		return err
	}
	b.keeper = &keep.Keeper{Offer: func(r *http.Request) (string, int64) {
		at, err := netip.ParseAddrPort(r.RemoteAddr)
		if err != nil {
			return "", 0
		}
		c, ok := b.node.FriendAt(at.Addr(), share.Keep)
		fp, err := c.Fingerprint()
		if !ok || err != nil {
			return "", 0
		}
		b.mu.Lock()
		defer b.mu.Unlock()
		o := b.settings.Keeping[fp]
		return o.Dir, int64(o.GB) << 30
	}}
	b.keepDoor = &http.Server{Handler: b.keeper, ReadHeaderTimeout: 15 * time.Second, IdleTimeout: time.Minute, MaxHeaderBytes: 8 << 10}
	go b.keepDoor.Serve(l)
	return nil
}

// KeepFor offers a friend room for a copy of their backup. 0 GB ends the offer
// and leaves the files where they are.
func (b *Box) KeepFor(friend string, gb int, dir string) error {
	if gb < 0 || gb > maxKeepGB {
		return errors.New("check how much room you offer")
	}
	return b.change(func(s *settings) error {
		f := s.Friends[friend]
		if f == nil {
			return errors.New("you are not friends")
		}
		now := map[string]keeping{}
		for id, o := range s.Keeping {
			now[id] = o
		}
		o := now[friend]
		switch {
		case gb == 0:
			delete(now, friend)
			s.Keeping = now
			return nil
		case o.Dir == "":
			if !filepath.IsAbs(dir) {
				return errors.New("choose a drive for it")
			}
			if entries, err := os.ReadDir(dir); err == nil && len(entries) > 0 && !backup.Exists(dir) {
				return errors.New("that folder is used for something else")
			}
			if err := os.MkdirAll(dir, 0o700); err != nil {
				return err
			}
			o.Dir = filepath.Clean(dir)
		}
		o.GB = gb
		now[friend] = o
		s.Keeping = now
		return nil
	})
}

func (b *Box) keeperBox(friend string, mbps int) (keep.Friend, identity.Contact, error) {
	b.mu.Lock()
	f := b.settings.Friends[friend]
	b.mu.Unlock()
	if f == nil {
		return keep.Friend{}, identity.Contact{}, errors.New("you are not friends")
	}
	c, err := identity.ParseContact(f.Card.Contact)
	return keep.Friend{Mbps: mbps, Pause: b.onCall, Dial: func(ctx context.Context) (net.Conn, error) {
		return b.node.Dial(ctx, c.DeviceAddress(boxNumber), share.Keep)
	}}, c, err
}

// KeepAt chooses the friend who keeps a copy, or nobody. It returns the room
// they offer.
func (b *Box) KeepAt(ctx context.Context, friend string, mbps int) (keep.Room, error) {
	if mbps < 0 || mbps > 100_000 {
		return keep.Room{}, errors.New("check the speed")
	}
	var room keep.Room
	if friend != "" {
		box, _, err := b.keeperBox(friend, 0)
		if err == nil {
			room, err = box.Room(ctx)
		}
		if err != nil {
			return room, err
		}
	}
	return room, b.change(func(s *settings) error {
		if s.KeptBy.Friend != friend {
			s.KeptBy = keptBy{Friend: friend}
		}
		s.KeptBy.Mbps = mbps
		return nil
	})
}

func (b *Box) keepProgress(done, all int) {
	b.mu.Lock()
	b.keepNow.Done, b.keepNow.All = done, all
	b.mu.Unlock()
}

func (b *Box) keepResult(err error) {
	b.mu.Lock()
	b.keepNow = KeepStatus{}
	if err != nil {
		b.keepNow.Problem = err.Error()
	}
	b.mu.Unlock()
}

// keepLoop brings the friend's copy up to date once a day.
func (b *Box) keepLoop(ctx context.Context) {
	tick := time.NewTicker(keeperCheck)
	defer tick.Stop()
	var tried time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		b.mu.Lock()
		k := b.settings.KeptBy
		b.mu.Unlock()
		if k.Friend == "" || time.Since(k.Last) < sendEvery || time.Since(tried) < sendRetry || netinfo.Metered() {
			continue
		}
		if _, c, err := b.keeperBox(k.Friend, 0); err != nil || !b.node.Connected(c) {
			continue
		}
		tried = time.Now()
		b.SendCopy(ctx) // the page shows a problem
	}
}

// SendCopy brings the friend's copy up to date now.
func (b *Box) SendCopy(ctx context.Context) error {
	if !b.sending.TryLock() {
		return errors.New("the copy is being sent already")
	}
	defer b.sending.Unlock()
	b.mu.Lock()
	k, store := b.settings.KeptBy, b.settings.Backup.Store
	b.mu.Unlock()
	if k.Friend == "" || store == "" {
		return errors.New("choose a friend to keep it first")
	}
	friend, c, err := b.keeperBox(k.Friend, k.Mbps)
	if err == nil && b.node.Relayed(c.DeviceAddress(boxNumber)) {
		// It would use up what somebody else gives for messages and calls.
		err = errors.New("your boxes only reach each other through a helper, which is too much work for a backup")
	}
	if err == nil {
		err = friend.Send(ctx, store, b.keepProgress)
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	b.keepResult(err)
	if err != nil {
		return err
	}
	return b.change(func(s *settings) error {
		if s.KeptBy.Friend == k.Friend {
			s.KeptBy.Last = time.Now().UTC()
		}
		return nil
	})
}

// CanBring checks that a folder is free, or holds an unfinished copy.
func CanBring(into string) error {
	if !filepath.IsAbs(into) {
		return errors.New("choose a drive first")
	}
	if entries, err := os.ReadDir(into); err == nil && len(entries) > 0 && !backup.Exists(into) {
		// An unfinished copy has no marker yet, so look for what it would have.
		if _, err := os.Stat(filepath.Join(into, "pieces")); err != nil {
			return errors.New("that folder is used for something else")
		}
	}
	return nil
}

// BringBack copies this person's backup from a friend into a folder, for
// example on a new box.
func (b *Box) BringBack(ctx context.Context, friend, into string) error {
	if err := CanBring(into); err != nil {
		return err
	}
	box, _, err := b.keeperBox(friend, 0)
	if err != nil {
		return err
	}
	err = box.Fetch(ctx, into, b.keepProgress)
	b.keepResult(err)
	if err != nil {
		return err
	}
	_, err = b.home.Open(into)
	return err
}

package box

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/bclml/yourbook/src/identity"
	"github.com/bclml/yourbook/src/mesh"
	"github.com/bclml/yourbook/src/netinfo"
	"github.com/bclml/yourbook/src/share"
)

// This is how someone who forgot their password asks for a PIN, and how the
// helper's box answers. What is behind it is explained in rescue.go.

const (
	pinLife  = 30 * time.Minute
	pinTries = 5
	pinsADay = 5
	pinPause = 24 * time.Hour // after the helper said that it is someone else
)

// TakeRescue keeps a half for a friend.
func (b *Box) TakeRescue(friend string, in RescuePart) error {
	c, err := b.find(friend)
	if err != nil {
		return err
	}
	return b.takeRescue(friend, c.Name(), in)
}

func (b *Box) takeRescue(key, name string, in RescuePart) error {
	b.mu.Lock()
	old := b.settings.Rescues[key]
	b.mu.Unlock()
	if in.ID != "" {
		if len(in.Half) != 32 || len(in.ID) > 100 {
			return errors.New("not understood")
		}
		c, err := identity.ParseContact(in.Contact)
		if err != nil {
			return err
		}
		// It may not be anyone who is known here, or they would stop being a
		// friend.
		fp, err := c.Fingerprint()
		if err != nil {
			return err
		}
		if _, err := b.find(fp); err == nil {
			return errors.New("not understood")
		}
	}
	if err := b.change(func(s *settings) error {
		if in.ID == "" {
			delete(s.Rescues, key)
			return nil
		}
		if s.Rescues == nil {
			s.Rescues = map[string]rescueFor{}
		}
		s.Rescues[key] = rescueFor{in, name}
		return nil
	}); err != nil {
		return err
	}
	if c, err := identity.ParseContact(old.Contact); err == nil && old.Contact != in.Contact {
		if err := b.node.RemoveFriend(c); err != nil {
			return err
		}
	}
	return b.letAskersIn()
}

// letAskersIn tells the network who may ask. They ask from where the friend's
// box was last seen.
func (b *Box) letAskersIn() error {
	b.mu.Lock()
	type asker struct {
		contact string
		reach   mesh.Reach
	}
	all := []asker{}
	for key, r := range b.settings.Rescues {
		if f := b.settings.Friends[key]; f != nil { // family needs no network
			all = append(all, asker{r.Contact, mesh.Reach{Endpoints: netinfo.Clean(f.Card.Endpoints, identity.Overlay)}})
		}
	}
	b.mu.Unlock()
	for _, a := range all {
		c, err := identity.ParseContact(a.contact)
		if err != nil {
			return err
		}
		if err := b.node.SetAsker(c, a.reach); err != nil {
			return err
		}
	}
	return nil
}

// lookForAskers reaches out to friends whose box is away: perhaps they are just
// locked out. Two boxes behind routers only find each other if both try.
func (b *Box) lookForAskers(ctx context.Context, calls *sync.WaitGroup) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for key, r := range b.settings.Rescues {
		if b.settings.Friends[key] == nil || b.pleaWith[key] || time.Since(b.met[key]) < 2*b.opts.Every {
			continue
		}
		c, err := identity.ParseContact(r.Contact)
		if err != nil {
			continue
		}
		b.pleaWith[key] = true
		calls.Go(func() {
			ctx, cancel := context.WithTimeout(ctx, helloTimeout)
			defer cancel()
			if conn, err := b.node.Dial(ctx, c.DeviceAddress(boxNumber), share.Hello); err == nil {
				conn.Close()
			}
			b.mu.Lock()
			defer b.mu.Unlock()
			delete(b.pleaWith, key)
		})
	}
}

// plea is someone asking for a PIN. It is only kept in memory.
type plea struct {
	pin     string
	until   time.Time
	tries   int
	asked   []time.Time
	refused time.Time
}

// Plea is what the helper sees.
type Plea struct {
	Key  string    `json:"key"`
	Name string    `json:"name"`
	PIN  string    `json:"pin"`
	At   time.Time `json:"at"`
}

// Pleas lists who needs help now.
func (b *Box) Pleas() []Plea {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := []Plea{}
	for key, p := range b.pleas {
		if p.pin != "" && time.Now().Before(p.until) {
			out = append(out, Plea{key, b.settings.Rescues[key].Name, p.pin, p.until.Add(-pinLife)})
		}
	}
	slices.SortFunc(out, func(a, b Plea) int { return strings.Compare(a.Key, b.Key) })
	return out
}

// Refuse is for a helper who found out that it is somebody else.
func (b *Box) Refuse(key string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if p := b.pleas[key]; p != nil {
		p.pin, p.refused = "", time.Now()
	}
}

// hear answers a plea. Without a PIN it makes one, and shows it to the helper.
func (b *Box) hear(key, pin string) ([]byte, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	r, ok := b.settings.Rescues[key]
	if !ok {
		return nil, errors.New("they can't help with this any more")
	}
	p := b.pleas[key]
	if p == nil {
		p = &plea{}
		b.pleas[key] = p
	}
	now := time.Now()
	if now.Sub(p.refused) < pinPause {
		return nil, errors.New("they said that it isn't you. Talk to them, and try again tomorrow")
	}
	open := p.pin != "" && now.Before(p.until)
	if pin == "" {
		if open {
			return nil, nil // it is on their screen already
		}
		p.asked = slices.DeleteFunc(p.asked, func(at time.Time) bool { return now.Sub(at) > 24*time.Hour })
		if len(p.asked) >= pinsADay {
			return nil, errors.New("you asked too often. Try again tomorrow")
		}
		n, err := rand.Int(rand.Reader, big.NewInt(1_000_000))
		if err != nil {
			return nil, err
		}
		p.pin, p.until, p.tries, p.asked = fmt.Sprintf("%06d", n), now.Add(pinLife), 0, append(p.asked, now)
		return nil, nil
	}
	if !open {
		return nil, errors.New("this PIN is no longer good. Ask for a new one")
	}
	if subtle.ConstantTimeCompare([]byte(pin), []byte(p.pin)) != 1 {
		if p.tries++; p.tries >= pinTries {
			p.pin = ""
			return nil, errors.New("that was wrong too often. Ask for a new PIN")
		}
		return nil, errors.New("that is not the PIN")
	}
	delete(b.pleas, key)
	return slices.Clone(r.Half), nil
}

type pleaText struct {
	PIN string `json:"pin"`
}

type pleaAnswer struct {
	Half    []byte `json:"half,omitempty"`
	Problem string `json:"problem,omitempty"`
}

// pleaDoor hears from friends' boxes, and from the keys of locked ones.
func (b *Box) pleaDoor(mux *http.ServeMux) {
	mux.HandleFunc("POST /plea", func(w http.ResponseWriter, r *http.Request) {
		address, err := netip.ParseAddrPort(r.RemoteAddr)
		if err != nil {
			http.Error(w, "who are you?", http.StatusBadRequest)
			return
		}
		key := b.askerKey(address.Addr())
		var in pleaText
		if key == "" || json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<10)).Decode(&in) != nil {
			http.Error(w, "not understood", http.StatusForbidden)
			return
		}
		var out pleaAnswer
		if out.Half, err = b.hear(key, in.PIN); err != nil {
			out.Problem = err.Error()
		}
		json.NewEncoder(w).Encode(out)
	})
}

func (b *Box) askerKey(at netip.Addr) string {
	if c, ok := b.node.FriendAt(at, share.Hello); ok {
		id, _ := c.Fingerprint()
		return id
	}
	c, ok := b.node.AskerAt(at)
	if !ok {
		return ""
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	for key, r := range b.settings.Rescues {
		if known, err := identity.ParseContact(r.Contact); err == nil && known.Range() == c.Range() && b.settings.Friends[key] != nil {
			return key
		}
	}
	return ""
}

// From here on, this is the box of the one who forgot.

// Pleader is a connection that only asks for help, for a locked section.
type Pleader struct{ node *mesh.Node }

// NewPleader opens it. Listen is where the section itself would be.
func NewPleader(r Rescue, listen string) (*Pleader, error) {
	id, err := identity.ImportPrivate(r.Key)
	if err != nil {
		return nil, err
	}
	node, err := mesh.Start(mesh.Options{Identity: id, DeviceNumber: boxNumber, Listen: listen})
	if err != nil {
		return nil, err
	}
	for _, h := range r.Rescuers {
		if h.Family {
			continue
		}
		c, err := identity.ParseContact(h.Card.Contact)
		if err == nil {
			err = node.SetFriend(c, nil)
		}
		if err == nil {
			err = node.SetReach(c, mesh.Reach{Endpoints: netinfo.Clean(h.Card.Endpoints, identity.Overlay), Helper: h.Card.Helper})
		}
		if err != nil {
			return nil, errors.Join(err, node.Close())
		}
	}
	return &Pleader{node}, nil
}

// Close ends it.
func (p *Pleader) Close() error { return p.node.Close() }

// Plead asks a friend's box, and keeps trying until the context ends.
func (p *Pleader) Plead(ctx context.Context, to Rescuer, pin string) ([]byte, error) {
	return plead(ctx, p.node, to, pin)
}

// Plead does the same through a section that is still running.
func (b *Box) Plead(ctx context.Context, to Rescuer, pin string) ([]byte, error) {
	return plead(ctx, b.node, to, pin)
}

// PleadHere asks family on the same box. Me is the person who forgot.
func (b *Box) PleadHere(me, pin string) ([]byte, error) { return b.hear(familyKey(me), pin) }

// ErrSilent means that a helper's box didn't answer.
var ErrSilent = errors.New("their box doesn't answer. Ask them to turn it on and sign in")

func plead(ctx context.Context, node *mesh.Node, to Rescuer, pin string) ([]byte, error) {
	c, err := identity.ParseContact(to.Card.Contact)
	if err != nil {
		return nil, err
	}
	for {
		var out pleaAnswer
		if err := tell(ctx, node, c, "/plea", pleaText{pin}, &out); err == nil {
			if out.Problem != "" {
				return nil, errors.New(out.Problem)
			}
			return out.Half, nil
		}
		select {
		case <-ctx.Done():
			return nil, ErrSilent
		case <-time.After(time.Second):
		}
	}
}

// Open puts the two halves together.
func (r Rescue) Open(from Rescuer, half []byte) (*identity.Identity, []byte, error) {
	if len(half) != 32 || len(from.Half) != 32 {
		return nil, nil, errors.New("the two halves don't fit")
	}
	key := make([]byte, 32)
	subtle.XORBytes(key, from.Half, half)
	lock, err := sealWith(key)
	if err != nil {
		return nil, nil, err
	}
	plain, err := lock.Open(nil, nil, r.Sealed, []byte(rescueLabel+r.ID))
	if err != nil {
		return nil, nil, errors.New("their box has an older half. Choose someone else")
	}
	var u unlocked
	if err := json.Unmarshal(plain, &u); err != nil || len(u.Replace) != ed25519.SeedSize {
		return nil, nil, errors.New("the locked identity is damaged")
	}
	id, err := identity.ImportPrivate(u.Identity)
	return id, u.Replace, err
}

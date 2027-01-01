package box

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"os"
	"slices"
	"strings"

	"github.com/bclml/yourbook/src/home"
	"github.com/bclml/yourbook/src/identity"
	"github.com/bclml/yourbook/src/invite"
	"github.com/bclml/yourbook/src/store"
)

// A forgotten password: one friend, or someone in the family, can help.
//
// The identity is locked once more, with a random key. Half of that key stays
// on this box, and the helper's box keeps the other half. Neither says anything
// about the key alone. So a helper can't open anything, and neither can a thief
// who takes the box.
//
// To get the other half, the person needs a PIN. Only the helper sees it, and
// gives it to them after making sure who they are. The helper's box checks it
// itself and allows few tries, so that six numbers are enough.
//
// A section that is locked can't use its identity to reach the helper. For that
// there is a second key, which lies on this box openly. All it can do is ask for
// help (see mesh.SetAsker).

const (
	rescueFile  = "rescue.json"
	rescueLabel = "ownbook rescue"
	maxRescuers = 10
)

// Rescue is the file on this box. It has to be readable while the section is
// locked, so the helpers' names are open in it.
type Rescue struct {
	ID       string    `json:"id"`
	Sealed   []byte    `json:"sealed"`
	Key      []byte    `json:"key"` // that may ask for help
	Rescuers []Rescuer `json:"rescuers"`
}

// Rescuer is one helper.
type Rescuer struct {
	ID     string      `json:"id"` // a friend's fingerprint, or a person on this box
	Family bool        `json:"family,omitempty"`
	Name   string      `json:"name"`
	Half   []byte      `json:"half"` // this box's
	Card   invite.Card `json:"card,omitzero"`
}

// rescue is what the owner's settings remember.
type rescue struct {
	ID     string                `json:"id"`
	Shares map[string]*shareHalf `json:"shares"`
	Former map[string]bool       `json:"former,omitempty"` // still have an older half; true for family
}

type shareHalf struct {
	Family bool   `json:"family,omitempty"`
	Half   []byte `json:"half,omitempty"` // the helper's, gone once they have it
}

func (r rescue) list() []TrustedFriend {
	out := []TrustedFriend{}
	for id, s := range r.Shares {
		out = append(out, TrustedFriend{ID: id, Family: s.Family, Ready: len(s.Half) == 0})
	}
	slices.SortFunc(out, func(a, b TrustedFriend) int { return strings.Compare(a.ID, b.ID) })
	return out
}

// RescuePart is what a helper's box gets to keep. An empty ID means to forget.
type RescuePart struct {
	ID      string `json:"id"`
	Half    []byte `json:"half"`
	Contact string `json:"contact"` // whose key may ask
}

// rescueFor is what this box keeps for someone else.
type rescueFor struct {
	RescuePart
	Name string `json:"name"`
}

// ReadRescue reads the file of a section, which can be locked.
func ReadRescue(h home.Home) (r Rescue, err error) {
	data, err := os.ReadFile(h.Path(rescueFile))
	if errors.Is(err, os.ErrNotExist) {
		return r, nil
	}
	if err == nil {
		err = json.Unmarshal(data, &r)
	}
	return r, err
}

func (b *Box) writeRescue(r Rescue) error {
	data, err := json.Marshal(r)
	if err != nil {
		return err
	}
	return store.Replace(b.home.Path(rescueFile), data)
}

// SetRescue chooses who can help. Family names people on this box by ID.
func (b *Box) SetRescue(password string, friends []string, family map[string]string) error {
	if len(friends)+len(family) > maxRescuers {
		return errors.New("choose fewer people")
	}
	b.mu.Lock()
	plan := b.settings.Backup
	b.mu.Unlock()
	replace, err := b.home.ReplacementKey(password, plan.Store, plan.Second)
	if err != nil {
		return err
	}
	id, err := b.home.Identity()
	if err != nil {
		return err
	}
	secret, err := id.ExportPrivate()
	if err != nil {
		return err
	}
	plain, err := json.Marshal(unlocked{secret, replace.Seed()})
	if err != nil {
		return err
	}
	key := make([]byte, 32)
	rand.Read(key)
	lock, err := sealWith(key)
	if err != nil {
		return err
	}
	asker, err := identity.New(b.owner.Name())
	if err != nil {
		return err
	}
	file := Rescue{ID: rand.Text()}
	if file.Key, err = asker.ExportPrivate(); err != nil {
		return err
	}
	file.Sealed = lock.Seal(nil, nil, plain, []byte(rescueLabel+file.ID))
	next := rescue{ID: file.ID, Shares: map[string]*shareHalf{}, Former: map[string]bool{}}
	add := func(r Rescuer) {
		theirs := make([]byte, len(key))
		rand.Read(theirs)
		r.Half = make([]byte, len(key))
		subtle.XORBytes(r.Half, key, theirs)
		file.Rescuers = append(file.Rescuers, r)
		next.Shares[r.ID] = &shareHalf{Family: r.Family, Half: theirs}
	}
	for person, name := range family {
		add(Rescuer{ID: person, Family: true, Name: name})
	}
	for _, f := range friends {
		c, err := b.find(f)
		if err != nil {
			return err
		}
		b.mu.Lock()
		card := b.settings.Friends[f].Card
		b.mu.Unlock()
		add(Rescuer{ID: f, Name: c.Name(), Card: card})
	}
	slices.SortFunc(file.Rescuers, func(a, b Rescuer) int { return strings.Compare(a.Name+a.ID, b.Name+b.ID) })
	if len(file.Rescuers) == 0 {
		err = os.Remove(b.home.Path(rescueFile))
		if errors.Is(err, os.ErrNotExist) {
			err = nil
		}
	} else {
		err = b.writeRescue(file)
	}
	if err != nil {
		return err
	}
	defer b.greetSoon()
	return b.change(func(s *settings) error {
		for who, share := range s.Rescue.Shares {
			next.Former[who] = share.Family
		}
		for who, family := range s.Rescue.Former {
			next.Former[who] = family
		}
		for who := range next.Shares {
			delete(next.Former, who)
		}
		s.Rescue = next
		return nil
	})
}

func (b *Box) greetSoon() {
	select {
	case b.greetNow <- struct{}{}:
	default:
	}
}

// part is what one helper should get now. Nil means nothing new.
func (b *Box) part(who string, family bool) (*RescuePart, error) {
	b.mu.Lock()
	r := b.settings.Rescue
	was, former := r.Former[who]
	var half []byte
	if s := r.Shares[who]; s != nil && s.Family == family {
		half = s.Half
	}
	b.mu.Unlock()
	if former && was == family {
		return &RescuePart{}, nil
	}
	if len(half) == 0 {
		return nil, nil
	}
	file, err := ReadRescue(b.home)
	if err != nil {
		return nil, err
	}
	asker, err := identity.ImportPrivate(file.Key)
	if err != nil {
		return nil, err
	}
	pem, err := asker.Contact().PEM()
	return &RescuePart{ID: r.ID, Half: half, Contact: pem}, err
}

// given notes that a helper has it.
func (b *Box) given(who string, p *RescuePart) error {
	return b.change(func(s *settings) error {
		if p.ID == "" {
			delete(s.Rescue.Former, who)
		} else if h := s.Rescue.Shares[who]; h != nil && s.Rescue.ID == p.ID {
			h.Half = nil
		}
		return nil
	})
}

// giveRescue brings a friend's half to them, right after a hello. It also keeps
// this box's note of where to find them up to date.
func (b *Box) giveRescue(ctx context.Context, c identity.Contact, id string) error {
	p, err := b.part(id, false)
	if err != nil {
		return err
	}
	if p != nil {
		var ignored struct{}
		if err := b.tell(ctx, c, "/rescue", p, &ignored); err != nil {
			return err
		}
		if err := b.given(id, p); err != nil {
			return err
		}
	}
	b.mu.Lock()
	chosen, f := b.settings.Rescue.Shares[id] != nil, b.settings.Friends[id]
	card := invite.Card{}
	if f != nil {
		card = f.Card
	}
	b.mu.Unlock()
	if !chosen || f == nil {
		return nil
	}
	file, err := ReadRescue(b.home)
	if err != nil {
		return err
	}
	for i, r := range file.Rescuers {
		if r.ID == id && (r.Card.Helper != card.Helper || !slices.Equal(r.Card.Endpoints, card.Endpoints)) {
			file.Rescuers[i].Card = card
			return b.writeRescue(file)
		}
	}
	return nil
}

// PassRescue gives family on the same box their halves. Helper finds a person's
// running section, or nil.
func (b *Box) PassRescue(me string, helper func(person string) *Box) error {
	b.mu.Lock()
	family := []string{}
	for who, s := range b.settings.Rescue.Shares {
		if s.Family {
			family = append(family, who)
		}
	}
	for who, was := range b.settings.Rescue.Former {
		if was {
			family = append(family, who)
		}
	}
	b.mu.Unlock()
	for _, who := range family {
		to := helper(who)
		p, err := b.part(who, true)
		if err != nil {
			return err
		}
		if to == nil || p == nil {
			continue
		}
		if err := to.takeRescue(familyKey(me), b.owner.Name(), *p); err != nil {
			return err
		}
		if err := b.given(who, p); err != nil {
			return err
		}
	}
	return nil
}

// familyKey can't be mistaken for a friend's fingerprint.
func familyKey(person string) string { return "family:" + person }

// forgetRescue is for a friend who isn't one any more.
func (b *Box) forgetRescue(id string) error {
	b.mu.Lock()
	chosen, helped := b.settings.Rescue.Shares[id] != nil, b.settings.Rescues[id]
	b.mu.Unlock()
	if c, err := identity.ParseContact(helped.Contact); err == nil {
		if err := b.node.RemoveFriend(c); err != nil {
			return err
		}
	}
	if chosen {
		file, err := ReadRescue(b.home)
		if err != nil {
			return err
		}
		file.Rescuers = slices.DeleteFunc(file.Rescuers, func(r Rescuer) bool { return r.ID == id && !r.Family })
		if err := b.writeRescue(file); err != nil {
			return err
		}
	}
	return b.change(func(s *settings) error {
		delete(s.Rescue.Shares, id)
		delete(s.Rescue.Former, id)
		delete(s.Rescues, id)
		return nil
	})
}

package box

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"slices"
	"time"

	"github.com/bclml/yourbook/src/home"
	"github.com/bclml/yourbook/src/identity"
)

// Replacing a stolen identity happens in three steps:
//
//  1. Begin makes a new identity. This box keeps using
//     the old identity, to reach friends.
//  2. Each friend's box gets a statement signed with the replacement key, which
//     a thief doesn't have. It then trusts only the new identity.
//  3. Finish switches this box. Friends who were never reached need an invite.

// replacing is a replacement that is under way.
type replacing struct {
	Identity  []byte            `json:"identity"` // the new one
	New       string            `json:"new"`      // its fingerprint
	Public    string            `json:"public"`   // for its own replacement
	Seed      []byte            `json:"seed"`     // the private half of that key
	Statement []byte            `json:"statement"`
	Signature []byte            `json:"signature"`
	Secrets   map[string]string `json:"secrets"` // new ones, by friend
	Told      map[string]bool   `json:"told"`
}

type statement struct {
	Kind    string    `json:"kind"`
	Old     string    `json:"old"`
	Contact string    `json:"contact"`
	Replace string    `json:"replace"`
	Time    time.Time `json:"time"`
}

type replacement struct {
	Statement []byte `json:"statement"`
	Signature []byte `json:"signature"`
	Secret    string `json:"secret"`
}

const statementKind = "ownbook replaced identity v1"

// BeginReplacing starts a replacement, with the person's password.
func (b *Box) BeginReplacing(password string) error {
	b.mu.Lock()
	plan, friends := b.settings.Backup, []string{}
	for id := range b.settings.Friends {
		friends = append(friends, id)
	}
	b.mu.Unlock()
	key, err := b.home.ReplacementKey(password, plan.Store, plan.Second)
	if err != nil {
		return err
	}
	old, err := b.home.Identity()
	if err != nil {
		return err
	}
	next, err := identity.After(old)
	if err != nil {
		return err
	}
	r := replacing{Secrets: map[string]string{}, Told: map[string]bool{}}
	if r.Identity, err = next.ExportPrivate(); err != nil {
		return err
	}
	if r.New, err = next.Contact().Fingerprint(); err != nil {
		return err
	}
	r.Seed = make([]byte, ed25519.SeedSize)
	rand.Read(r.Seed)
	r.Public = hex.EncodeToString(ed25519.NewKeyFromSeed(r.Seed).Public().(ed25519.PublicKey))
	s := statement{Kind: statementKind, Replace: r.Public, Time: time.Now().UTC()}
	if s.Old, err = b.owner.Fingerprint(); err != nil {
		return err
	}
	if s.Contact, err = next.Contact().PEM(); err != nil {
		return err
	}
	if r.Statement, err = json.Marshal(s); err != nil {
		return err
	}
	r.Signature = ed25519.Sign(key, r.Statement)
	for _, id := range friends {
		r.Secrets[id] = rand.Text()
	}
	defer b.Wake()
	return b.change(func(s *settings) error {
		if s.Replacing != nil {
			return errors.New("a replacement is already under way")
		}
		s.Replacing = &r
		return nil
	})
}

// tellReplaced gives one friend the news, right after a hello.
func (b *Box) tellReplaced(ctx context.Context, c identity.Contact, id string) error {
	b.mu.Lock()
	r := b.settings.Replacing
	if r == nil || r.Told[id] || r.Secrets[id] == "" {
		b.mu.Unlock()
		return nil
	}
	news := replacement{r.Statement, r.Signature, r.Secrets[id]}
	b.mu.Unlock()
	var ignored struct{}
	if err := b.tell(ctx, c, "/replaced", news, &ignored); err != nil {
		return err
	}
	return b.change(func(s *settings) error {
		if s.Replacing != nil {
			s.Replacing.Told[id] = true
		}
		return nil
	})
}

// friendReplaced takes news that a friend has a new identity. The signature is
// what counts, not the connection: a thief can connect as the friend too.
func (b *Box) friendReplaced(id string, in replacement) error {
	var s statement
	if err := json.Unmarshal(in.Statement, &s); err != nil || s.Kind != statementKind || s.Old != id || len(in.Secret) < 20 || len(in.Secret) > 100 {
		return errors.New("not understood")
	}
	next, err := identity.ParseContact(s.Contact)
	if err != nil {
		return err
	}
	to, err := next.Fingerprint()
	if err != nil {
		return err
	}
	old, err := b.find(id)
	if err != nil {
		return err
	}
	if next.Name() != old.Name() {
		return errors.New("the name must stay the same")
	}
	if raw, err := hex.DecodeString(s.Replace); err != nil || len(raw) != ed25519.PublicKeySize {
		return errors.New("not understood")
	}
	if err := b.change(func(st *settings) error {
		f := st.Friends[id]
		if f == nil {
			return errors.New("no such friend")
		}
		key, err := hex.DecodeString(f.Replace)
		if err != nil || len(key) != ed25519.PublicKeySize || !ed25519.Verify(key, in.Statement, in.Signature) {
			return errors.New("the signature is wrong")
		}
		if st.Friends[to] != nil {
			return errors.New("already known")
		}
		moved := *f
		moved.Card.Contact, moved.Card.Onion, moved.Secret, moved.Replace = s.Contact, "", in.Secret, s.Replace
		st.Friends[to] = &moved
		delete(st.Friends, id)
		if o, ok := st.Keeping[id]; ok { // their backup here stays theirs
			st.Keeping = maps.Clone(st.Keeping)
			st.Keeping[to] = o
			delete(st.Keeping, id)
		}
		delete(st.Rescues, id)
		if st.KeptBy.Friend == id {
			st.KeptBy.Friend = to
		}
		st.Trusted.Former = slices.Clone(st.Trusted.Former)
		for i, former := range st.Trusted.Former {
			if former == id {
				st.Trusted.Former[i] = to
			}
		}
		if w := st.Trusted.Friends[id]; w != nil {
			st.Trusted.Friends[to] = w
			delete(st.Trusted.Friends, id)
		}
		return nil
	}); err != nil {
		return err
	}
	// The share was for the old identity.
	if err := os.Remove(b.keptFile(id)); err != nil && !errors.Is(err, os.ErrNotExist) {
		b.log.Error("could not remove an old share", "error", err)
	}
	if err := b.home.AddRename(home.Rename{Old: id, New: to}); err != nil {
		b.log.Error("could not join a friend's old and new history", "error", err)
	}
	// Answer first: this also cuts the connection the news came through.
	time.AfterFunc(2*time.Second, func() {
		if b.opts.Restart != nil {
			b.opts.Restart()
			return
		}
		b.mu.Lock()
		f := b.settings.Friends[to]
		b.mu.Unlock()
		err := b.node.RemoveFriend(old)
		if f != nil {
			err = errors.Join(err, b.connect(next, f))
		}
		if err != nil {
			b.log.Error("could not switch to a friend's new identity", "error", err)
		}
	})
	return nil
}

// FinishReplacing changes the identity of a section that is not running.
func FinishReplacing(h home.Home, password string) error {
	lock, err := h.Lock()
	if err != nil {
		return err
	}
	s, err := loadSettings(h.Path(home.SettingsFile), lock)
	if err != nil {
		return err
	}
	if s.Replacing == nil {
		return errors.New("no replacement is under way")
	}
	next, err := identity.ImportPrivate(s.Replacing.Identity)
	if err != nil {
		return err
	}
	return h.Become(next, s.Replacing.Seed, password)
}

// afterReplacing puts the settings in order at the first start with a new
// identity.
func (b *Box) afterReplacing() error {
	r := b.settings.Replacing
	me, err := b.owner.Fingerprint()
	if err != nil || r == nil || r.New != me {
		return err
	}
	// What friends and family keep opens the old identity.
	if err := os.Remove(b.home.Path(rescueFile)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return b.change(func(s *settings) error {
		for id, f := range s.Friends {
			if secret := r.Secrets[id]; secret != "" {
				f.Secret = secret
			}
			f.Untold = !r.Told[id]
		}
		s.Replacing, s.Rescue = nil, rescue{}
		s.Trusted = trusted{}               // their shares hold the old identity
		s.Invites = map[string]openInvite{} // they carry the old identity
		return nil
	})
}

// SavePassword makes a new password open the backup too. If the drive isn't
// connected, the next backup does it.
func (b *Box) SavePassword() error {
	b.mu.Lock()
	plan := b.settings.Backup
	b.mu.Unlock()
	if plan.Store == "" {
		return nil
	}
	b.storing.RLock()
	defer b.storing.RUnlock()
	store, err := b.home.Open(plan.Store)
	if err != nil {
		return err
	}
	return b.home.SaveLocked(store)
}

// Safety is what the page shows about recovery and helping friends.
type Safety struct {
	Trusted   []TrustedFriend `json:"trusted"`
	Rescue    []TrustedFriend `json:"rescue"`    // who helps with a forgotten password
	Keeping   []string        `json:"keeping"`   // friends this person can help
	Replacing *Progress       `json:"replacing"` // nil if none is under way
	NeedsNew  bool            `json:"needsNew"`  // recovered with friends, not replaced yet
	Carrying  Carrying        `json:"carrying"`
	Carried   int64           `json:"carried"` // bytes this month
	Holding   bool            `json:"holding"`
	Heir      Heir            `json:"heir"`
	Wishes    []Wish          `json:"wishes"` // of friends this person can help
}

// Wish is what a friend wants if they are gone.
type Wish struct {
	Heir
	Friend string `json:"friend"`
	Silent int    `json:"silent"` // months since their box was last seen
}

// TrustedFriend is one of three.
type TrustedFriend struct {
	ID    string `json:"id"`
	Ready bool   `json:"ready"`
	// Family is set for someone on the same box. ID is then theirs there.
	Family bool `json:"family,omitempty"`
}

// Progress counts friends who know about the new identity.
type Progress struct {
	Told  int      `json:"told"`
	Still []string `json:"still"` // friends not reached yet
}

// Safety describes recovery now.
func (b *Box) Safety() Safety {
	_, carried := b.node.Carried()
	b.mu.Lock()
	defer b.mu.Unlock()
	s := Safety{
		Rescue:  b.settings.Rescue.list(),
		Trusted: []TrustedFriend{}, Keeping: []string{}, Heir: b.settings.Trusted.Heir, Wishes: []Wish{}, NeedsNew: b.home.CameBack(),
		Carrying: b.settings.Carrying, Carried: carried, Holding: !b.settings.NoHolding,
	}
	for id, w := range b.settings.Trusted.Friends {
		s.Trusted = append(s.Trusted, TrustedFriend{ID: id, Ready: len(w.Share) == 0})
	}
	for id, f := range b.settings.Friends {
		if k, err := b.readKept(id); err == nil {
			s.Keeping = append(s.Keeping, id)
			if k.Heir.Who != "" {
				w := Wish{Heir: k.Heir, Friend: id}
				if !f.Seen.IsZero() {
					w.Silent = int(time.Since(f.Seen).Hours() / 24 / 30)
				}
				s.Wishes = append(s.Wishes, w)
			}
		}
	}
	if r := b.settings.Replacing; r != nil {
		p := Progress{Still: []string{}}
		for id := range b.settings.Friends {
			if r.Told[id] {
				p.Told++
			} else {
				p.Still = append(p.Still, id)
			}
		}
		s.Replacing = &p
	}
	return s
}

// after runs once a friend's box has answered a hello.
func (b *Box) after(ctx context.Context, c identity.Contact, id string) error {
	return errors.Join(b.pickUp(ctx, c), b.giveShares(ctx, c, id), b.giveRescue(ctx, c, id), b.tellReplaced(ctx, c, id))
}

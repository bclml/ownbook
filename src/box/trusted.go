package box

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/bclml/yourbook/src/home"
	"github.com/bclml/yourbook/src/identity"
	"github.com/bclml/yourbook/src/recovery"
)

// Trusted friends can bring back an identity together. Each keeps three things:
// a share of a key, the identity locked with that key, and the friend list
// locked with the identity. Two of the three can unlock it. One can't.

const (
	trustedCount = 3
	updateEvery  = time.Hour
	maxKept      = 8 << 20
)

// trusted is what this box remembers about its owner's trusted friends.
type trusted struct {
	ID      string                `json:"id"` // of this set of shares
	Friends map[string]*shareWith `json:"friends"`
	Sealed  []byte                `json:"sealed,omitempty"` // gone once everyone has it
	Former  []string              `json:"former,omitempty"` // still have an older share
	Heir    Heir                  `json:"heir,omitzero"`
}

// Heir says what should happen with this section if its owner is gone. Trusted
// friends know who may have it, and after how long a silence. Nothing opens by
// itself: two of them have to decide together, and check who is asking.
type Heir struct {
	Who    string `json:"who"`    // a name they know
	Months int    `json:"months"` // of silence
	Note   string `json:"note"`
}

// SetHeir changes that, without the password, as it gives nobody anything
// they don't have already.
func (b *Box) SetHeir(h Heir) error {
	h.Who, h.Note = strings.TrimSpace(h.Who), strings.TrimSpace(h.Note)
	if len(h.Who) > 200 || len(h.Note) > 4000 || h.Who != "" && (h.Months < 1 || h.Months > 60) {
		return errors.New("write a name, and choose how long to wait")
	}
	defer b.Wake()
	return b.change(func(s *settings) error {
		if len(s.Trusted.Friends) == 0 {
			return errors.New("choose three trusted friends first")
		}
		s.Trusted.Heir = h
		return nil
	})
}

type shareWith struct {
	Share []byte    `json:"share,omitempty"` // gone once they have it
	Given time.Time `json:"given"`
	List  string    `json:"list"` // hash of the friend list they have
	Tried time.Time `json:"tried"`
}

// kept is what a friend gave this box to keep. An empty ID means to forget it.
type kept struct {
	ID     string    `json:"id"`
	Share  []byte    `json:"share,omitempty"`
	Sealed []byte    `json:"sealed,omitempty"`
	List   []byte    `json:"list,omitempty"`
	Heir   Heir      `json:"heir,omitzero"`
	Since  time.Time `json:"since"`
}

// unlocked is what two shares open.
type unlocked struct {
	Identity []byte `json:"identity"`
	Replace  []byte `json:"replace"`
}

func sealWith(key []byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCMWithRandomNonce(block)
}

// SetTrusted chooses three trusted friends, or none. It needs the password.
func (b *Box) SetTrusted(password string, friends []string) error {
	slices.Sort(friends)
	friends = slices.Compact(friends)
	if len(friends) != 0 && len(friends) != trustedCount {
		return errors.New("choose three friends")
	}
	b.mu.Lock()
	plan := b.settings.Backup
	b.mu.Unlock()
	replace, err := b.home.ReplacementKey(password, plan.Store, plan.Second)
	if err != nil {
		return err
	}
	next := trusted{ID: rand.Text(), Friends: map[string]*shareWith{}}
	b.mu.Lock()
	next.Heir = b.settings.Trusted.Heir
	b.mu.Unlock()
	if len(friends) > 0 {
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
		next.Sealed = lock.Seal(nil, nil, plain, []byte(next.ID))
		shares, err := recovery.Split(key, trustedCount)
		if err != nil {
			return err
		}
		for i, f := range friends {
			next.Friends[f] = &shareWith{Share: shares[i]}
		}
	}
	defer b.Wake()
	return b.change(func(s *settings) error {
		for f := range next.Friends {
			if s.Friends[f] == nil {
				return errors.New("no such friend")
			}
		}
		for f := range s.Trusted.Friends {
			s.Trusted.Former = append(s.Trusted.Former, f)
		}
		for _, f := range s.Trusted.Former {
			if next.Friends[f] == nil && s.Friends[f] != nil && !slices.Contains(next.Former, f) {
				next.Former = append(next.Former, f)
			}
		}
		s.Trusted = next
		return nil
	})
}

// friendList is the settings a recovered box starts with.
func (b *Box) friendList() (sealed []byte, hash string, err error) {
	b.mu.Lock()
	friends := map[string]*friend{}
	names := []string{}
	for id, f := range b.settings.Friends {
		copied := *f
		copied.Seen, copied.Located = time.Time{}, time.Time{} // these change all the time
		friends[id] = &copied
		names = append(names, id+f.Secret+strings.Join(f.Card.Endpoints, " ")+f.Card.Onion+fmt.Sprint(f.Switches))
	}
	b.mu.Unlock()
	slices.Sort(names)
	sum := sha256.Sum256([]byte(strings.Join(names, "\n")))
	plain, err := json.Marshal(struct {
		Saved   string             `json:"saved"`
		Friends map[string]*friend `json:"friends"`
	}{time.Now().UTC().Format("2006-01-02T15:04:05"), friends})
	if err != nil {
		return nil, "", err
	}
	sealed, err = b.lock.Seal(home.FriendsLabel, plain)
	return sealed, hex.EncodeToString(sum[:]), err
}

// giveShares brings a friend's copy up to date, right after a hello.
func (b *Box) giveShares(ctx context.Context, c identity.Contact, id string) error {
	b.mu.Lock()
	t := b.settings.Trusted
	former := slices.Contains(t.Former, id)
	var with shareWith
	if w := t.Friends[id]; w != nil {
		with = *w
	}
	due := time.Since(b.gaveAt[id]) > updateEvery || len(with.Share) > 0
	b.mu.Unlock()
	var ignored struct{}
	if former {
		if err := b.tell(ctx, c, "/keep", kept{}, &ignored); err != nil {
			return err
		}
		return b.change(func(s *settings) error {
			s.Trusted.Former = slices.DeleteFunc(s.Trusted.Former, func(f string) bool { return f == id })
			return nil
		})
	}
	if t.Friends[id] == nil || !due {
		return nil
	}
	list, hash, err := b.friendList()
	if err != nil {
		return err
	}
	hash += fmt.Sprint(t.Heir)
	if hash == with.List && len(with.Share) == 0 {
		return nil
	}
	give := kept{ID: t.ID, Share: with.Share, List: list, Heir: t.Heir}
	if len(with.Share) > 0 {
		give.Sealed = t.Sealed
	}
	if err := b.tell(ctx, c, "/keep", give, &ignored); err != nil {
		return err
	}
	b.mu.Lock()
	b.gaveAt[id] = time.Now()
	b.mu.Unlock()
	return b.change(func(s *settings) error {
		w := s.Trusted.Friends[id]
		if s.Trusted.ID != t.ID || w == nil {
			return nil // chosen again meanwhile
		}
		w.List = hash
		if len(w.Share) > 0 {
			w.Share, w.Given = nil, time.Now().UTC()
		}
		if !slices.ContainsFunc(friendsOf(s.Trusted), func(w *shareWith) bool { return len(w.Share) > 0 }) {
			s.Trusted.Sealed = nil
		}
		return nil
	})
}

func friendsOf(t trusted) (out []*shareWith) {
	for _, w := range t.Friends {
		out = append(out, w)
	}
	return out
}

func (b *Box) keptFile(friend string) string { return filepath.Join(b.home.Path("kept"), friend) }

const keptLabel = "ownbook kept for a friend"

// keep stores what a friend trusts this box with.
func (b *Box) keep(friend string, in kept) error {
	path := b.keptFile(friend)
	if in.ID == "" {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	in.Since = time.Now().UTC()
	if old, err := b.readKept(friend); err == nil && old.ID == in.ID {
		in.Since = old.Since
		if len(in.Share) == 0 {
			in.Share, in.Sealed = old.Share, old.Sealed
		}
	}
	if len(in.Share) == 0 || len(in.Sealed) == 0 {
		return errors.New("the share is missing")
	}
	data, err := json.Marshal(in)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return b.lock.Write(path, keptLabel, data)
}

func (b *Box) readKept(friend string) (kept, error) {
	var k kept
	data, err := b.lock.Read(b.keptFile(friend), keptLabel)
	if err == nil {
		err = json.Unmarshal(data, &k)
	}
	return k, err
}

// helpAnswer is what goes back to someone who lost their box.
type helpAnswer struct {
	Name        string `json:"name"` // who helped
	Fingerprint string `json:"fingerprint"`
	kept
}

// HelpRecover makes the answer for a friend who lost their box. The owner has
// checked on a call that the request really is from them.
func (b *Box) HelpRecover(friend, ask string) (string, error) {
	if _, err := b.find(friend); err != nil {
		return "", err
	}
	k, err := b.readKept(friend)
	if errors.Is(err, os.ErrNotExist) {
		return "", errors.New("this friend didn't choose you to help with recovery")
	}
	if err != nil {
		return "", err
	}
	plain, err := json.Marshal(helpAnswer{b.owner.Name(), friend, k})
	if err != nil {
		return "", err
	}
	return recovery.Reply(ask, plain)
}

// Helped is what two friends' answers give back.
type Helped struct {
	Identity *identity.Identity
	Seed     []byte
	Lists    [][]byte
}

// OpenHelp combines answers. It returns who helped so far, and the identity
// once there are enough.
func OpenHelp(key []byte, answers []string) (names []string, got *Helped, err error) {
	var all []helpAnswer
	for _, text := range answers {
		plain, err := recovery.OpenReply(key, text)
		if err != nil {
			return nil, nil, err
		}
		var a helpAnswer
		if err := json.Unmarshal(plain, &a); err != nil {
			return nil, nil, errors.New("this answer is damaged")
		}
		names = append(names, a.Name)
		all = append(all, a)
	}
	for i, x := range all {
		for _, y := range all[i+1:] {
			if x.ID != y.ID || x.Fingerprint != y.Fingerprint || bytes.Equal(x.Share, y.Share) {
				continue
			}
			key, err := recovery.Combine(x.Share, y.Share)
			if err != nil {
				return names, nil, err
			}
			lock, err := sealWith(key)
			if err != nil {
				return names, nil, err
			}
			plain, err := lock.Open(nil, nil, x.Sealed, []byte(x.ID))
			if err != nil {
				return names, nil, errors.New("these answers don't fit together")
			}
			var u unlocked
			if err := json.Unmarshal(plain, &u); err != nil {
				return names, nil, err
			}
			id, err := identity.ImportPrivate(u.Identity)
			if err != nil {
				return names, nil, err
			}
			return names, &Helped{id, u.Replace, [][]byte{x.List, y.List}}, nil
		}
	}
	return names, nil, nil
}

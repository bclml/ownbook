package box

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/bclml/yourbook/src/identity"
	"github.com/bclml/yourbook/src/mesh"
	"github.com/bclml/yourbook/src/share"
	"github.com/bclml/yourbook/src/store"
	"github.com/bclml/yourbook/src/talk"
)

// When a friend's box is off, a message can wait on the box of someone who is
// a friend of both. It is sealed with a secret that only the sender and the
// recipient have. The one who keeps it learns that one friend wrote to another,
// when, and how long the message is.
//
// The sender also keeps the message until the recipient confirms it, so nothing
// is lost if the friend in between deletes it or disappears.

const (
	holdFor      = 30 * 24 * time.Hour
	holdCopies   = 2 // on this many friends' boxes
	holdAgain    = time.Hour
	collectEvery = 2 * time.Minute
	maxHeld      = 512 << 10 // one message
	maxHeldAll   = 200       // messages from one sender to one recipient
	maxHeldBox   = 2000      // messages on this box for everyone together, at most 1 GB
	maxPickup    = 8 << 20
)

type heldMessage struct {
	ID     string `json:"id"` // a hash, so it says nothing
	Label  string `json:"label"`
	Sealed []byte `json:"sealed"`
}

type collect struct {
	Labels []string      `json:"labels"` // what this box may pick up
	Done   []heldMessage `json:"done"`   // safely received, without content
}

// collector is a friend who picks up messages under a label.
type collector struct {
	Friend string    `json:"friend"`
	Asked  time.Time `json:"asked"`
}

// holdKeys is like noteKeys, for messages.
func holdKeys(secret, writer string) (label string, lock cipher.AEAD, err error) {
	if secret == "" {
		return "", nil, errors.New("no shared secret")
	}
	key, err := hkdf.Key(sha256.New, []byte(secret), nil, "ownbook held message "+writer, noteLabelBytes+32)
	if err != nil {
		return "", nil, err
	}
	block, err := aes.NewCipher(key[noteLabelBytes:])
	if err != nil {
		return "", nil, err
	}
	lock, err = cipher.NewGCMWithRandomNonce(block)
	return hex.EncodeToString(key[:noteLabelBytes]), lock, err
}

func isHex(s string, size int) bool {
	raw, err := hex.DecodeString(s)
	return err == nil && len(raw) == size
}

func (m heldMessage) named() bool { return isHex(m.Label, noteLabelBytes) && isHex(m.ID, sha256.Size) }

func (b *Box) heldDir(label string) string { return filepath.Join(b.home.Path("held"), label) }

// keepFor takes a message for a friend. It refuses labels that no friend asked
// for, so this box only ever serves its own friends.
func (b *Box) keepFor(m heldMessage) error {
	if !m.named() || len(m.Sealed) == 0 || len(m.Sealed) > maxHeld {
		return errors.New("not accepted")
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	c, ok := b.settings.Collectors[m.Label]
	if !ok || b.settings.NoHolding || time.Since(c.Asked) > holdFor {
		return errors.New("not a friend of mine")
	}
	dir := b.heldDir(m.Label)
	if have, err := os.ReadDir(dir); err == nil && len(have) >= maxHeldAll {
		return errors.New("full")
	}
	if all, err := filepath.Glob(filepath.Join(b.home.Path("held"), "*", "*")); err != nil || len(all) >= maxHeldBox {
		return errors.New("full")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	return store.Replace(filepath.Join(dir, m.ID), m.Sealed)
}

// handOver answers a friend who picks up messages.
func (b *Box) handOver(friend string, in collect) ([]heldMessage, error) {
	if len(in.Labels) > maxNotes || len(in.Done) > maxHeldAll*maxNotes {
		return nil, errors.New("too many")
	}
	news := false
	b.mu.Lock()
	for _, label := range in.Labels {
		c, ok := b.settings.Collectors[label]
		if !isHex(label, noteLabelBytes) || ok && c.Friend != friend {
			b.mu.Unlock()
			return nil, errors.New("not yours")
		}
		news = news || !ok || time.Since(c.Asked) > 24*time.Hour
	}
	b.mu.Unlock()
	if news {
		if err := b.change(func(s *settings) error {
			if s.Collectors == nil {
				s.Collectors = map[string]collector{}
			}
			for label, c := range s.Collectors {
				if c.Friend == friend || time.Since(c.Asked) > holdFor {
					delete(s.Collectors, label)
				}
			}
			for _, label := range in.Labels {
				s.Collectors[label] = collector{friend, time.Now().UTC()}
			}
			return nil
		}); err != nil {
			return nil, err
		}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, m := range in.Done {
		if m.named() && b.settings.Collectors[m.Label].Friend == friend {
			if err := os.Remove(filepath.Join(b.heldDir(m.Label), m.ID)); err != nil && !errors.Is(err, os.ErrNotExist) {
				return nil, err
			}
		}
	}
	out, size := []heldMessage{}, 0
	for _, label := range in.Labels {
		files, err := os.ReadDir(b.heldDir(label))
		if err != nil {
			continue // nothing for them
		}
		for _, f := range files {
			m := heldMessage{ID: f.Name(), Label: label}
			if !m.named() {
				continue // half written when the power went
			}
			if m.Sealed, err = os.ReadFile(filepath.Join(b.heldDir(label), m.ID)); err != nil {
				return nil, err
			}
			if size += len(m.Sealed); size > maxPickup {
				return out, nil // the rest next time
			}
			out = append(out, m)
		}
	}
	return out, nil
}

// clearHeld deletes messages that nobody picked up in time.
func (b *Box) clearHeld() {
	files, _ := filepath.Glob(filepath.Join(b.home.Path("held"), "*", "*"))
	for _, path := range files {
		if info, err := os.Lstat(path); err == nil && info.Mode().IsRegular() && time.Since(info.ModTime()) > holdFor {
			if err := os.Remove(path); err != nil {
				b.log.Error("could not clear an old message", "error", err)
			}
		}
	}
}

// tell makes one request to a friend's box.
func (b *Box) tell(ctx context.Context, c identity.Contact, path string, in, out any) error {
	return tell(ctx, b.node, c, path, in, out)
}

func tell(ctx context.Context, node *mesh.Node, c identity.Contact, path string, in, out any) error {
	body, err := json.Marshal(in)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 2*helloTimeout)
	defer cancel()
	client := http.Client{Transport: &http.Transport{
		DisableKeepAlives: true,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return node.Dial(ctx, c.DeviceAddress(boxNumber), share.Hello)
		},
	}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://box"+path, bytes.NewReader(body))
	if err != nil {
		return err
	}
	res, err := client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("answered %s", res.Status)
	}
	return json.NewDecoder(io.LimitReader(res.Body, 2*maxPickup)).Decode(out)
}

// pickUp asks a friend for messages that wait there for this person.
func (b *Box) pickUp(ctx context.Context, c identity.Contact) (err error) {
	id, err := c.Fingerprint()
	if err != nil {
		return err
	}
	type sender struct {
		id   string
		lock cipher.AEAD
	}
	senders := map[string]sender{}
	ask := collect{}
	b.mu.Lock()
	for from, f := range b.settings.Friends {
		if label, lock, err := holdKeys(f.Secret, from); err == nil && from != id && f.Switches.Allows(share.Messages) && len(ask.Labels) < maxNotes {
			senders[label] = sender{from, lock}
			ask.Labels = append(ask.Labels, label)
		}
	}
	// A new friend's messages can only wait there once this friend knows that
	// they may, so that doesn't wait for its turn.
	if time.Since(b.collected[id]) < collectEvery && b.collectedFor[id] == len(ask.Labels) {
		b.mu.Unlock()
		return nil
	}
	b.collected[id], b.collectedFor[id] = time.Now(), len(ask.Labels)
	b.mu.Unlock()
	defer func() {
		if err != nil { // ask again at the next visit
			b.mu.Lock()
			delete(b.collected, id)
			b.mu.Unlock()
		}
	}()
	for range 20 { // pages
		var found []heldMessage
		if err := b.tell(ctx, c, "/collect", ask, &found); err != nil {
			return err
		}
		ask.Done = nil
		for _, m := range found {
			from, ok := senders[m.Label]
			if !ok {
				continue
			}
			var message talk.Message
			plain, err := from.lock.Open(nil, nil, m.Sealed, []byte(m.Label+m.ID))
			if err == nil {
				err = json.Unmarshal(plain, &message)
			}
			if err == nil {
				err = b.talk.Accept(talk.PersonID(from.id), message)
			}
			if err != nil && !errors.Is(err, talk.ErrNotAccepted) && plain != nil {
				return err // not saved, so leave it there
			}
			ask.Done = append(ask.Done, heldMessage{ID: m.ID, Label: m.Label})
		}
		if len(ask.Done) == 0 {
			return nil
		}
	}
	return nil
}

// leaveWithFriends gives messages for friends who are away to others who know
// them. Each is asked, as this box doesn't know who knows whom.
func (b *Box) leaveWithFriends(ctx context.Context) error {
	me, err := b.owner.Fingerprint()
	if err != nil {
		return err
	}
	var errs []error
	for to, messages := range b.talk.Undelivered() {
		b.mu.Lock()
		f, ok := b.settings.Friends[string(to)]
		away := ok && time.Since(b.met[string(to)]) > 3*b.opts.Every
		secret := ""
		if ok {
			secret = f.Secret
		}
		b.mu.Unlock()
		label, lock, err := holdKeys(secret, me)
		if !away || err != nil {
			continue
		}
		for _, m := range messages {
			sum := sha256.Sum256([]byte(label + string(m.ID)))
			held := heldMessage{ID: hex.EncodeToString(sum[:]), Label: label}
			b.mu.Lock()
			due := time.Since(b.heldTried[held.ID]) > holdAgain
			if due {
				b.heldTried[held.ID] = time.Now()
			}
			b.mu.Unlock()
			if !due {
				continue
			}
			plain, err := json.Marshal(m)
			if err != nil {
				return err
			}
			held.Sealed = lock.Seal(nil, nil, plain, []byte(held.Label+held.ID))
			kept := 0
			for _, c := range b.node.Friends() {
				if id, err := c.Fingerprint(); err != nil || id == string(to) || !b.node.Connected(c) || kept >= holdCopies {
					continue
				}
				var ignored struct{}
				if err := b.tell(ctx, c, "/hold", held, &ignored); err == nil {
					kept++
				}
			}
			b.mu.Lock()
			switch kept {
			case 0: // nobody could take it just now
				b.heldTried[held.ID] = time.Now().Add(10*b.opts.Every - holdAgain)
			case holdCopies:
				b.heldTried[held.ID] = time.Now().Add(holdFor / 2)
			}
			b.mu.Unlock()
		}
	}
	return errors.Join(errs...)
}

// SetHolding chooses whether friends' messages to each other may wait here.
func (b *Box) SetHolding(on bool) error {
	return b.change(func(s *settings) error { s.NoHolding = !on; return nil })
}

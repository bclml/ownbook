package box

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/bclml/yourbook/src/board"
	"github.com/bclml/yourbook/src/identity"
	"github.com/bclml/yourbook/src/invite"
	"github.com/bclml/yourbook/src/mesh"
	"github.com/bclml/yourbook/src/netinfo"
)

// When two friends both get new addresses they lose each other. A friend who is
// still connected to both passes on a sealed note saying where each one is now.
// That friend sees only random-looking labels: not who a note is for, and not
// the address inside. A label that both ask about does show that they know each
// other.

const (
	noteLife       = 10 * time.Minute
	maxNotes       = 500 // in one hello, and kept for each friend
	maxNoteSize    = 2 << 10
	maxNoteSkew    = 24 * time.Hour
	noteLabelBytes = 16
)

// greeting is what boxes tell each other when they connect.
type greeting struct {
	invite.Card
	Time  time.Time         `json:"time"`            // by the sender's clock
	Notes map[string][]byte `json:"notes,omitempty"` // by label, to pass on
	Wants []string          `json:"wants,omitempty"` // labels this box is looking for
	Vouch []string          `json:"vouch,omitempty"` // friends to carry for, see carry.go
	Carry bool              `json:"carry,omitempty"` // this box does so
	// Replace is the public key that may announce a new identity.
	Replace string `json:"replace,omitempty"`
}

type note struct {
	from   string // fingerprint of the friend who left it
	sealed []byte
	left   time.Time
}

type whereabouts struct {
	Endpoints []string  `json:"endpoints"`
	Time      time.Time `json:"time"`
	Via       *via      `json:"via,omitempty"` // a box that carries between us
}

// noteKeys returns the label and lock for notes written by one friend to the
// other. They come from the invite's secret, which only those two know.
func noteKeys(secret, writer string) (label string, lock cipher.AEAD, err error) {
	if secret == "" {
		return "", nil, errors.New("no shared secret")
	}
	key, err := hkdf.Key(sha256.New, []byte(secret), nil, "ownbook note "+writer, noteLabelBytes+32)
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

// writeNotes fills in the notes to leave with the friend called to.
func (b *Box) writeNotes(g *greeting, to string) error {
	me, err := b.owner.Fingerprint()
	if err != nil {
		return err
	}
	g.Notes = map[string][]byte{}
	b.mu.Lock()
	defer b.mu.Unlock()
	here := whereabouts{Endpoints: g.Endpoints, Time: time.Now().UTC(), Via: b.viaFor(to)}
	plain, err := json.Marshal(here)
	for err == nil && here.Via != nil && len(plain) > board.MaxNote-50 && len(here.Endpoints) > 0 {
		here.Endpoints = here.Endpoints[:len(here.Endpoints)-1] // a board takes only short notes
		plain, err = json.Marshal(here)
	}
	if err != nil {
		return err
	}
	for id, f := range b.settings.Friends {
		if id == to || len(g.Notes) >= maxNotes {
			continue
		}
		label, lock, err := noteKeys(f.Secret, me)
		if err != nil {
			continue // added before notes existed
		}
		g.Notes[label] = lock.Seal(nil, nil, plain, nil)
		if label, _, err = noteKeys(f.Secret, id); err != nil {
			return err
		}
		g.Wants = append(g.Wants, label)
	}
	return nil
}

// passOn keeps the notes a friend left, and returns those they asked for.
func (b *Box) passOn(from string, g greeting) map[string][]byte {
	b.mu.Lock()
	defer b.mu.Unlock()
	now := time.Now()
	for label, n := range b.notes {
		if n.from == from || now.Sub(n.left) > noteLife {
			delete(b.notes, label) // replaced below
		}
	}
	for label, asked := range b.wanted {
		if now.Sub(asked) > noteLife {
			delete(b.wanted, label)
		}
	}
	kept := 0
	for label, sealed := range g.Notes {
		_, taken := b.notes[label]
		if taken || kept >= maxNotes || len(label) != 2*noteLabelBytes || len(sealed) > maxNoteSize {
			continue
		}
		b.notes[label] = note{from: from, sealed: sealed, left: now}
		kept++
	}
	found := map[string][]byte{}
	for _, label := range g.Wants[:min(len(g.Wants), maxNotes)] {
		if len(label) == 2*noteLabelBytes {
			b.wanted[label] = now
		}
		if n, ok := b.notes[label]; ok && n.from != from {
			found[label] = n.sealed
		}
	}
	return found
}

// readNotes updates where friends are from the notes another friend passed on.
func (b *Box) readNotes(notes map[string][]byte) error {
	if len(notes) == 0 {
		return nil
	}
	type move struct {
		contact identity.Contact
		reach   mesh.Reach
	}
	var moves []move
	b.mu.Lock()
	for id, f := range b.settings.Friends {
		label, lock, err := noteKeys(f.Secret, id)
		if err != nil {
			continue
		}
		sealed, ok := notes[label]
		if !ok {
			continue
		}
		var w whereabouts
		plain, err := lock.Open(nil, nil, sealed, nil)
		if err != nil || json.Unmarshal(plain, &w) != nil {
			continue
		}
		// An old note must not undo newer news.
		if !w.Time.After(f.Located) || time.Until(w.Time) > maxNoteSkew {
			continue
		}
		f.Located = w.Time
		if w.Via != nil {
			b.useVia(id, w.Via)
		}
		c, err := identity.ParseContact(f.Card.Contact)
		endpoints := netinfo.Clean(w.Endpoints, identity.Overlay)
		if err != nil || len(endpoints) == 0 || slices.Equal(endpoints, f.Card.Endpoints) {
			continue
		}
		f.Card.Endpoints = endpoints
		moves = append(moves, move{c, mesh.Reach{Endpoints: endpoints, Helper: f.Card.Helper}})
	}
	b.mu.Unlock()
	if len(moves) == 0 {
		return nil
	}
	errs := []error{b.change(func(*settings) error { return nil })} // save
	for _, m := range moves {
		errs = append(errs, b.node.SetReach(m.contact, m.reach))
	}
	b.Wake()
	return errors.Join(errs...)
}

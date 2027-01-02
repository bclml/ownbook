package neighbour

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"slices"
	"time"

	"github.com/bclml/yourbook/src/store"
)

// Linking without typing anything.
//
// The radio: the box shows its code as a QR code. The phone that has HopCell's
// app scans it, and gives the code to the radio. See app/lib/neighbours.dart in
// HopCell.
//
// The neighbour: invites and replies between friends say which radio each has,
// see invite.Card. With that, the box asks its own radio to add the friend's.
// Their box does the same, as it takes both.

const (
	pairPrefix = "hopcell://box/"
	pairingFor = 10 * time.Minute // how long the box looks often
	pairEvery  = 3 * time.Second
	mostMet    = 500
)

// Pair makes the text of the QR code that links a radio. It stays the same
// until a radio has used it.
func (l *Link) Pair() (string, error) {
	if l.hub == nil {
		return "", errNoNear
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.pairing = time.Now()
	if !l.file.New {
		raw := make([]byte, 16)
		rand.Read(raw)
		code := make([]byte, len(raw))
		for i, b := range raw {
			code[i] = letters[b&31]
		}
		if err := l.start(file{Code: string(code), Address: l.file.Address, New: true}); err != nil {
			return "", err
		}
	}
	return pairPrefix + l.file.Code, nil
}

// start saves new settings, and begins again with them. The caller holds the lock.
func (l *Link) start(f file) error {
	if err := l.save(f); err != nil {
		return err
	}
	l.state = State{}
	close(l.changed)
	l.changed = make(chan struct{})
	return nil
}

func (l *Link) save(f file) error {
	data, err := json.Marshal(f)
	if err == nil {
		err = store.Replace(l.path, data)
	}
	if err == nil {
		l.file = f
	}
	return err
}

// ValidRadio reports whether this can be the name of a radio.
func ValidRadio(radio string) bool {
	raw, err := hex.DecodeString(radio)
	return err == nil && len(raw) == len(id{}) && hex.EncodeToString(raw) == radio
}

// Radio is the name of this box's own radio, for its friends, or empty.
func (l *Link) Radio() string {
	if l == nil {
		return ""
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.file.Radio
}

// Met is for a friend who was just added with a QR code. If the owner once
// removed their radio in HopCell's app, it is added again.
func (l *Link) Met(radio string) error { return l.forget(radio, false) }

// Left is for someone who is no longer a friend: the radio lets go of them too.
func (l *Link) Left(radio string) error { return l.forget(radio, true) }

func (l *Link) forget(radio string, drop bool) error {
	if l == nil || !ValidRadio(radio) {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.file.Code == "" {
		return nil
	}
	is := func(r string) bool { return r == radio }
	f := l.file
	f.Met = slices.DeleteFunc(slices.Clone(f.Met), is)
	f.Drop = slices.DeleteFunc(slices.Clone(f.Drop), is)
	if drop {
		f.Drop = append(f.Drop, radio)
	}
	return l.save(f)
}

// friendRadios are the radios of everyone's friends on this box. Sections that
// are locked are missing, so this never shows that somebody is gone.
func (l *Link) friendRadios() []string {
	out := []string{}
	for _, w := range l.hub.People() {
		if w.Helps || w.Radios == nil {
			continue
		}
		for _, r := range w.Radios() {
			if ValidRadio(r) && !slices.Contains(out, r) {
				out = append(out, r)
			}
		}
	}
	return out
}

// agree compares the radio's neighbours with the friends here, and says what to
// change. It is repeated with each list until the radio has done it. The caller
// holds the lock.
func (l *Link) agree(own id, friends []string, found map[id]Person) (say [][]byte) {
	f := l.file
	f.New, f.Radio, f.Met, f.Drop = false, hex.EncodeToString(own[:]), slices.Clone(f.Met), nil
	on := func(radio string) (who id, yes bool) {
		hex.Decode(who[:], []byte(radio))
		_, yes = found[who]
		return who, yes
	}
	for _, r := range friends {
		if r == f.Radio || slices.Contains(f.Met, r) {
			continue // it was there before, so the owner removed it themself
		}
		if who, yes := on(r); !yes {
			say = append(say, frame(stepFriends, []byte{1}, who[:]))
		} else if f.Met = append(f.Met, r); len(f.Met) > mostMet {
			f.Met = f.Met[1:]
		}
	}
	for _, r := range l.file.Drop {
		if who, yes := on(r); yes && !slices.Contains(friends, r) { // someone else here may still know them
			say = append(say, frame(stepFriends, []byte{0}, who[:]))
			f.Drop = append(f.Drop, r)
		}
	}
	if f.New != l.file.New || f.Radio != l.file.Radio || !slices.Equal(f.Met, l.file.Met) || !slices.Equal(f.Drop, l.file.Drop) {
		if err := l.save(f); err != nil {
			l.log.Warn("could not save the link to the radio", "error", err)
		}
	}
	return say
}

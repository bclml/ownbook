package linked

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/bclml/yourbook/src/box"
	"github.com/bclml/yourbook/src/homelink"
	"github.com/bclml/yourbook/src/identity"
	"github.com/bclml/yourbook/src/mesh"
	"github.com/bclml/yourbook/src/share"
	"github.com/bclml/yourbook/src/store"
)

const (
	awayFile  = "away.json"
	offFile   = "away-off" // the person wants it off
	tryAgain  = 10 * time.Minute
	renewCard = 6 * time.Hour
	boxDevice = 1
	// A certificate lasts a year, and a device can be away for months.
	renewDevice = 120 * 24 * time.Hour
)

// Away lets this device use the box when it is not at home. It belongs to one
// person, because it goes through their private network.
type Away struct {
	dir    string
	remote *homelink.Remote

	changing sync.Mutex
	mu       sync.Mutex
	saved    *awayState
	node     *mesh.Node
	problem  string
	tried    time.Time // the last time it was switched on by itself
}

type awayState struct {
	Person string       `json:"person"`
	Card   box.AwayCard `json:"card"`
	Issued time.Time    `json:"issued"` // the certificate in it
}

// AwayStatus is what the page shows.
type AwayStatus struct {
	On      bool   `json:"on"`
	Mine    bool   `json:"mine"` // it is this person's
	Now     bool   `json:"now"`  // connected that way at the moment
	Helpers int    `json:"helpers"`
	Problem string `json:"problem,omitempty"`
}

// StartAway reads whether this was switched on.
func StartAway(dir string, remote *homelink.Remote) (*Away, error) {
	a := &Away{dir: dir, remote: remote}
	data, err := os.ReadFile(filepath.Join(dir, awayFile))
	if errors.Is(err, fs.ErrNotExist) {
		return a, nil
	}
	if err != nil {
		return nil, err
	}
	a.saved = &awayState{}
	if err := json.Unmarshal(data, a.saved); err != nil {
		a.saved, a.problem = nil, "Its settings were damaged. Switch it on again at home."
		return a, nil
	}
	remote.SetAway(a.dial)
	return a, nil
}

// Status describes it for a person.
func (a *Away) Status(person string) AwayStatus {
	a.mu.Lock()
	defer a.mu.Unlock()
	s := AwayStatus{Problem: a.problem}
	if a.saved != nil {
		s.On, s.Mine, s.Helpers = true, a.saved.Person == person, len(a.saved.Card.Helpers)
		if a.node != nil {
			if c, err := identity.ParseContact(a.saved.Card.Owner); err == nil {
				s.Now = a.node.Connected(c)
			}
		}
	}
	return s
}

// Set switches it on for the person who is signed in, or off.
func (a *Away) Set(ctx context.Context, person string, session http.Header, on bool) error {
	a.changing.Lock()
	defer a.changing.Unlock()
	off := filepath.Join(a.dir, offFile)
	if !on {
		return errors.Join(store.Replace(off, []byte("off\n")), a.forget())
	}
	if err := a.set(ctx, person, session); err != nil {
		return err
	}
	if err := os.Remove(off); !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// Auto switches it on without being asked, unless the person switched it off.
// A phone leaves the house all the time, and nobody should have to find out
// then that there was a switch for that.
func (a *Away) Auto(ctx context.Context, person string, session http.Header) {
	if !a.changing.TryLock() {
		return
	}
	defer a.changing.Unlock()
	a.mu.Lock()
	wait := a.saved != nil || time.Since(a.tried) < tryAgain
	a.mu.Unlock()
	if wait {
		return
	}
	if _, err := os.Stat(filepath.Join(a.dir, offFile)); !errors.Is(err, fs.ErrNotExist) {
		return
	}
	a.mu.Lock()
	a.tried = time.Now()
	a.mu.Unlock()
	_ = a.set(ctx, person, session) // or the next time
}

// set needs a.changing.
func (a *Away) set(ctx context.Context, person string, session http.Header) error {
	var card box.AwayCard
	if err := a.remote.Call(ctx, "away-card", session, map[string]bool{"fresh": true}, &card); err != nil {
		return err
	}
	if card.Device.KeyPEM == "" {
		return errors.New("the box gave no certificate")
	}
	if err := a.forget(); err != nil {
		return err
	}
	if err := a.save(&awayState{person, card, time.Now().UTC()}); err != nil {
		return err
	}
	a.remote.SetAway(a.dial)
	return nil
}

// Renew keeps the addresses up to date, while the person uses the page.
func (a *Away) Renew(ctx context.Context, person string, session http.Header) {
	if !a.changing.TryLock() {
		return
	}
	defer a.changing.Unlock()
	a.mu.Lock()
	saved, node := a.saved, a.node
	a.mu.Unlock()
	if saved == nil || saved.Person != person || time.Since(saved.Card.Made) < renewCard {
		return
	}
	again := time.Since(saved.Issued) > renewDevice
	var card box.AwayCard
	if a.remote.Call(ctx, "away-card", session, map[string]bool{"fresh": again}, &card) != nil {
		return // the old addresses may still work
	}
	if card.Owner != saved.Card.Owner { // the person got a new identity
		a.mu.Lock()
		a.problem = "Switch this off and on again."
		a.mu.Unlock()
		return
	}
	issued := time.Now().UTC()
	if !again || card.Device.KeyPEM == "" {
		again, issued, card.Device = false, saved.Issued, saved.Card.Device
	}
	if a.save(&awayState{person, card, issued}) != nil || node == nil {
		return
	}
	if again {
		_ = a.Close() // the next connection starts it with the new certificate
		return
	}
	box.UpdateAway(node, card)
}

func (a *Away) save(s *awayState) error {
	data, err := json.Marshal(s)
	if err != nil {
		return err
	}
	if err := store.Replace(filepath.Join(a.dir, awayFile), data); err != nil {
		return err
	}
	a.mu.Lock()
	a.saved, a.problem = s, ""
	a.mu.Unlock()
	return nil
}

func (a *Away) forget() error {
	a.remote.SetAway(nil)
	err := a.Close()
	a.mu.Lock()
	a.saved, a.problem = nil, ""
	a.mu.Unlock()
	if gone := os.Remove(filepath.Join(a.dir, awayFile)); !errors.Is(gone, fs.ErrNotExist) {
		err = errors.Join(err, gone)
	}
	return err
}

// Forget switches it off, when this device stops using the box.
func (a *Away) Forget() error {
	a.changing.Lock()
	defer a.changing.Unlock()
	if err := os.Remove(filepath.Join(a.dir, offFile)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return errors.Join(err, a.forget())
	}
	return a.forget() // another box starts without that choice
}

// Close stops the private network here.
func (a *Away) Close() error {
	a.mu.Lock()
	node := a.node
	a.node = nil
	a.mu.Unlock()
	if node == nil {
		return nil
	}
	return node.Close()
}

// dial starts the private network the first time the box isn't at home.
func (a *Away) dial(ctx context.Context) (net.Conn, error) {
	a.mu.Lock()
	if a.saved == nil {
		a.mu.Unlock()
		return nil, errors.New("not switched on")
	}
	card := a.saved.Card
	if a.node == nil {
		node, err := box.AwayNode(card, "0.0.0.0:0")
		if err != nil {
			a.mu.Unlock()
			return nil, err
		}
		a.node = node
	}
	node := a.node
	a.mu.Unlock()
	owner, err := identity.ParseContact(card.Owner)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	c, err := node.Dial(ctx, owner.DeviceAddress(boxDevice), share.Home)
	if err != nil {
		return nil, errors.New("your box can't be reached from here right now; it must be on, and you must have signed in there since it started")
	}
	return c, nil
}

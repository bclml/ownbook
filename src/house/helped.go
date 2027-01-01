package house

import (
	"crypto/ecdh"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"

	"github.com/bclml/yourbook/src/box"
	"github.com/bclml/yourbook/src/home"
	"github.com/bclml/yourbook/src/identity"
	"github.com/bclml/yourbook/src/recovery"
	"github.com/bclml/yourbook/src/store"
)

// Recovering with trusted friends can take days, so the request is kept here
// until two friends have answered.

type asking struct {
	Key     []byte   `json:"key"`
	Answers []string `json:"answers"`
}

// Asked is the state of a request for help.
type Asked struct {
	Text   string   `json:"text"`   // to send to friends
	Number string   `json:"number"` // to read out to them
	From   []string `json:"from"`   // who answered
	Ready  bool     `json:"ready"`
}

func (h *House) askingFile() string { return filepath.Join(h.root, "asking-friends.json") }

func (h *House) loadAsking() (asking, error) {
	var a asking
	data, err := os.ReadFile(h.askingFile())
	if err == nil {
		err = json.Unmarshal(data, &a)
	}
	return a, err
}

// AskFriends starts a request for help, or returns the one under way. An answer
// from a friend can be added.
func (h *House) AskFriends(answer string) (Asked, error) {
	h.changing.Lock()
	defer h.changing.Unlock()
	a, err := h.loadAsking()
	if errors.Is(err, fs.ErrNotExist) {
		a.Key, _, err = recovery.NewAsk()
	}
	if err != nil {
		return Asked{}, err
	}
	if answer != "" && !slices.Contains(a.Answers, answer) {
		if len(a.Answers) >= 10 {
			return Asked{}, errors.New("too many answers")
		}
		a.Answers = append(a.Answers, answer)
	}
	names, got, err := box.OpenHelp(a.Key, a.Answers)
	if err != nil {
		return Asked{}, err // so a bad answer isn't kept
	}
	data, err := json.Marshal(a)
	if err != nil {
		return Asked{}, err
	}
	if err := os.MkdirAll(h.root, 0o700); err != nil {
		return Asked{}, err
	}
	if err := store.Replace(h.askingFile(), data); err != nil {
		return Asked{}, err
	}
	key, err := ecdh.X25519().NewPrivateKey(a.Key)
	if err != nil {
		return Asked{}, err
	}
	out := Asked{Text: recovery.AskText(key), From: names, Ready: got != nil}
	out.Number, err = recovery.CheckNumber(out.Text)
	return out, err
}

// ImportWithFriends makes a section from two friends' answers. StoreDir is the
// person's backup, if they still have one.
func (h *House) ImportWithFriends(storeDir, password, join string) (string, error) {
	h.changing.Lock()
	a, err := h.loadAsking()
	h.changing.Unlock()
	if err != nil {
		return "", err
	}
	_, got, err := box.OpenHelp(a.Key, a.Answers)
	if err != nil {
		return "", err
	}
	if got == nil {
		return "", errors.New("two friends need to answer first")
	}
	if id, err := h.letBackIn(got.Identity, got.Seed, password); id != "" || err != nil {
		return id, errors.Join(err, h.doneAsking(err))
	}
	id, err := h.enter(join, password, func(s home.Home) error {
		return s.RecoverWith(got.Identity, got.Seed, storeDir, got.Lists)
	})
	if err != nil {
		return "", err
	}
	return id, os.Remove(h.askingFile())
}

func (h *House) doneAsking(err error) error {
	if err != nil {
		return nil
	}
	return os.Remove(h.askingFile())
}

// letBackIn gives someone who still has their section here a new password. It
// returns nothing if they have none here.
func (h *House) letBackIn(who *identity.Identity, seed []byte, password string) (string, error) {
	h.changing.Lock()
	defer h.changing.Unlock()
	print, err := who.Contact().Fingerprint()
	if err != nil {
		return "", err
	}
	for _, p := range h.People() {
		if p.Fingerprint != print || p.NeedsLock {
			continue
		}
		section, err := h.section(p.ID)
		if err != nil {
			return "", err
		}
		if err := section.ResetPassword(who, seed, password); err != nil {
			return "", err
		}
		h.mu.Lock()
		delete(h.tries, p.ID)
		delete(h.nextTry, p.ID)
		h.mu.Unlock()
		if b, err := h.Box(p.ID); err == nil {
			_ = b.SavePassword() // else the next backup does
		}
		return p.ID, nil
	}
	return "", nil
}

// FinishReplacing switches a section to its new identity.
func (h *House) FinishReplacing(id, password string) error {
	h.changing.Lock()
	defer h.changing.Unlock()
	p, open, err := h.unlock(id, password)
	if err != nil {
		return err
	}
	if err := h.stop(id); err != nil {
		return err
	}
	if err := box.FinishReplacing(open, password); err != nil {
		return errors.Join(err, h.start(p, open))
	}
	p, open, err = h.unlock(id, password)
	if err != nil {
		return err
	}
	who, err := open.Identity()
	if err != nil {
		return err
	}
	fingerprint, err := who.Contact().Fingerprint()
	if err != nil {
		return err
	}
	return errors.Join(h.change(func(l *list) error {
		return l.set(id, func(p *Person) { p.Fingerprint = fingerprint })
	}), h.start(p, open))
}

// restart stops and starts a running section, for changes that reach into
// everything it has open.
func (h *House) restart(id string, open home.Home) error {
	h.changing.Lock()
	defer h.changing.Unlock()
	if _, err := h.Box(id); err != nil {
		return nil // signed out or moved meanwhile
	}
	p, err := h.person(id)
	if err != nil {
		return err
	}
	return errors.Join(h.stop(id), h.start(p, open))
}

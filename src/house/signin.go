package house

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"time"

	"github.com/bclml/ownbook/src/home"
)

// ErrMoved means a section is at rest because it lives on another box.
var ErrMoved = errors.New("this section has moved to another box")

// SignIn checks a person's password and wakes their section.
func (h *House) SignIn(id, password string) error {
	h.changing.Lock()
	defer h.changing.Unlock()
	p, open, err := h.unlock(id, password)
	if err != nil {
		return err
	}
	if p.Moved {
		return ErrMoved
	}
	return h.start(p, open)
}

// Unlock opens a section without running it, for the command line.
func (h *House) Unlock(id, password string) (home.Home, error) {
	h.changing.Lock()
	defer h.changing.Unlock()
	_, open, err := h.unlock(id, password)
	return open, err
}

// unlock opens a section. Guessing gets slow after a few wrong passwords.
func (h *House) unlock(id, password string) (Person, home.Home, error) {
	fail := func(err error) (Person, home.Home, error) { return Person{}, home.Home{}, err }
	p, err := h.person(id)
	if err != nil {
		return fail(err)
	}
	h.mu.Lock()
	wait := time.Until(h.nextTry[id])
	h.mu.Unlock()
	if wait > 0 {
		return fail(fmt.Errorf("too many wrong passwords; try again in %d seconds", int(wait.Seconds())+1))
	}
	section, err := h.section(id)
	if err != nil {
		return fail(err)
	}
	if p.NeedsLock {
		return fail(errors.New("choose a password first"))
	}
	open, err := section.Unlock(password)
	h.mu.Lock()
	defer h.mu.Unlock()
	if errors.Is(err, home.ErrPassword) {
		if h.tries[id]++; h.tries[id] >= freeTries {
			h.nextTry[id] = time.Now().Add(retryWait)
		}
	}
	if err != nil {
		return fail(err)
	}
	delete(h.tries, id)
	return p, open, nil
}

// FirstPassword locks a section from before boxes were shared.
func (h *House) FirstPassword(id, password string) error {
	h.changing.Lock()
	defer h.changing.Unlock()
	p, err := h.person(id)
	if err != nil {
		return err
	}
	if !p.NeedsLock {
		return errors.New("this section already has a password")
	}
	section, err := h.section(id)
	if err != nil {
		return err
	}
	if !section.Protected() { // else an earlier try got this far
		if err := section.Encrypt(); err != nil {
			return err
		}
		if err := section.SetPassword(password); err != nil {
			return err
		}
	}
	return h.change(func(l *list) error { return l.set(id, func(p *Person) { p.NeedsLock = false }) })
}

// ChangePassword replaces a password.
func (h *House) ChangePassword(id, old, password string) error {
	h.changing.Lock()
	defer h.changing.Unlock()
	_, open, err := h.unlock(id, old)
	if err != nil {
		return err
	}
	return open.SetPassword(password)
}

// ResetPassword replaces a forgotten password, using the person's own recovery
// code. Whoever runs the box cannot do it for them.
func (h *House) ResetPassword(id, storeDir, code, password string) error {
	h.changing.Lock()
	defer h.changing.Unlock()
	p, err := h.person(id)
	if err != nil {
		return err
	}
	section, err := h.section(id)
	if err != nil {
		return err
	}
	if p.NeedsLock {
		return errors.New("choose a password first")
	}
	return section.ResetPassword(storeDir, code, password, p.Fingerprint)
}

// MoveBack wakes a section that moved out but never started elsewhere. Running
// it in two places at once would lose messages.
func (h *House) MoveBack(id, password string) error {
	h.changing.Lock()
	defer h.changing.Unlock()
	p, open, err := h.unlock(id, password)
	if err != nil {
		return err
	}
	if !p.Moved {
		return errors.New("this section has not moved")
	}
	h.stopGiving(id)
	if err := h.change(func(l *list) error { return l.set(id, func(p *Person) { p.Moved = false }) }); err != nil {
		return err
	}
	return h.start(p, open)
}

// Delete removes a section that has moved out. Backup folders are left alone.
func (h *House) Delete(id, password string) error {
	h.changing.Lock()
	defer h.changing.Unlock()
	p, _, err := h.unlock(id, password)
	if err != nil {
		return err
	}
	if !p.Moved {
		return errors.New("move out first")
	}
	h.stopGiving(id)
	section, err := h.section(id)
	if err != nil {
		return err
	}
	if err := h.change(func(l *list) error {
		l.People = slices.DeleteFunc(l.People, func(p Person) bool { return p.ID == id })
		if p.Runner && len(l.People) > 0 && !slices.ContainsFunc(l.People, func(p Person) bool { return p.Runner }) {
			l.People[0].Runner = true // someone has to be able to let others in
		}
		return nil
	}); err != nil {
		return err
	}
	return os.RemoveAll(section.Path(""))
}

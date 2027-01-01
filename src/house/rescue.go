package house

import (
	"context"
	"errors"
	"fmt"
	"net"
	"time"

	"github.com/bclml/yourbook/src/box"
	"github.com/bclml/yourbook/src/home"
)

// Someone who forgot their password picks a friend, or family on this box, who
// then sees a PIN. How that is safe is explained in package box, rescue.go.

const pleadingLife = 35 * time.Minute

// pleading is a connection for someone who is locked out.
type pleading struct {
	*box.Pleader
	timer *time.Timer
}

// Rescuers lists who can help someone back in.
func (h *House) Rescuers(id string) ([]box.Rescuer, error) {
	section, err := h.section(id)
	if err != nil {
		return nil, err
	}
	r, err := box.ReadRescue(section)
	return r.Rescuers, err
}

// SetRescue chooses them. Family are people on this box.
func (h *House) SetRescue(id, password string, friends, family []string) error {
	if _, err := h.Unlock(id, password); err != nil { // slows down guessing
		return err
	}
	b, err := h.Box(id)
	if err != nil {
		return err
	}
	named := map[string]string{}
	for _, who := range family {
		p, err := h.person(who)
		if err != nil {
			return err
		}
		if p.ID == id || p.Adult != "" || p.Moved {
			return fmt.Errorf("%s can't help with this", p.Name)
		}
		named[p.ID] = p.Name
	}
	if err := b.SetRescue(password, friends, named); err != nil {
		return err
	}
	return h.passRescues()
}

// passRescues gives family what they keep for each other. Both have to be
// signed in, so it happens at every sign-in too.
func (h *House) passRescues() error {
	h.mu.Lock()
	running := map[string]*box.Box{}
	for id, b := range h.boxes {
		running[id] = b
	}
	h.mu.Unlock()
	var errs []error
	for id, b := range running {
		errs = append(errs, b.PassRescue(id, func(person string) *box.Box { return running[person] }))
	}
	return errors.Join(errs...)
}

// AskRescuer makes a PIN show up at a helper.
func (h *House) AskRescuer(ctx context.Context, id, who string) error {
	_, _, err := h.plead(ctx, id, who, "")
	return err
}

// Rescued lets someone back in with that PIN, and a new password.
func (h *House) Rescued(ctx context.Context, id, who, pin, password string) error {
	if err := home.CheckPassword(password); err != nil {
		return err // before the PIN is used up
	}
	if pin == "" {
		return errors.New("type the PIN")
	}
	half, r, err := h.plead(ctx, id, who, pin)
	if err != nil {
		return err
	}
	for _, from := range r.Rescuers {
		if from.ID != who {
			continue
		}
		person, seed, err := r.Open(from, half)
		if err != nil {
			return err
		}
		h.hush(id)
		in, err := h.letBackIn(person, seed, password)
		if err == nil && in != id {
			err = errors.New("that belongs to someone else")
		}
		return err
	}
	return errors.New("choose who can help")
}

func (h *House) plead(ctx context.Context, id, who, pin string) ([]byte, box.Rescue, error) {
	fail := func(err error) ([]byte, box.Rescue, error) { return nil, box.Rescue{}, err }
	p, err := h.person(id)
	if err != nil {
		return fail(err)
	}
	section, err := h.section(id)
	if err != nil {
		return fail(err)
	}
	r, err := box.ReadRescue(section)
	if err != nil {
		return fail(err)
	}
	for _, to := range r.Rescuers {
		if to.ID != who {
			continue
		}
		if to.Family {
			b, err := h.Box(to.ID)
			if err != nil {
				return fail(fmt.Errorf("%s has to sign in on this box first", to.Name))
			}
			half, err := b.PleadHere(id, pin)
			return half, r, err
		}
		ctx, cancel := context.WithTimeout(ctx, 50*time.Second)
		defer cancel()
		if b, err := h.Box(id); err == nil { // it still runs, they only signed out
			half, err := b.Plead(ctx, to, pin)
			return half, r, err
		}
		from, err := h.pleader(p, r)
		if err != nil {
			return fail(err)
		}
		half, err := from.Plead(ctx, to, pin)
		return half, r, err
	}
	return fail(errors.New("choose who can help"))
}

// pleader opens the way to friends for a locked section, or keeps it open.
func (h *House) pleader(p Person, r box.Rescue) (*box.Pleader, error) {
	h.changing.Lock() // so that the section doesn't start at the same address
	defer h.changing.Unlock()
	h.mu.Lock()
	old, running := h.pleading[p.ID], h.boxes[p.ID] != nil
	h.mu.Unlock()
	if old != nil {
		old.timer.Reset(pleadingLife)
		return old.Pleader, nil
	}
	if running {
		return nil, errors.New("try again")
	}
	host, _, err := net.SplitHostPort(h.opts.Listen)
	if err != nil {
		return nil, err
	}
	made, err := box.NewPleader(r, net.JoinHostPort(host, fmt.Sprint(p.Port)))
	if err != nil {
		return nil, err
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.pleading[p.ID] = &pleading{made, time.AfterFunc(pleadingLife, func() { h.hush(p.ID) })}
	return made, nil
}

// hush closes it, as the section needs its address.
func (h *House) hush(id string) {
	h.mu.Lock()
	p := h.pleading[id]
	delete(h.pleading, id)
	h.mu.Unlock()
	if p != nil {
		p.timer.Stop()
		_ = p.Close()
	}
}

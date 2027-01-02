package box

import (
	"errors"
	"slices"
	"strings"

	"github.com/bclml/yourbook/src/identity"
	"github.com/bclml/yourbook/src/invite"
)

// An adult in the household can approve a young person's new friends. Until
// then a new friend is kept apart from the others, so nothing else in YourBook
// connects to them or shows them anything.

// Asking is a new friend who waits for an adult's approval.
type Asking struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	SafetyNumber string `json:"safetyNumber"`
}

// SetYoung says whether new friends need approval. Anyone still waiting when
// that ends has to be added again.
func (b *Box) SetYoung(on bool) error {
	b.mu.Lock()
	b.young = on
	waiting := len(b.settings.Asking)
	b.mu.Unlock()
	if on || waiting == 0 {
		return nil
	}
	return b.change(func(s *settings) error { s.Asking = nil; return nil })
}

// Asking lists the friends who wait for approval.
func (b *Box) Asking() ([]Asking, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := []Asking{}
	for id, f := range b.settings.Asking {
		c, err := identity.ParseContact(f.Card.Contact)
		if err != nil {
			return nil, err
		}
		number, err := invite.SafetyNumber(b.owner, c)
		if err != nil {
			return nil, err
		}
		out = append(out, Asking{ID: id, Name: c.Name(), SafetyNumber: number})
	}
	slices.SortFunc(out, func(x, y Asking) int { return strings.Compare(x.Name+x.ID, y.Name+y.ID) })
	return out, nil
}

// Answer lets a waiting friend in, or turns them away.
func (b *Box) Answer(id string, yes bool) error {
	var f *friend
	if err := b.change(func(s *settings) error {
		waiting, ok := s.Asking[id]
		if !ok {
			return errors.New("nobody is waiting under that name")
		}
		delete(s.Asking, id)
		if yes {
			f = waiting
			s.Friends[id] = f
		}
		return nil
	}); err != nil || !yes {
		return err
	}
	c, err := identity.ParseContact(f.Card.Contact)
	if err != nil {
		return err
	}
	defer b.Wake()
	return b.connect(c, f)
}

// Young tells whether this is a young person's box.
func (b *Box) Young() bool { return b.isYoung() }

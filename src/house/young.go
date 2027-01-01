package house

import (
	"errors"

	"github.com/bclml/yourbook/src/box"
)

// Waiting is a young person's new friend, as shown to the adult who approves.
type Waiting struct {
	box.Asking
	Young     string `json:"young"`
	YoungName string `json:"youngName"`
}

// Waiting lists the friends this adult can approve. A young person's section
// has to be open for that, so they must have signed in since the box started.
func (h *House) Waiting(adult string) ([]Waiting, error) {
	out := []Waiting{}
	for _, p := range h.People() {
		b, err := h.Box(p.ID)
		if p.Adult != adult || p.Adult == "" || err != nil {
			continue
		}
		list, err := b.Asking()
		if err != nil {
			return nil, err
		}
		for _, a := range list {
			out = append(out, Waiting{a, p.ID, p.Name})
		}
	}
	return out, nil
}

// young finds a young person, but only for the adult who looks after them.
func (h *House) young(adult, id string) (*box.Box, error) {
	p, err := h.person(id)
	if err != nil {
		return nil, err
	}
	if p.Adult == "" || p.Adult != adult {
		return nil, errors.New("only the adult who looks after this account can do that")
	}
	return h.Box(id)
}

// Answer approves or turns away a young person's new friend.
func (h *House) Answer(adult, id, friend string, yes bool) error {
	b, err := h.young(adult, id)
	if err != nil {
		return err
	}
	return b.Answer(friend, yes)
}

// GrownUp ends the approvals.
func (h *House) GrownUp(adult, id string) error {
	b, err := h.young(adult, id)
	if err != nil {
		return err
	}
	h.changing.Lock()
	defer h.changing.Unlock()
	if err := h.change(func(l *list) error {
		return l.set(id, func(p *Person) { p.Adult = "" })
	}); err != nil {
		return err
	}
	return b.SetYoung(false)
}

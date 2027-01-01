package house

import (
	"path/filepath"

	"github.com/bclml/yourbook/src/phone"
	"github.com/bclml/yourbook/src/speech"
	"github.com/bclml/yourbook/src/think"
)

// switchboard connects everyone's phone lines, and lets it speak and think.
func (h *House) switchboard() (*phone.Desk, error) {
	d, err := phone.NewDesk(filepath.Join(h.root, "extensions.json"))
	if err != nil {
		return nil, err
	}
	voice := &speech.Mouth{}
	d.Speak, d.Think = voice.Say, h.mind.JSON
	d.People = func() []phone.Person {
		out := []phone.Person{}
		for _, p := range h.People() {
			if !p.Moved && h.May(p.ID, Phone) {
				out = append(out, phone.Person{ID: p.ID, Name: p.Name, Young: p.Adult != ""})
			}
		}
		return out
	}
	return d, nil
}

// Desk is the switchboard for everyone's phone lines.
func (h *House) Desk() *phone.Desk { return h.opts.Desk }

// Mind is the language model at home, if there is one.
func (h *House) Mind() *think.Mind { return h.mind }

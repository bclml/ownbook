package groups

import (
	"errors"
	"slices"

	"github.com/bclml/yourbook/src/talk"
)

// The owner can let members help: add friends of theirs, remove people, and
// change channels. Helpers ask the owner's box, which checks and does it. So
// there is still one box that says what the group is.

// ask is a change that a helper wants. What it does depends on which fields
// are set.
type ask struct {
	Group       string        `json:"group"`
	Expel       talk.PersonID `json:"expel,omitempty"`
	Channel     *Channel      `json:"channel,omitempty"` // to add
	DropChannel string        `json:"dropChannel,omitempty"`
}

func (g Group) helper(id talk.PersonID) bool {
	return slices.ContainsFunc(g.Members, func(m Member) bool { return m.ID == id && m.Helper })
}

// SetHelper lets a member help to run the group, or stops that.
func (s *Service) SetHelper(id string, who talk.PersonID, on bool) error {
	return s.edit(id, func(g *Group) error {
		i := slices.IndexFunc(g.Members, func(m Member) bool { return m.ID == who })
		if i < 0 || who == s.me {
			return errors.New("they are not in this group")
		}
		g.Members[i].Helper = on
		return nil
	})
}

// do makes a change in a group of this person, for themselves or a helper.
func (a ask) do(g *Group, by talk.PersonID) error {
	switch {
	case a.Expel != "":
		if a.Expel == g.Owner {
			return errors.New("close the group instead")
		}
		if by != g.Owner && g.helper(a.Expel) {
			return errors.New("only the owner can remove someone who helps")
		}
		g.Members = slices.DeleteFunc(g.Members, func(m Member) bool { return m.ID == a.Expel })
	case a.Channel != nil:
		g.Channels = append(g.Channels, *a.Channel)
	case a.DropChannel != "":
		g.Channels = slices.DeleteFunc(g.Channels, func(c Channel) bool { return c.ID == a.DropChannel })
	}
	return nil
}

// change does it here, or asks the owner's box.
func (s *Service) change(a ask) error {
	s.mu.Lock()
	g, ok := s.groups[a.Group]
	s.mu.Unlock()
	if !ok || g.Gone || g.Owner != s.me && !g.helper(s.me) {
		return errors.New("only the people who run the group can change it")
	}
	if g.Owner == s.me {
		return s.edit(a.Group, func(g *Group) error { return a.do(g, s.me) })
	}
	e, err := send(g.Owner, "/ask", a)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	defer s.wake()
	return s.record(e)
}

func (s *Service) heardAsk(from talk.PersonID, a ask) error {
	return s.edit(a.Group, func(g *Group) error {
		if !g.helper(from) {
			return errors.New("not theirs to change")
		}
		return a.do(g, from)
	})
}

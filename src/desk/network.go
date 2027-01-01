package desk

import (
	"context"
	"errors"
	"slices"

	"github.com/bclml/yourbook/src/between"
	"github.com/bclml/yourbook/src/share"
)

// A shared document stays on its owner's box. Friends open it there and save it
// there, so there is always one newest version.

type nothing struct{}

type asked struct {
	ID string `json:"id"`
}

func (s *Service) serve() error {
	s.door = between.NewDoor(s.node, share.Papers)
	between.On(s.door, "/papers", func(_ context.Context, who between.Who, _ nothing) ([]Paper, error) {
		out := []Paper{}
		for _, p := range s.List() {
			if slices.Contains(p.With, who.ID) {
				out = append(out, forFriend(p, who.ID))
			}
		}
		return out, nil
	})
	between.On(s.door, "/open", func(_ context.Context, who between.Who, in asked) (Paper, error) {
		p, err := s.Get(in.ID)
		if err != nil || !slices.Contains(p.With, who.ID) {
			return Paper{}, errGone
		}
		return forFriend(p, who.ID), nil
	})
	between.On(s.door, "/save", func(_ context.Context, who between.Who, in Paper) (Paper, error) {
		old, err := s.Get(in.ID)
		if err != nil || !slices.Contains(old.With, who.ID) {
			return Paper{}, errGone
		}
		p, newer, err := s.save(who.ID, in)
		if err == nil && newer {
			err = between.ErrNewer
		}
		return forFriend(p, who.ID), err
	})
	return s.door.Open()
}

// forFriend leaves out who else it is shared with.
func forFriend(p Paper, who string) Paper {
	p.With = []string{who}
	return p
}

// Theirs is a document on a friend's box.
type Theirs struct {
	Owner string `json:"owner"`
	Name  string `json:"name"`
	Paper
}

// Shared asks friends' boxes what they share with this person. Boxes that are
// off are left out.
func (s *Service) Shared(ctx context.Context) []Theirs {
	out := []Theirs{}
	between.Everyone(ctx, s.node, share.Papers, "/papers", nothing{}, func(who between.Who, papers []Paper) {
		for _, p := range papers[:min(len(papers), 500)] {
			if slices.Contains(kinds, p.Kind) {
				out = append(out, Theirs{who.ID, who.Contact.Name(), p.without()})
			}
		}
	})
	slices.SortFunc(out, func(a, b Theirs) int { return b.Changed.Compare(a.Changed) })
	return out
}

// Look opens a friend's document.
func (s *Service) Look(ctx context.Context, owner, id string) (Paper, error) {
	c, err := between.Friend(s.node, owner)
	if err != nil {
		return Paper{}, err
	}
	var p Paper
	if _, err := between.Ask(ctx, s.node, c, share.Papers, "/open", asked{id}, &p); err != nil {
		return Paper{}, err
	}
	if p.ID != id {
		return Paper{}, errors.New("their box sent something else")
	}
	return p, p.validate()
}

// Write saves a change to a friend's document, like Save.
func (s *Service) Write(ctx context.Context, owner string, in Paper) (Paper, bool, error) {
	c, err := between.Friend(s.node, owner)
	if err != nil {
		return Paper{}, false, err
	}
	var p Paper
	newer, err := between.Ask(ctx, s.node, c, share.Papers, "/save", in, &p)
	if err != nil {
		return Paper{}, false, err
	}
	return p, newer, p.validate()
}

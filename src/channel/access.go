package channel

import (
	"crypto/rand"
	"errors"
	"slices"
	"strings"
	"time"
)

// A viewer is a long random secret that their browser or box keeps. There is no
// account and no email address. The channel stores only a hash of the secret,
// with what it may watch. Someone who loses the secret loses access, so the
// page lets people copy it.

// Grant lets a viewer watch something.
type Grant struct {
	What  string    `json:"what"`  // "video:ID", "tier:ID", or "network:ID"
	Until time.Time `json:"until"` // zero for good
	// Sub is the subscription at the payment provider that extends this.
	Sub  string    `json:"sub,omitempty"`
	Next time.Time `json:"next,omitzero"` // when to ask the provider again
	Code string    `json:"code,omitempty"`
	// Ends means the viewer cancelled, and it runs out.
	Ends bool `json:"ends,omitempty"`
}

func (g Grant) good() bool { return g.Until.IsZero() || time.Now().Before(g.Until) }

// NewViewer makes a secret.
func NewViewer() string { return rand.Text() + rand.Text() }

func viewerOK(secret string) bool { return len(secret) >= 40 && len(secret) <= 128 }

// may decides who can watch. The caller holds mu. It returns the grant that
// allowed it, which decides about ads and counts for networks.
func (c *Channel) may(viewer string, v *Video) (Grant, bool) {
	var found Grant
	ok := v.Access == Free || v.Sponsor != ""
	if !viewerOK(viewer) {
		return found, ok
	}
	for _, g := range c.s.Grants[hash(viewer)] {
		if !g.good() {
			continue
		}
		kind, id, _ := strings.Cut(g.What, ":")
		allowed := false
		switch kind {
		case "video":
			allowed = id == v.ID
		case "tier":
			allowed = v.Access != Buy
		case "network":
			allowed = v.Networks && slices.ContainsFunc(c.s.Networks, func(n Joined) bool { return n.ID == id })
		}
		if allowed {
			ok = true
			if found.What == "" || kind == "tier" {
				found = g
			}
		}
	}
	return found, ok
}

// noAds reports whether a grant is for a subscription without ads.
func (c *Channel) noAds(g Grant) bool {
	return slices.ContainsFunc(c.s.Tiers, func(t Tier) bool { return t.NoAds && g.What == "tier:"+t.ID })
}

// UseTicket gives a viewer what a gift code is for. It works once.
func (c *Channel) UseTicket(viewer, code string) error {
	if !viewerOK(viewer) {
		return errors.New("reload the page and try again")
	}
	code = strings.ToUpper(strings.TrimSpace(code))
	return c.change(func(s *state) error {
		i := slices.IndexFunc(s.Tickets, func(t Ticket) bool { return t.Code == code && !t.Taken })
		if i < 0 {
			return errors.New("that code doesn't work, or was already used")
		}
		t := &s.Tickets[i]
		t.Taken = true
		s.grant(viewer, Grant{What: t.What, Until: until(t.Days)})
		return nil
	})
}

func until(days int) time.Time {
	if days == 0 {
		return time.Time{}
	}
	return time.Now().UTC().AddDate(0, 0, days)
}

// grant adds or extends. Something for good is never shortened.
func (s *state) grant(viewer string, g Grant) { s.grantHash(hash(viewer), g) }

func (s *state) grantHash(id string, g Grant) {
	list := slices.DeleteFunc(s.Grants[id], func(o Grant) bool { return !o.good() && o.Sub == "" })
	for i, o := range list {
		if o.What == g.What && o.Sub == g.Sub {
			if o.Until.IsZero() || !g.Until.IsZero() && g.Until.Before(o.Until) {
				g.Until = o.Until
			}
			list[i] = g
			s.Grants[id] = list
			return
		}
	}
	s.Grants[id] = append(list, g)
}

// Mine is what a viewer has, for their page.
type Mine struct {
	Videos []string `json:"videos"` // that this viewer may watch
	Subs   []MySub  `json:"subs"`
}

// MySub is a viewer's subscription.
type MySub struct {
	Tier  string    `json:"tier"`
	Until time.Time `json:"until"`
	Paid  bool      `json:"paid"` // can be cancelled
	Ends  bool      `json:"ends"`
}

// Mine lists what a viewer has.
func (c *Channel) Mine(viewer string) Mine {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := Mine{Videos: []string{}, Subs: []MySub{}}
	for _, id := range sortedKeys(c.s.Videos) {
		if _, ok := c.may(viewer, c.s.Videos[id]); ok {
			out.Videos = append(out.Videos, id)
		}
	}
	if viewerOK(viewer) {
		for _, g := range c.s.Grants[hash(viewer)] {
			if tier, ok := strings.CutPrefix(g.What, "tier:"); ok && g.good() {
				out.Subs = append(out.Subs, MySub{tier, g.Until, g.Sub != "", g.Ends})
			}
		}
	}
	return out
}

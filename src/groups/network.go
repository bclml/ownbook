package groups

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"sync"
	"time"

	"github.com/bclml/yourbook/src/identity"
	"github.com/bclml/yourbook/src/share"
	"github.com/bclml/yourbook/src/talk"
)

const (
	boxNumber  = 1
	maxRequest = 256 << 10
	patience   = 15 * time.Second
)

func (s *Service) serve() error {
	l, err := s.node.Listen(share.Groups)
	if err != nil {
		return err
	}
	mux := http.NewServeMux()
	receive(s, mux, "/group", s.heardGroup)
	receive(s, mux, "/line", s.heardLine)
	receive(s, mux, "/leave", s.heardLeave)
	receive(s, mux, "/ask", s.heardAsk)
	s.server = &http.Server{Handler: mux, ReadTimeout: patience, WriteTimeout: patience, IdleTimeout: time.Minute, MaxHeaderBytes: 8 << 10}
	go s.server.Serve(l)
	return nil
}

// receive adds something a friend's box can send. Who it is comes from the
// network, never from what they say.
func receive[T any](s *Service, mux *http.ServeMux, path string, do func(talk.PersonID, T) error) {
	mux.HandleFunc("POST "+path, func(w http.ResponseWriter, r *http.Request) {
		at, err := netip.ParseAddrPort(r.RemoteAddr)
		if err != nil {
			http.Error(w, "who are you?", http.StatusForbidden)
			return
		}
		c, ok := s.node.FriendAt(at.Addr(), share.Groups)
		fp, err := c.Fingerprint()
		if !ok || err != nil {
			http.Error(w, "not shared with you", http.StatusForbidden)
			return
		}
		var in T
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, maxRequest)).Decode(&in) != nil {
			http.Error(w, "not understood", http.StatusBadRequest)
			return
		}
		// Saying it was refused is final: the sender won't try again.
		if err := do(talk.PersonID(fp), in); err != nil {
			http.Error(w, "not accepted", http.StatusBadRequest)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
}

func (s *Service) heardGroup(from talk.PersonID, g Group) error {
	if err := g.validate(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	old, known := s.groups[g.ID]
	if g.Owner != from || known && old.Owner != from {
		return errors.New("not theirs")
	}
	if known && g.Version <= old.Version {
		return nil // an old one that took a detour
	}
	if !g.Gone && !g.member(s.me) || !known && g.Gone {
		return errors.New("not for me")
	}
	// Someone who left stays out until they are added again, which makes a
	// version that the owner's box writes after it heard that they left.
	return s.record(event{Group: &g})
}

func (s *Service) heardLine(from talk.PersonID, l Line) error {
	if err := l.validate(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	g, ok := s.groups[l.Group]
	if !ok || g.Gone || !g.channel(l.Channel, false) {
		return errors.New("no such channel")
	}
	switch {
	case g.Owner == s.me && g.member(from):
		l.Author = from // members only speak for themselves
		if now := time.Now().UTC(); l.Sent.After(now) {
			l.Sent = now
		}
	case g.Owner == from && l.Author != s.me:
	default:
		return errors.New("not theirs to say")
	}
	if s.known[lineKey(l)] {
		return nil
	}
	if g.Owner != s.me {
		return s.record(event{Line: &l})
	}
	defer s.wake()
	return s.pass(g, l)
}

func (s *Service) heardLeave(from talk.PersonID, in struct {
	Group string `json:"group"`
}) error {
	return s.edit(in.Group, func(g *Group) error {
		if !g.member(from) || from == s.me {
			return errors.New("not in it")
		}
		g.Members = slices.DeleteFunc(g.Members, func(m Member) bool { return m.ID == from })
		return nil
	})
}

// Deliver tries once to send everything that waits, side by side per person
// and in order for each.
func (s *Service) Deliver(ctx context.Context) error {
	s.mu.Lock()
	to := map[talk.PersonID]bool{}
	for _, p := range s.waiting {
		to[p.To] = true
	}
	s.mu.Unlock()
	if len(to) == 0 {
		return nil
	}
	friends := map[talk.PersonID]identity.Contact{}
	for _, c := range s.node.Friends() {
		if fp, err := c.Fingerprint(); err == nil {
			friends[talk.PersonID(fp)] = c
		}
	}
	var wg sync.WaitGroup
	errs := make(chan error, len(to))
	for id := range to {
		c, ok := friends[id]
		if !ok {
			continue // waits in case they become friends again
		}
		wg.Go(func() {
			if err := s.sending.Take(id, func() error { return s.deliverTo(ctx, id, c) }); err != nil {
				errs <- err
			}
		})
	}
	wg.Wait()
	close(errs)
	var all []error
	for err := range errs {
		all = append(all, err)
	}
	return errors.Join(all...)
}

func (s *Service) deliverTo(ctx context.Context, id talk.PersonID, c identity.Contact) error {
	var queue []parcel
	s.mu.Lock()
	for _, p := range s.waiting {
		if p.To == id {
			queue = append(queue, p)
		}
	}
	s.mu.Unlock()
	for _, p := range queue {
		if err := s.post(ctx, c, p); err != nil {
			return err
		}
		s.mu.Lock()
		err := s.record(event{Sent: p.ID})
		s.mu.Unlock()
		if err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) post(ctx context.Context, c identity.Contact, p parcel) error {
	ctx, cancel := context.WithTimeout(ctx, patience)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://box"+p.Path, bytes.NewReader(p.Body))
	if err != nil {
		return err
	}
	transport := &http.Transport{DisableKeepAlives: true, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return s.node.Dial(ctx, c.DeviceAddress(boxNumber), share.Groups)
	}}
	res, err := transport.RoundTrip(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode/100 == 2 || res.StatusCode == http.StatusBadRequest {
		return nil // arrived, or will never be accepted
	}
	return errors.New(c.Name() + "'s box answered " + res.Status)
}

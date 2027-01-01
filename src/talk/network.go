package talk

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"sync"
	"time"

	"github.com/bclml/ownbook/src/identity"
	"github.com/bclml/ownbook/src/share"
)

const (
	boxNumber      = 1 // a person's main box is always their device 1
	feedPage       = 100
	maxRequestSize = 2 << 20
	requestTimeout = 15 * time.Second
)

func (s *Service) serve() error {
	routes := []struct {
		feature share.Feature
		pattern string
		handler func(http.ResponseWriter, *http.Request, PersonID)
	}{
		{share.Messages, "POST /message", s.receiveMessage},
		{share.Feed, "GET /feed", s.sendFeed},
	}
	for _, r := range routes {
		listener, err := s.node.Listen(r.feature)
		if err != nil {
			return err
		}
		mux := http.NewServeMux()
		mux.HandleFunc(r.pattern, s.friendsOnly(r.feature, r.handler))
		server := &http.Server{
			Handler: mux, ReadTimeout: requestTimeout, WriteTimeout: requestTimeout,
			IdleTimeout: time.Minute, MaxHeaderBytes: 8 << 10,
		}
		s.servers = append(s.servers, server)
		go server.Serve(listener)
	}
	return nil
}

// friendsOnly works out who is calling from their network address, which the
// mesh ties to their signing key. Nothing the caller says about themself counts.
func (s *Service) friendsOnly(f share.Feature, next func(http.ResponseWriter, *http.Request, PersonID)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		address, err := netip.ParseAddrPort(r.RemoteAddr)
		if err == nil {
			if c, ok := s.node.FriendAt(address.Addr(), f); ok {
				if id, err := personID(c); err == nil {
					next(w, r, id)
					return
				}
			}
		}
		http.Error(w, "not shared with you", http.StatusForbidden)
	}
}

func (s *Service) receiveMessage(w http.ResponseWriter, r *http.Request, from PersonID) {
	var m Message
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxRequestSize)).Decode(&m); err != nil {
		http.Error(w, "unreadable message", http.StatusBadRequest)
		return
	}
	m.From = from
	if err := m.validate(); err != nil || !slices.Contains(m.To, s.me) {
		http.Error(w, "message not accepted", http.StatusBadRequest)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	// A repeat means our confirmation was lost, so confirm again.
	if !s.known[messageKey{from, m.ID}] {
		if err := s.record(event{Message: &m}); err != nil {
			http.Error(w, "could not save", http.StatusInternalServerError)
			return
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Service) sendFeed(w http.ResponseWriter, _ *http.Request, _ PersonID) {
	mine := slices.DeleteFunc(s.Feed(), func(p Post) bool { return p.Author != s.me })
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(mine[:min(len(mine), feedPage)])
}

// call makes one request to a friend's box.
func (s *Service) call(ctx context.Context, c identity.Contact, f share.Feature, method, path string, body []byte) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	client := http.Client{Transport: &http.Transport{
		DisableKeepAlives: true,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return s.node.Dial(ctx, c.DeviceAddress(boxNumber), f)
		},
	}}
	req, err := http.NewRequestWithContext(ctx, method, "http://box"+path, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	res, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode/100 != 2 {
		return nil, fmt.Errorf("friend's box answered %s", res.Status)
	}
	return io.ReadAll(io.LimitReader(res.Body, maxRequestSize))
}

// Deliver tries once to send everything waiting. Friends are tried side by
// side, so one box that is off does not hold up the rest.
func (s *Service) Deliver(ctx context.Context) error {
	s.sending.Lock()
	defer s.sending.Unlock()
	friends, err := s.friends()
	if err != nil {
		return err
	}
	queues := map[PersonID][]Message{}
	s.mu.Lock()
	for _, m := range s.messages {
		for _, to := range m.To {
			if s.waiting[delivery{m.ID, to}] && m.From == s.me {
				queues[to] = append(queues[to], m)
			}
		}
	}
	s.mu.Unlock()
	return eachFriend(friends, func(id PersonID, c identity.Contact) error {
		for _, m := range queues[id] {
			body, err := json.Marshal(m)
			if err != nil {
				return err
			}
			if _, err := s.call(ctx, c, share.Messages, http.MethodPost, "/message", body); err != nil {
				return err // keep the order: try the rest next time
			}
			s.mu.Lock()
			err = s.record(event{Delivered: &delivery{m.ID, id}})
			s.mu.Unlock()
			if err != nil {
				return err
			}
		}
		return nil
	})
}

// Refresh fetches new posts from every friend.
func (s *Service) Refresh(ctx context.Context) error {
	friends, err := s.friends()
	if err != nil {
		return err
	}
	return eachFriend(friends, func(id PersonID, c identity.Contact) error {
		body, err := s.call(ctx, c, share.Feed, http.MethodGet, "/feed", nil)
		if err != nil {
			return err
		}
		var posts []Post
		if err := json.Unmarshal(body, &posts); err != nil {
			return errors.New("friend's feed is unreadable")
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		for _, p := range posts[:min(len(posts), feedPage)] {
			p.Author = id // a friend can only post as themself
			if _, have := s.posts[messageKey{id, p.ID}]; have || p.validate() != nil {
				continue
			}
			if err := s.record(event{Post: &p}); err != nil {
				return err
			}
		}
		return nil
	})
}

func eachFriend(friends map[PersonID]identity.Contact, do func(PersonID, identity.Contact) error) error {
	var wg sync.WaitGroup
	var mu sync.Mutex
	var errs []error
	for id, c := range friends {
		wg.Go(func() {
			if err := do(id, c); err != nil {
				mu.Lock()
				defer mu.Unlock()
				errs = append(errs, fmt.Errorf("%s: %w", c.Name(), err))
			}
		})
	}
	wg.Wait()
	return errors.Join(errs...)
}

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

	"github.com/bclml/yourbook/src/identity"
	"github.com/bclml/yourbook/src/share"
)

const (
	boxNumber      = 1 // a person's main box is always their device 1
	feedPage       = 100
	removedPage    = 300
	maxRequestSize = 2 << 20
	requestTimeout = 15 * time.Second
	connectTimeout = 10 * time.Second
)

func (s *Service) serve() error {
	routes := []struct {
		feature share.Feature
		pattern string
		handler func(http.ResponseWriter, *http.Request, PersonID)
	}{
		{share.Messages, "/", s.messageDoor},
		{share.Feed, "/", s.feedDoor},
		{share.Photos, "GET /media", s.sendMedia},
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
		if r.feature == share.Photos || r.feature == share.Messages {
			server.WriteTimeout = 0 // long videos; steady sets its own limit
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

// messageDoor takes messages in, and shows the photos and videos of messages
// this person sent.
func (s *Service) messageDoor(w http.ResponseWriter, r *http.Request, from PersonID) {
	switch r.Method + " " + r.URL.Path {
	case "POST /message":
		s.receiveMessage(w, r, from)
	case "GET /media":
		s.sendMessageMedia(w, r, from)
	case "GET /file":
		s.sendMessageFile(w, r, from)
	default:
		http.NotFound(w, r)
	}
}

func (s *Service) receiveMessage(w http.ResponseWriter, r *http.Request, from PersonID) {
	var m Message
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxRequestSize)).Decode(&m); err != nil {
		http.Error(w, "unreadable message", http.StatusBadRequest)
		return
	}
	err := s.Accept(from, m)
	if errors.Is(err, ErrNotAccepted) {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if err != nil {
		http.Error(w, "could not save", http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// notLater stops a wrong clock, or a trick, from keeping something on top of
// the list for good.
func notLater(t time.Time) time.Time {
	if now := time.Now().UTC(); t.After(now) {
		return now
	}
	return t
}

// ErrNotAccepted means a message breaks the rules, so trying again won't help.
var ErrNotAccepted = errors.New("message not accepted")

// Accept keeps a message that certainly comes from a friend, straight from their
// box or sealed with the secret they share with this person.
func (s *Service) Accept(from PersonID, m Message) error {
	m = m.travelling()
	m.From = from
	m.Sent = notLater(m.Sent)
	if err := m.validate(); err != nil || !slices.Contains(m.To, s.me) {
		return ErrNotAccepted
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	// A repeat means our confirmation was lost, or that it came both ways.
	if s.known[messageKey{from, m.ID}] {
		return nil
	}
	return s.record(event{Message: &m})
}

// Undelivered lists messages that wait for friends' boxes, as they would be sent.
func (s *Service) Undelivered() map[PersonID][]Message {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := map[PersonID][]Message{}
	for _, m := range s.messages {
		for _, to := range m.To {
			if s.waiting[delivery{m.ID, to}] && m.From == s.me {
				out[to] = append(out[to], m.travelling())
			}
		}
	}
	return out
}

// sendFeed also lists posts that were taken back, so friends drop them.
func (s *Service) sendFeed(w http.ResponseWriter, _ *http.Request, _ PersonID) {
	s.mu.Lock()
	var mine, gone []Post
	for _, p := range s.posts {
		if p.Author != s.me || p.over() {
			continue
		}
		p.Items = nil
		if p.Removed {
			gone = append(gone, p)
		} else {
			mine = append(mine, p)
		}
	}
	s.mu.Unlock()
	mine, gone = newestFirst(mine), newestFirst(gone)
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(append(gone[:min(len(gone), removedPage)], mine[:min(len(mine), feedPage)]...))
}

// transport reaches one feature of a friend's box.
func (s *Service) transport(c identity.Contact, f share.Feature) *http.Transport {
	return &http.Transport{
		DisableKeepAlives: true, ResponseHeaderTimeout: requestTimeout,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			// A box that stopped sharing doesn't answer at all.
			ctx, cancel := context.WithTimeout(ctx, connectTimeout)
			defer cancel()
			return s.node.Dial(ctx, c.DeviceAddress(boxNumber), f)
		},
	}
}

// errRefused means the friend's box understood, and said no.
var errRefused = errors.New("refused")

// call makes one request to a friend's box.
func (s *Service) call(ctx context.Context, c identity.Contact, f share.Feature, method, path string, body []byte) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, "http://box"+path, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	res, err := s.transport(c, f).RoundTrip(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode/100 == 4 {
		return nil, fmt.Errorf("friend's box answered %s: %w", res.Status, errRefused)
	}
	if res.StatusCode/100 != 2 {
		return nil, fmt.Errorf("friend's box answered %s", res.Status)
	}
	return io.ReadAll(io.LimitReader(res.Body, maxRequestSize))
}

// Deliver tries once to send everything waiting. Friends are tried side by
// side, so one box that is off does not hold up the rest.
func (s *Service) Deliver(ctx context.Context) error {
	friends, err := s.friends()
	if err != nil {
		return err
	}
	return eachFriend(friends, func(id PersonID, c identity.Contact) error {
		return s.sending.Take(id, func() error { return s.deliverTo(ctx, id, c) })
	})
}

func (s *Service) deliverTo(ctx context.Context, id PersonID, c identity.Contact) error {
	var queue []Message
	s.mu.Lock()
	for _, m := range s.messages {
		if m.From == s.me && slices.Contains(m.To, id) && s.waiting[delivery{m.ID, id}] {
			queue = append(queue, m)
		}
	}
	s.mu.Unlock()
	for _, m := range queue {
		body, err := json.Marshal(m.travelling())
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
	return s.sendReactions(ctx, id, c)
}

// Refresh fetches new posts from every friend.
func (s *Service) Refresh(ctx context.Context) error {
	friends, err := s.friends()
	if err != nil {
		return err
	}
	return eachFriend(friends, func(id PersonID, c identity.Contact) error {
		return s.getting.Take(id, func() error { return s.refreshFrom(ctx, id, c) })
	})
}

func (s *Service) refreshFrom(ctx context.Context, id PersonID, c identity.Contact) error {
	body, err := s.call(ctx, c, share.Feed, http.MethodGet, "/feed", nil)
	if err != nil {
		return err
	}
	var posts []Post
	if err := json.Unmarshal(body, &posts); err != nil {
		return errors.New("friend's feed is unreadable")
	}
	if err := s.keepPosts(id, posts); err != nil {
		return err
	}
	return s.fetchReactions(ctx, id, c)
}

// keepPosts saves what is new in a friend's feed.
func (s *Service) keepPosts(id PersonID, posts []Post) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, p := range posts[:min(len(posts), feedPage+removedPage)] {
		p.Author, p.Items = id, nil // a friend can only post as themself
		p.Time = notLater(p.Time)
		known, have := s.posts[messageKey{id, p.ID}]
		if p.Removed {
			if !have || known.Removed {
				continue
			}
			p = Post{ID: p.ID, Author: id, Time: known.Time, Removed: true}
		} else if have || p.validate() != nil || p.over() || p.Until != nil && time.Until(*p.Until) > storyTime+time.Hour {
			continue
		}
		if err := s.record(event{Post: &p}); err != nil {
			return err
		}
	}
	return nil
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

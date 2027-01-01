package talk

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/bclml/ownbook/src/identity"
	"github.com/bclml/ownbook/src/mesh"
	"github.com/bclml/ownbook/src/store"
)

// event is one stored change. Exactly one field is set.
type event struct {
	Message   *Message  `json:"message,omitempty"`
	Delivered *delivery `json:"delivered,omitempty"`
	Post      *Post     `json:"post,omitempty"`
}

type delivery struct {
	ID string   `json:"id"`
	To PersonID `json:"to"`
}

// messageKey includes the sender so one friend cannot block another friend's
// message by reusing its ID.
type messageKey struct {
	from PersonID
	id   string
}

// Service is the feed, chat and mail of one box.
type Service struct {
	node    *mesh.Node
	me      PersonID
	log     *store.Log
	servers []*http.Server
	sending sync.Mutex // one delivery round at a time

	mu       sync.Mutex
	messages []Message
	known    map[messageKey]bool
	waiting  map[delivery]bool
	posts    map[messageKey]Post
}

// Open loads the box's history from path and starts serving friends.
func Open(node *mesh.Node, path string, lock store.Lock) (*Service, error) {
	me, err := personID(node.Owner())
	if err != nil {
		return nil, err
	}
	s := &Service{
		node: node, me: me,
		known: map[messageKey]bool{}, waiting: map[delivery]bool{}, posts: map[messageKey]Post{},
	}
	s.log, err = store.Open(path, lock, func(raw json.RawMessage) error {
		var e event
		if err := json.Unmarshal(raw, &e); err != nil {
			return err
		}
		s.apply(e)
		return nil
	})
	if err != nil {
		return nil, err
	}
	if err := s.serve(); err != nil {
		return nil, errors.Join(err, s.Close())
	}
	return s, nil
}

func personID(c identity.Contact) (PersonID, error) {
	fp, err := c.Fingerprint()
	return PersonID(fp), err
}

// record stores an event, then applies it. The caller holds mu.
func (s *Service) record(e event) error {
	if err := s.log.Append(e); err != nil {
		return fmt.Errorf("save: %w", err)
	}
	s.apply(e)
	return nil
}

func (s *Service) apply(e event) {
	switch {
	case e.Message != nil:
		m := *e.Message
		s.messages = append(s.messages, m)
		s.known[messageKey{m.From, m.ID}] = true
		if m.From == s.me {
			for _, to := range m.To {
				s.waiting[delivery{m.ID, to}] = true
			}
		}
	case e.Delivered != nil:
		delete(s.waiting, *e.Delivered)
	case e.Post != nil:
		s.posts[messageKey{e.Post.Author, e.Post.ID}] = *e.Post
	}
}

// Send saves a message and queues it for each recipient. Call Deliver to send
// it. It stays queued until the recipient's box confirms it.
func (s *Service) Send(kind Kind, to []PersonID, subject, body string) (Message, error) {
	m := Message{
		ID: rand.Text(), Kind: kind, From: s.me, To: slices.Clone(to),
		Subject: subject, Body: body, Sent: time.Now().UTC(),
	}
	if err := m.validate(); err != nil {
		return Message{}, err
	}
	friends, err := s.friends()
	if err != nil {
		return Message{}, err
	}
	for _, id := range to {
		if _, ok := friends[id]; !ok {
			return Message{}, errors.New("you can only write to friends")
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return m, s.record(event{Message: &m})
}

// Publish adds a post to this person's feed.
func (s *Service) Publish(body string) (Post, error) {
	p := Post{ID: rand.Text(), Author: s.me, Body: body, Time: time.Now().UTC()}
	if err := p.validate(); err != nil {
		return Post{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return p, s.record(event{Post: &p})
}

// Messages returns the messages of one kind, oldest first.
func (s *Service) Messages(kind Kind) []Message {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []Message{}
	for _, m := range s.messages {
		if m.Kind == kind {
			out = append(out, m)
		}
	}
	return out
}

// Feed returns this person's and their friends' posts, newest first.
func (s *Service) Feed() []Post {
	s.mu.Lock()
	defer s.mu.Unlock()
	return newestFirst(slices.AppendSeq([]Post{}, maps.Values(s.posts)))
}

func newestFirst(posts []Post) []Post {
	slices.SortFunc(posts, func(a, b Post) int { return b.Time.Compare(a.Time) })
	return posts
}

// Waiting counts copies of messages not yet confirmed by their recipients.
func (s *Service) Waiting() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.waiting)
}

func (s *Service) friends() (map[PersonID]identity.Contact, error) {
	out := map[PersonID]identity.Contact{}
	for _, c := range s.node.Friends() {
		id, err := personID(c)
		if err != nil {
			return nil, err
		}
		out[id] = c
	}
	return out, nil
}

// Close stops serving friends and closes the history file.
func (s *Service) Close() error {
	var errs []error
	for _, server := range s.servers {
		errs = append(errs, server.Close())
	}
	return errors.Join(append(errs, s.log.Close())...)
}

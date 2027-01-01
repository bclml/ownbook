package talk

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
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
	Reaction  *Reaction `json:"reaction,omitempty"`
	Saved     *saved    `json:"saved,omitempty"`
}

// saved is a bookmark on a post. Only this person knows of it.
type saved struct {
	Author PersonID `json:"author"`
	Post   string   `json:"post"`
	On     bool     `json:"on"`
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

	library  Library
	original Original

	mu        sync.Mutex
	messages  []Message
	known     map[messageKey]bool
	waiting   map[delivery]bool
	posts     map[messageKey]Post // with those taken back, so they stay away
	reactions map[messageKey]map[reactionKey]Reaction
	saved     map[messageKey]bool
}

// Library opens one of the owner's photos or videos as friends may see it.
type Library func(item string) (io.ReadSeekCloser, error)

// Open loads the box's history from path and starts serving friends.
func Open(node *mesh.Node, path string, lock store.Lock, library Library, original Original) (*Service, error) {
	me, err := personID(node.Owner())
	if err != nil {
		return nil, err
	}
	s := &Service{
		node: node, me: me, library: library, original: original,
		reactions: map[messageKey]map[reactionKey]Reaction{},
		saved:     map[messageKey]bool{},
		known:     map[messageKey]bool{}, waiting: map[delivery]bool{}, posts: map[messageKey]Post{},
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
		if e.Post.Removed {
			delete(s.reactions, messageKey{e.Post.Author, e.Post.ID})
		}
	case e.Saved != nil:
		if key := (messageKey{e.Saved.Author, e.Saved.Post}); e.Saved.On {
			s.saved[key] = true
		} else {
			delete(s.saved, key)
		}
	case e.Reaction != nil:
		s.applyReaction(*e.Reaction)
	}
}

// Send saves a message and queues it for each recipient. Call Deliver to send
// it. It stays queued until the recipient's box confirms it.
func (s *Service) Send(kind Kind, to []PersonID, subject, body string) (Message, error) {
	return s.send(Message{Kind: kind, To: slices.Clone(to), Subject: subject, Body: body})
}

// SendMedia sends a chat message with photos and videos. They are only for
// looking at, like those in posts.
func (s *Service) SendMedia(to []PersonID, body string, media []Medium, items []string) (Message, error) {
	return s.SendAllowed(to, body, media, items, OnlyLook)
}

// SendAllowed is SendMedia with a say in what the others may do.
func (s *Service) SendAllowed(to []PersonID, body string, media []Medium, items []string, allow Allow) (Message, error) {
	if len(media) != len(items) {
		return Message{}, errors.New("each photo or video needs a kind")
	}
	return s.send(Message{Kind: Chat, To: slices.Clone(to), Body: body, Media: media, Items: items, Allow: allow})
}

func (s *Service) send(m Message) (Message, error) {
	m.ID, m.From, m.Sent = rand.Text(), s.me, time.Now().UTC()
	if err := m.validate(); err != nil {
		return Message{}, err
	}
	friends, err := s.friends()
	if err != nil {
		return Message{}, err
	}
	for _, id := range m.To {
		if _, ok := friends[id]; !ok {
			return Message{}, errors.New("you can only write to friends")
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return m, s.record(event{Message: &m})
}

// MissedCall writes down that a friend rang and nobody answered.
func (s *Service) MissedCall(from PersonID) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.record(event{Message: &Message{ID: rand.Text(), Kind: Missed, From: from, To: []PersonID{s.me}, Sent: time.Now().UTC()}})
}

// Publish adds a post to this person's feed. Items are their own photos and
// videos, which media describes in the same order.
func (s *Service) Publish(body string, media []Medium, items []string) (Post, error) {
	return s.PublishAllowed(body, media, items, OnlyLook, Extra{})
}

// PublishAllowed is Publish with a say in what friends may do.
func (s *Service) PublishAllowed(body string, media []Medium, items []string, allow Allow, more Extra) (Post, error) {
	if len(media) != len(items) {
		return Post{}, errors.New("each photo or video needs a kind")
	}
	p := Post{ID: rand.Text(), Author: s.me, Body: body, Time: time.Now().UTC(), Media: media, Items: items, Allow: allow, Poll: more.Poll}
	if more.Story {
		until := p.Time.Add(storyTime)
		p.Until = &until
	}
	if err := p.validate(); err != nil {
		return Post{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return p, s.record(event{Post: &p})
}

// PublishLink posts a creator's video.
func (s *Service) PublishLink(body string, link Link) (Post, error) {
	p := Post{ID: rand.Text(), Author: s.me, Body: body, Time: time.Now().UTC(), Watch: &link}
	if err := p.validate(); err != nil {
		return Post{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return p, s.record(event{Post: &p})
}

// Save puts a bookmark on a post, or takes it off.
func (s *Service) Save(author PersonID, post string, on bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if p, ok := s.posts[messageKey{author, post}]; !ok || p.Removed {
		return errors.New("that post is gone")
	}
	return s.record(event{Saved: &saved{author, post, on}})
}

// Saved lists the posts with a bookmark, as author and ID.
func (s *Service) Saved() [][2]string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := [][2]string{}
	for k := range s.saved {
		out = append(out, [2]string{string(k.from), k.id})
	}
	return out
}

// Retract takes a post back. Its photos and videos are gone for everyone at once, and
// its words disappear from a friend's feed when their box next asks.
func (s *Service) Retract(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if p, ok := s.posts[messageKey{s.me, id}]; !ok || p.Removed {
		return errors.New("this is not one of your posts")
	}
	return s.record(event{Post: &Post{ID: id, Author: s.me, Time: time.Now().UTC(), Removed: true}})
}

// Messages returns the messages of one kind, oldest first. Chats include missed
// calls. The sound of voice messages is left out: see ServeVoice.
func (s *Service) Messages(kind Kind) []Message {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []Message{}
	for _, m := range s.messages {
		if m.Kind == kind || kind == Chat && m.Kind == Missed {
			if m.Voice != nil {
				m.Voice = &Recording{Type: m.Voice.Type, Seconds: m.Voice.Seconds}
			}
			if m.From == s.me {
				for _, to := range m.To {
					if s.waiting[delivery{m.ID, to}] {
						m.Waiting = append(m.Waiting, to)
					}
				}
			}
			out = append(out, m)
		}
	}
	return out
}

// Feed returns this person's and their friends' posts, newest first.
func (s *Service) Feed() []Post {
	s.mu.Lock()
	defer s.mu.Unlock()
	return newestFirst(slices.DeleteFunc(slices.Collect(maps.Values(s.posts)), func(p Post) bool { return p.Removed || p.over() }))
}

func newestFirst(posts []Post) []Post {
	if posts == nil {
		posts = []Post{}
	}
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

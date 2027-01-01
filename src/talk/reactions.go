package talk

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/bclml/yourbook/src/identity"
	"github.com/bclml/yourbook/src/share"
)

// Replies and likes live on the box of whoever wrote the post. Others send
// theirs there, and everyone who may see the post fetches them from there. So
// the author decides who sees them and can delete any of them, and two friends
// of the author never need to know each other.
//
// What someone writes while the author's box is off waits here, like a message.

const (
	likeID        = "like" // everyone has at most one like per post
	voteID        = "vote" // and one vote in a poll; the body is the number of the choice
	maxReplies    = 300    // per post
	maxEach       = 30     // replies by one person to one post
	maxName       = 100
	reactionsPage = 1500 << 10 // bytes in one answer
)

// Reaction is a reply to a post, or a like.
type Reaction struct {
	Author PersonID  `json:"author"` // of the post
	Post   string    `json:"post"`
	ID     string    `json:"id"`
	From   PersonID  `json:"from"`
	Name   string    `json:"name"` // what the author's box calls them
	Body   string    `json:"body,omitempty"`
	Time   time.Time `json:"time"`
	// Removed means it was taken back. Nothing else is left.
	Removed bool `json:"removed,omitempty"`
	// Waiting means the author's box doesn't have it yet.
	Waiting bool `json:"waiting,omitempty"`
}

type reactionKey struct {
	from PersonID
	id   string
}

func (r Reaction) key() reactionKey { return reactionKey{r.From, r.ID} }

func (r Reaction) validate() error {
	if r.Post == "" || len(r.Post) > maxID || len(r.Name) > 4*maxName {
		return errors.New("bad reply")
	}
	if r.Removed || r.ID == likeID {
		return checkID(r.ID)
	}
	if r.ID == voteID && (len(r.Body) != 1 || r.Body < "0" || r.Body > "7") {
		return errors.New("bad vote")
	}
	return errors.Join(checkID(r.ID), checkText("reply", r.Body, maxPost))
}

// applyReaction keeps the newest word on each reply. The caller holds mu.
func (s *Service) applyReaction(r Reaction) {
	post := messageKey{r.Author, r.Post}
	if s.reactions[post] == nil {
		s.reactions[post] = map[reactionKey]Reaction{}
	}
	if r.Removed && !r.Waiting {
		delete(s.reactions[post], r.key())
		return
	}
	s.reactions[post][r.key()] = r
}

// Like likes a post, or takes the like back.
func (s *Service) Like(author PersonID, post string, on bool) error {
	return s.react(Reaction{Author: author, Post: post, ID: likeID, Removed: !on})
}

// Vote chooses in a poll. Voting again changes it.
func (s *Service) Vote(author PersonID, post string, choice int) error {
	return s.react(Reaction{Author: author, Post: post, ID: voteID, Body: strconv.Itoa(choice)})
}

// Reply answers a post.
func (s *Service) Reply(author PersonID, post, body string) error {
	return s.react(Reaction{Author: author, Post: post, ID: rand.Text(), Body: strings.TrimSpace(body)})
}

// Unreply deletes a reply: this person's own, or any under their own post.
func (s *Service) Unreply(author PersonID, post string, from PersonID, id string) error {
	if from != s.me && author != s.me {
		return errors.New("only whoever wrote the post or the reply can delete it")
	}
	s.mu.Lock()
	old, ok := s.reactions[messageKey{author, post}][reactionKey{from, id}]
	s.mu.Unlock()
	if !ok {
		return errors.New("that reply is already gone")
	}
	if author == s.me {
		s.mu.Lock()
		defer s.mu.Unlock()
		old.Removed, old.Body = true, ""
		return s.record(event{Reaction: &old})
	}
	return s.react(Reaction{Author: author, Post: post, ID: id, Removed: true})
}

func (s *Service) react(r Reaction) error {
	r.From, r.Name, r.Time = s.me, s.node.Owner().Name(), time.Now().UTC()
	r.Waiting = r.Author != s.me
	if err := r.validate(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if p, ok := s.posts[messageKey{r.Author, r.Post}]; !ok || p.Removed {
		return errors.New("that post is gone")
	}
	if err := s.room(r); err != nil {
		return err
	}
	return s.record(event{Reaction: &r})
}

// room checks that a post can take another reply. The caller holds mu.
func (s *Service) room(r Reaction) error {
	if n, err := strconv.Atoi(r.Body); r.ID == voteID && !r.Removed && (err != nil || n < 0 || n >= len(s.posts[messageKey{r.Author, r.Post}].Poll)) {
		return errors.New("that is not one of the choices")
	}
	all := s.reactions[messageKey{r.Author, r.Post}]
	if _, known := all[r.key()]; known || r.Removed || r.ID == likeID || r.ID == voteID {
		return nil
	}
	total, theirs := 0, 0
	for _, o := range all {
		if o.ID != likeID && o.ID != voteID {
			total++
			if o.From == r.From {
				theirs++
			}
		}
	}
	if total >= maxReplies || theirs >= maxEach {
		return errors.New("this post can't take more replies")
	}
	return nil
}

// Reactions lists everything under the posts in the feed, oldest first.
func (s *Service) Reactions() []Reaction {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []Reaction{}
	for post, all := range s.reactions {
		if p, ok := s.posts[post]; !ok || p.Removed {
			continue
		}
		for _, r := range all {
			if !r.Removed {
				out = append(out, r)
			}
		}
	}
	slices.SortFunc(out, func(a, b Reaction) int { return a.Time.Compare(b.Time) })
	return out
}

// feedDoor is what friends who may see this person's posts can ask for.
func (s *Service) feedDoor(w http.ResponseWriter, r *http.Request, from PersonID) {
	switch r.Method + " " + r.URL.Path {
	case "GET /feed":
		s.sendFeed(w, r, from)
	case "GET /reactions":
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(s.underMyPosts())
	case "POST /react":
		var in Reaction
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&in) != nil || s.hearReaction(from, in) != nil {
			http.Error(w, "not accepted", http.StatusBadRequest)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	default:
		http.NotFound(w, r)
	}
}

// thread is everything under one post. A post that is missing from an answer
// says nothing; one with an empty list has lost its replies.
type thread struct {
	Post string     `json:"post"`
	All  []Reaction `json:"all"`
}

func (s *Service) underMyPosts() []thread {
	out, room := []thread{}, reactionsPage
	for _, p := range s.Feed() {
		if p.Author != s.me {
			continue
		}
		t := thread{Post: p.ID, All: []Reaction{}}
		s.mu.Lock()
		for _, r := range s.reactions[messageKey{s.me, p.ID}] {
			t.All = append(t.All, r)
		}
		s.mu.Unlock()
		data, err := json.Marshal(t)
		if room -= len(data) + 1; err != nil || room < 0 || len(out) == feedPage {
			break
		}
		out = append(out, t)
	}
	return out
}

// hearReaction takes a friend's reply to one of this person's posts.
func (s *Service) hearReaction(from PersonID, r Reaction) error {
	friends, err := s.friends()
	if err != nil {
		return err
	}
	c, ok := friends[from]
	if !ok {
		return errors.New("not a friend")
	}
	// A friend only speaks for themself, and can't choose another name.
	r.Author, r.From, r.Name, r.Waiting = s.me, from, c.Name(), false
	if now := time.Now().UTC(); r.Time.After(now) || r.Time.IsZero() {
		r.Time = now
	}
	if r.ID == likeID || r.Removed {
		r.Body = ""
	}
	if err := r.validate(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if p, ok := s.posts[messageKey{s.me, r.Post}]; !ok || p.Removed {
		return errors.New("no such post")
	}
	old, known := s.reactions[messageKey{s.me, r.Post}][r.key()]
	changed := known && r.ID == voteID && r.Body != old.Body && !r.Time.Before(old.Time)
	if known && !r.Removed && !changed || !known && r.Removed {
		return nil // it came twice
	}
	if known {
		r.Time = old.Time
	}
	if err := s.room(r); err != nil {
		return err
	}
	return s.record(event{Reaction: &r})
}

// sendReactions hands over what waits for one friend's box, oldest first.
func (s *Service) sendReactions(ctx context.Context, id PersonID, c identity.Contact) error {
	s.mu.Lock()
	var queue []Reaction
	for post, all := range s.reactions {
		for _, r := range all {
			if post.from == id && r.Waiting {
				queue = append(queue, r)
			}
		}
	}
	s.mu.Unlock()
	slices.SortFunc(queue, func(a, b Reaction) int { return a.Time.Compare(b.Time) })
	for _, r := range queue {
		body, err := json.Marshal(r)
		if err != nil {
			return err
		}
		_, err = s.call(ctx, c, share.Feed, http.MethodPost, "/react", body)
		if errors.Is(err, errRefused) {
			r.Removed = true // the post is gone, or takes no more
		} else if err != nil {
			return err
		}
		s.mu.Lock()
		// Someone may have changed their mind meanwhile. That goes next time.
		if now, ok := s.reactions[messageKey{r.Author, r.Post}][r.key()]; ok && now.Time.Equal(r.Time) {
			r.Waiting = false
			err = s.record(event{Reaction: &r})
		}
		s.mu.Unlock()
		if err != nil && !errors.Is(err, errRefused) {
			return err
		}
	}
	return nil
}

// fetchReactions learns what is under one friend's posts.
func (s *Service) fetchReactions(ctx context.Context, id PersonID, c identity.Contact) error {
	body, err := s.call(ctx, c, share.Feed, http.MethodGet, "/reactions", nil)
	if errors.Is(err, errRefused) {
		return nil // an older YourBook without replies
	}
	if err != nil {
		return err
	}
	var threads []thread
	if err := json.Unmarshal(body, &threads); err != nil {
		return errors.New("friend's replies are unreadable")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, t := range threads[:min(len(threads), feedPage)] {
		post := messageKey{id, t.Post}
		if p, ok := s.posts[post]; !ok || p.Removed {
			continue
		}
		there := map[reactionKey]bool{}
		for _, r := range t.All[:min(len(t.All), maxReplies*2)] {
			r.Author, r.Post, r.Waiting = id, t.Post, false
			if r.Removed || r.From == "" || len(r.From) > maxID || r.validate() != nil {
				continue
			}
			there[r.key()] = true
			if _, known := s.reactions[post][r.key()]; known {
				continue
			}
			if err := s.record(event{Reaction: &r}); err != nil {
				return err
			}
		}
		for key, r := range s.reactions[post] {
			if there[key] || r.Waiting {
				continue
			}
			r.Removed, r.Body = true, ""
			if err := s.record(event{Reaction: &r}); err != nil {
				return err
			}
		}
	}
	return nil
}

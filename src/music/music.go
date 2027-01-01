// Package music keeps playlists, and lets friends listen to the ones a person
// shares. Friends stream from the owner's box; nothing is kept on theirs.
package music

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/bclml/yourbook/src/between"
	"github.com/bclml/yourbook/src/mesh"
	"github.com/bclml/yourbook/src/share"
	"github.com/bclml/yourbook/src/store"
)

const (
	maxLists  = 300
	maxTracks = 2000
)

// List is a playlist.
type List struct {
	ID      string    `json:"id"`
	Name    string    `json:"name"`
	Items   []string  `json:"items"` // in the owner's library
	Shared  bool      `json:"shared"`
	Changed time.Time `json:"changed"`
	Gone    bool      `json:"gone,omitempty"`
}

// Track is one piece of music as others see it.
type Track struct {
	ID     string `json:"id"`
	Title  string `json:"title"`
	Artist string `json:"artist,omitempty"`
	Album  string `json:"album,omitempty"`
}

// Library finds music in the owner's library. Open may be left unused.
type Library func(item string) (Track, func() (io.ReadSeekCloser, error), error)

// Service is a person's playlists.
type Service struct {
	node    *mesh.Node
	library Library
	log     *store.Log
	door    *between.Door

	mu    sync.Mutex
	lists map[string]List
}

// Open reads the playlists from path and lets friends in.
func Open(node *mesh.Node, path string, lock store.Lock, library Library) (*Service, error) {
	s := &Service{node: node, library: library, lists: map[string]List{}}
	var err error
	if s.log, err = store.Open(path, lock, func(raw json.RawMessage) error {
		var l List
		if err := json.Unmarshal(raw, &l); err != nil {
			return err
		}
		s.apply(l)
		return nil
	}); err != nil {
		return nil, err
	}
	return s, s.serve()
}

func (s *Service) apply(l List) {
	if l.Gone {
		delete(s.lists, l.ID)
	} else {
		s.lists[l.ID] = l
	}
}

func (s *Service) record(l List) error {
	if err := s.log.Append(l); err != nil {
		return err
	}
	s.apply(l)
	return nil
}

// Lists gives every playlist, by name.
func (s *Service) Lists() []List {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []List{}
	for _, l := range s.lists {
		out = append(out, l)
	}
	slices.SortFunc(out, func(a, b List) int { return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)) })
	return out
}

// Put makes or changes a playlist.
func (s *Service) Put(l List) (List, error) {
	l.Name = strings.TrimSpace(l.Name)
	if l.Name == "" || !utf8.ValidString(l.Name) || utf8.RuneCountInString(l.Name) > 100 || len(l.Items) > maxTracks {
		return l, errors.New("give the playlist a name, and at most 2000 pieces")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if l.ID == "" {
		if len(s.lists) >= maxLists {
			return l, errors.New("there is no room for more playlists")
		}
		l.ID = rand.Text()
	} else if _, ok := s.lists[l.ID]; !ok {
		return l, errors.New("that playlist is gone")
	}
	l.Gone, l.Changed = false, time.Now().UTC()
	return l, s.record(l)
}

// Drop deletes a playlist. The music stays.
func (s *Service) Drop(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.record(List{ID: id, Gone: true})
}

type nothing struct{}

// Offer is a playlist a friend shares.
type Offer struct {
	Owner  string  `json:"owner"`
	Person string  `json:"person"`
	ID     string  `json:"id"`
	Name   string  `json:"name"`
	Tracks []Track `json:"tracks"`
}

func (s *Service) serve() error {
	s.door = between.NewDoor(s.node, share.Music)
	between.On(s.door, "/lists", func(context.Context, between.Who, nothing) ([]Offer, error) {
		out, left := []Offer{}, maxTracks*2
		for _, l := range s.Lists() {
			if !l.Shared {
				continue
			}
			o := Offer{ID: l.ID, Name: l.Name, Tracks: []Track{}}
			for _, item := range l.Items {
				if t, _, err := s.library(item); err == nil && left > 0 {
					o.Tracks = append(o.Tracks, t)
					left--
				}
			}
			out = append(out, o)
		}
		return out, nil
	})
	between.File(s.door, "/play", func(_ between.Who, query func(string) string) (io.ReadSeekCloser, error) {
		s.mu.Lock()
		l := s.lists[query("list")]
		s.mu.Unlock()
		if !l.Shared || !slices.Contains(l.Items, query("item")) {
			return nil, errors.New("not shared")
		}
		_, open, err := s.library(query("item"))
		if err != nil {
			return nil, err
		}
		return open()
	})
	return s.door.Open()
}

// Friends asks for the playlists of friends whose boxes are on.
func (s *Service) Friends(ctx context.Context) []Offer {
	out := []Offer{}
	between.Everyone(ctx, s.node, share.Music, "/lists", nothing{}, func(who between.Who, all []Offer) {
		for _, o := range all[:min(len(all), maxLists)] {
			o.Owner, o.Person = who.ID, who.Contact.Name()
			out = append(out, o)
		}
	})
	slices.SortFunc(out, func(a, b Offer) int { return strings.Compare(a.Person+a.Name, b.Person+b.Name) })
	return out
}

// Play passes on a friend's music. Whatever arrives, the browser only treats it
// as sound.
func (s *Service) Play(w http.ResponseWriter, r *http.Request, owner, list, item string) error {
	c, err := between.Friend(s.node, owner)
	if err != nil {
		return err
	}
	kind := "audio/mpeg" // browsers look for themselves which kind of sound it is
	return between.Fetch(w, r, s.node, c, share.Music, "/play?"+url.Values{"list": {list}, "item": {item}}.Encode(), func(h http.Header) { h.Set("Content-Type", kind) })
}

// Close stops serving and closes the log.
func (s *Service) Close() error {
	err := s.door.Close()
	s.mu.Lock()
	defer s.mu.Unlock()
	return errors.Join(err, s.log.Close())
}

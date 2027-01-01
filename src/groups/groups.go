// Package groups gives people who share an interest, such as a game, a place
// with text channels and voice rooms.
//
// A group lives on the box of whoever made it. Members send what they write to
// that box, which passes it on to everyone else. So members don't have to be
// friends with each other, and never learn each other's address. In return,
// they trust the owner's box to say truthfully who wrote what, and the group
// is quiet while that box is off. Every member keeps a copy.
package groups

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/bclml/ownbook/src/mesh"
	"github.com/bclml/ownbook/src/store"
	"github.com/bclml/ownbook/src/talk"
)

const (
	maxName     = 60
	maxBody     = 4_000
	maxMembers  = 200
	maxChannels = 50
	maxID       = 64
	shownLines  = 200 // per channel, on the page
)

// Channel is one place to write, or one voice room.
type Channel struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Voice bool   `json:"voice,omitempty"`
}

// Member is someone in a group. The owner's box supplies the name, because
// members may not know each other.
type Member struct {
	ID   talk.PersonID `json:"id"`
	Name string        `json:"name"`
}

// Group is described by its owner's box, and only by that box.
type Group struct {
	ID       string        `json:"id"`
	Name     string        `json:"name"`
	Owner    talk.PersonID `json:"owner"`
	Members  []Member      `json:"members"` // with the owner
	Channels []Channel     `json:"channels"`
	Version  int           `json:"version"`
	// Gone means it was closed, or this person is no longer in it.
	Gone bool `json:"gone,omitempty"`
}

// Line is something written in a channel.
type Line struct {
	ID      string        `json:"id"`
	Group   string        `json:"group"`
	Channel string        `json:"channel"`
	Author  talk.PersonID `json:"author"`
	Body    string        `json:"body"`
	Sent    time.Time     `json:"sent"`
}

// parcel is something that still has to reach another box.
type parcel struct {
	ID   string          `json:"id"`
	To   talk.PersonID   `json:"to"`
	Path string          `json:"path"`
	Body json.RawMessage `json:"body"`
}

// event is one stored change. Exactly one field is set.
type event struct {
	Group *Group  `json:"group,omitempty"`
	Line  *Line   `json:"line,omitempty"`
	Send  *parcel `json:"send,omitempty"`
	Sent  string  `json:"sent,omitempty"`
}

// Service is every group one person is in.
type Service struct {
	node    *mesh.Node
	me      talk.PersonID
	name    string
	log     *store.Log
	server  *http.Server
	sending sync.Mutex
	wake    func()

	mu      sync.Mutex
	groups  map[string]Group
	lines   map[string][]Line // by group
	known   map[string]bool   // line IDs, with their author
	waiting []parcel          // oldest first
}

// Open loads the groups and starts serving friends. Wake is called when there
// is something to send.
func Open(node *mesh.Node, path string, lock store.Lock, wake func()) (*Service, error) {
	owner := node.Owner()
	fp, err := owner.Fingerprint()
	if err != nil {
		return nil, err
	}
	s := &Service{
		node: node, me: talk.PersonID(fp), name: owner.Name(), wake: wake,
		groups: map[string]Group{}, lines: map[string][]Line{}, known: map[string]bool{},
	}
	if s.log, err = store.Open(path, lock, func(raw json.RawMessage) error {
		var e event
		if err := json.Unmarshal(raw, &e); err != nil {
			return err
		}
		s.apply(e)
		return nil
	}); err != nil {
		return nil, err
	}
	if err := s.serve(); err != nil {
		return nil, errors.Join(err, s.log.Close())
	}
	return s, nil
}

// Close stops serving friends.
func (s *Service) Close() error { return errors.Join(s.server.Close(), s.log.Close()) }

func (s *Service) apply(e event) {
	switch {
	case e.Group != nil:
		s.groups[e.Group.ID] = *e.Group
	case e.Line != nil:
		s.lines[e.Line.Group] = append(s.lines[e.Line.Group], *e.Line)
		s.known[lineKey(*e.Line)] = true
	case e.Send != nil:
		s.waiting = append(s.waiting, *e.Send)
	case e.Sent != "":
		s.waiting = slices.DeleteFunc(s.waiting, func(p parcel) bool { return p.ID == e.Sent })
	}
}

// lineKey holds the author, so nobody can block another's line by using its ID.
func lineKey(l Line) string { return l.Group + "\x00" + string(l.Author) + "\x00" + l.ID }

// record saves events in order, then applies them. The caller holds mu.
func (s *Service) record(events ...event) error {
	for _, e := range events {
		if err := s.log.Append(e); err != nil {
			return fmt.Errorf("save: %w", err)
		}
		s.apply(e)
	}
	return nil
}

func send(to talk.PersonID, path string, v any) (event, error) {
	body, err := json.Marshal(v)
	return event{Send: &parcel{ID: rand.Text(), To: to, Path: path, Body: body}}, err
}

func checkName(what, s string) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" || !utf8.ValidString(s) || utf8.RuneCountInString(s) > maxName {
		return "", fmt.Errorf("%s needs a name of up to %d characters", what, maxName)
	}
	return s, nil
}

func (g Group) member(id talk.PersonID) bool {
	return slices.ContainsFunc(g.Members, func(m Member) bool { return m.ID == id })
}

func (g Group) channel(id string, voice bool) bool {
	return slices.ContainsFunc(g.Channels, func(c Channel) bool { return c.ID == id && c.Voice == voice })
}

// validate checks a group that came from another box.
func (g Group) validate() error {
	if _, err := checkName("the group", g.Name); err != nil {
		return err
	}
	if g.ID == "" || len(g.ID) > maxID || len(g.Members) > maxMembers || len(g.Channels) > maxChannels {
		return errors.New("bad group")
	}
	for _, m := range g.Members {
		if _, err := checkName("a member", m.Name); err != nil || m.ID == "" || len(m.ID) > maxID {
			return errors.New("bad member")
		}
	}
	for _, c := range g.Channels {
		if _, err := checkName("a channel", c.Name); err != nil || c.ID == "" || len(c.ID) > maxID {
			return errors.New("bad channel")
		}
	}
	return nil
}

func (l Line) validate() error {
	if l.ID == "" || len(l.ID) > maxID || strings.TrimSpace(l.Body) == "" || !utf8.ValidString(l.Body) || utf8.RuneCountInString(l.Body) > maxBody {
		return fmt.Errorf("a message needs 1 to %d characters", maxBody)
	}
	return nil
}

// Create starts a group on this box, with one text channel and one voice room.
func (s *Service) Create(name string) (Group, error) {
	name, err := checkName("the group", name)
	if err != nil {
		return Group{}, err
	}
	g := Group{
		ID: rand.Text(), Name: name, Owner: s.me, Version: 1, Members: []Member{{s.me, s.name}},
		Channels: []Channel{{ID: rand.Text(), Name: "general"}, {ID: rand.Text(), Name: "Voice", Voice: true}},
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return g, s.record(event{Group: &g})
}

// edit changes a group this person owns, and tells every member, including the
// ones who were just removed.
func (s *Service) edit(id string, change func(*Group) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	g, ok := s.groups[id]
	if !ok || g.Gone || g.Owner != s.me {
		return errors.New("only the person who made the group can change it")
	}
	before := g.Members
	g.Members, g.Channels = slices.Clone(g.Members), slices.Clone(g.Channels)
	if err := change(&g); err != nil {
		return err
	}
	g.Version++
	if err := g.validate(); err != nil {
		return err
	}
	events := []event{{Group: &g}}
	tell := map[talk.PersonID]bool{}
	for _, m := range append(slices.Clone(before), g.Members...) {
		if m.ID == s.me || tell[m.ID] {
			continue
		}
		tell[m.ID] = true
		shown := g
		if !g.member(m.ID) || g.Gone {
			shown = Group{ID: g.ID, Name: g.Name, Owner: g.Owner, Version: g.Version, Gone: true}
		}
		e, err := send(m.ID, "/group", shown)
		if err != nil {
			return err
		}
		events = append(events, e)
	}
	defer s.wake()
	return s.record(events...)
}

// Invite adds friends of the owner.
func (s *Service) Invite(id string, people []talk.PersonID) error {
	names := map[talk.PersonID]string{}
	for _, c := range s.node.Friends() {
		fp, err := c.Fingerprint()
		if err != nil {
			return err
		}
		names[talk.PersonID(fp)] = c.Name()
	}
	return s.edit(id, func(g *Group) error {
		for _, p := range people {
			name, ok := names[p]
			if !ok {
				return errors.New("you can only add your friends")
			}
			if !g.member(p) {
				g.Members = append(g.Members, Member{p, name})
			}
		}
		return nil
	})
}

// Expel removes someone.
func (s *Service) Expel(id string, who talk.PersonID) error {
	return s.edit(id, func(g *Group) error {
		if who == s.me {
			return errors.New("close the group instead")
		}
		g.Members = slices.DeleteFunc(g.Members, func(m Member) bool { return m.ID == who })
		return nil
	})
}

// AddChannel makes a text channel or a voice room.
func (s *Service) AddChannel(id, name string, voice bool) error {
	name, err := checkName("the channel", name)
	if err != nil {
		return err
	}
	return s.edit(id, func(g *Group) error {
		g.Channels = append(g.Channels, Channel{ID: rand.Text(), Name: name, Voice: voice})
		return nil
	})
}

// RemoveChannel takes a channel away. What was written stays on members' boxes.
func (s *Service) RemoveChannel(id, channel string) error {
	return s.edit(id, func(g *Group) error {
		g.Channels = slices.DeleteFunc(g.Channels, func(c Channel) bool { return c.ID == channel })
		return nil
	})
}

// Shut closes the group for everyone.
func (s *Service) Shut(id string) error {
	return s.edit(id, func(g *Group) error { g.Gone = true; return nil })
}

// Leave takes this person out of someone else's group.
func (s *Service) Leave(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	g, ok := s.groups[id]
	if !ok || g.Gone {
		return errors.New("you are not in that group")
	}
	if g.Owner == s.me {
		return errors.New("this is your group; close it instead")
	}
	g.Gone = true
	e, err := send(g.Owner, "/leave", map[string]string{"group": id})
	if err != nil {
		return err
	}
	defer s.wake()
	return s.record(event{Group: &g}, e)
}

// Say writes in a channel.
func (s *Service) Say(group, channel, body string) error {
	l := Line{ID: rand.Text(), Group: group, Channel: channel, Author: s.me, Body: body, Sent: time.Now().UTC()}
	if err := l.validate(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	g, ok := s.groups[group]
	if !ok || g.Gone || !g.channel(channel, false) {
		return errors.New("you can't write there")
	}
	defer s.wake()
	return s.pass(g, l)
}

// pass saves a line and sends it on: from the owner to everyone else, and from
// a member to the owner. The caller holds mu.
func (s *Service) pass(g Group, l Line) error {
	events := []event{{Line: &l}}
	to := []talk.PersonID{g.Owner}
	if g.Owner == s.me {
		to = nil
		for _, m := range g.Members {
			if m.ID != s.me && m.ID != l.Author {
				to = append(to, m.ID)
			}
		}
	}
	for _, p := range to {
		e, err := send(p, "/line", l)
		if err != nil {
			return err
		}
		events = append(events, e)
	}
	return s.record(events...)
}

// View is a group with its latest lines, for the page.
type View struct {
	Group
	Lines []Line `json:"lines"`
}

// Groups lists the groups this person is in, by name.
func (s *Service) Groups() []View {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []View{}
	for _, g := range slices.Collect(maps.Values(s.groups)) {
		if g.Gone {
			continue
		}
		count := map[string]int{}
		lines := []Line{}
		for _, l := range slices.Backward(s.lines[g.ID]) {
			if count[l.Channel]++; count[l.Channel] <= shownLines && g.channel(l.Channel, false) {
				lines = append(lines, l)
			}
		}
		slices.Reverse(lines)
		out = append(out, View{g, lines})
	}
	slices.SortFunc(out, func(a, b View) int {
		return strings.Compare(strings.ToLower(a.Name)+a.ID, strings.ToLower(b.Name)+b.ID)
	})
	return out
}

// Room reports whether someone may be in a voice room of a group on this box.
func (s *Service) Room(group, channel string, who talk.PersonID) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	g, ok := s.groups[group]
	return ok && !g.Gone && g.Owner == s.me && g.member(who) && g.channel(channel, true)
}

// Host is whose box a group lives on.
func (s *Service) Host(group string) (talk.PersonID, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	g, ok := s.groups[group]
	if !ok || g.Gone {
		return "", errors.New("you are not in that group")
	}
	return g.Owner, nil
}

// NameIn is what a group calls a member.
func (s *Service) NameIn(group string, who talk.PersonID) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, m := range s.groups[group].Members {
		if m.ID == who {
			return m.Name
		}
	}
	return ""
}

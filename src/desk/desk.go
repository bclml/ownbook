// Package desk keeps a person's documents: text, sheets, slides, lists, and
// records such as logbooks and bills.
//
// All kinds have the same shape: some facts about the whole, and rows that each
// have an ID of their own. That is what lets two people work on one document:
// their changes are put together row by row, in the page (see desk.js). Here,
// a save only goes through if it builds on the newest version.
//
// Everything is in one locked log, which goes along with the section's backup.
package desk

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/bclml/ownbook/src/mesh"
	"github.com/bclml/ownbook/src/store"
)

const (
	maxBody   = 600 << 10
	maxTitle  = 200
	maxPapers = 5000
	maxRows   = 20_000
	maxPeople = 50

	// Earlier versions are kept this far apart, and this many.
	between = 10 * time.Minute
	earlier = 20
)

// kinds are the documents the page knows how to show.
var kinds = []string{"text", "sheet", "slides", "list", "journal", "logbook", "warranties", "parts", "expenses", "contacts", "bill"}

// Paper is one document.
type Paper struct {
	ID      string          `json:"id"`
	Kind    string          `json:"kind"`
	Title   string          `json:"title"`
	Body    json.RawMessage `json:"body,omitempty"`
	Created time.Time       `json:"created"`
	Changed time.Time       `json:"changed"`
	Version int             `json:"version"`
	By      string          `json:"by,omitempty"` // who changed it last
	With    []string        `json:"with,omitempty"`
	Gone    bool            `json:"gone,omitempty"`
}

// body is what every kind has in common.
type body struct {
	Info map[string]any   `json:"info"`
	Rows []map[string]any `json:"rows"`
}

func (p Paper) validate() error {
	if p.ID == "" || len(p.ID) > 64 || !slices.Contains(kinds, p.Kind) {
		return errors.New("not a document")
	}
	if !utf8.ValidString(p.Title) || utf8.RuneCountInString(p.Title) > maxTitle || len(p.With) > maxPeople {
		return errors.New("the title is too long, or too many people are in it")
	}
	if len(p.Body) > maxBody {
		return errors.New("this document is too big; start a second one")
	}
	d := json.NewDecoder(bytes.NewReader(p.Body))
	d.DisallowUnknownFields()
	var b body
	if err := d.Decode(&b); err != nil || len(b.Rows) > maxRows {
		return errors.New("the document could not be read")
	}
	seen := make(map[string]bool, len(b.Rows))
	for _, r := range b.Rows {
		id, _ := r["id"].(string)
		if id == "" || len(id) > 40 || seen[id] {
			return errors.New("the document could not be read")
		}
		seen[id] = true
	}
	return nil
}

// without is a paper for lists, where the content isn't needed.
func (p Paper) without() Paper {
	p.Body = nil
	return p
}

type kept struct {
	now Paper
	old []Paper // oldest first
}

// put adds a version. It only depends on what the log holds, so that reading the
// log again gives the same.
func (k *kept) put(p Paper) {
	if k.now.Version > 0 && (len(k.old) == 0 || k.now.Changed.Sub(k.old[len(k.old)-1].Changed) >= between) {
		k.old = append(k.old, k.now)
		if len(k.old) > earlier {
			k.old = k.old[1:]
		}
	}
	k.now = p
}

// Service is a person's desk.
type Service struct {
	node   *mesh.Node
	me     string
	log    *store.Log
	server *http.Server

	mu     sync.Mutex
	papers map[string]*kept
}

// Open reads the desk from path, and lets friends in to what is shared.
func Open(node *mesh.Node, path string, lock store.Lock) (*Service, error) {
	me, err := node.Owner().Fingerprint()
	if err != nil {
		return nil, err
	}
	s := &Service{node: node, me: me, papers: map[string]*kept{}}
	read, live := 0, 0
	replay := func(raw json.RawMessage) error {
		var p Paper
		if err := json.Unmarshal(raw, &p); err != nil {
			return err
		}
		read += len(raw)
		s.apply(p)
		return nil
	}
	if s.log, err = store.Open(path, lock, replay); err != nil {
		return nil, err
	}
	for _, k := range s.papers {
		for _, p := range append(k.old, k.now) {
			live += len(p.Body) + 300
		}
	}
	// Every save adds a whole document, so the log is cleaned up now and then.
	if read > 2<<20 && read > 3*live {
		if err := s.tidy(path, lock); err != nil {
			return nil, errors.Join(err, s.log.Close())
		}
	}
	return s, s.serve()
}

func (s *Service) tidy(path string, lock store.Lock) error {
	if err := s.log.Close(); err != nil {
		return err
	}
	all := []any{}
	for _, k := range s.papers {
		for _, p := range append(slices.Clone(k.old), k.now) {
			all = append(all, p)
		}
	}
	if err := store.Rewrite(path, lock, all); err != nil {
		return err
	}
	var err error
	s.log, err = store.Open(path, lock, func(json.RawMessage) error { return nil })
	return err
}

func (s *Service) apply(p Paper) {
	if p.Gone {
		delete(s.papers, p.ID)
		return
	}
	if s.papers[p.ID] == nil {
		s.papers[p.ID] = &kept{}
	}
	s.papers[p.ID].put(p)
}

func (s *Service) record(p Paper) error {
	if err := s.log.Append(p); err != nil {
		return err
	}
	s.apply(p)
	return nil
}

var errGone = errors.New("that document is gone")

// List gives everything here, last changed first, without the content.
func (s *Service) List() []Paper {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []Paper{}
	for _, k := range s.papers {
		out = append(out, k.now.without())
	}
	newestFirst(out)
	return out
}

func newestFirst(all []Paper) {
	slices.SortFunc(all, func(a, b Paper) int { return b.Changed.Compare(a.Changed) })
}

// Get opens one.
func (s *Service) Get(id string) (Paper, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	k := s.papers[id]
	if k == nil {
		return Paper{}, errGone
	}
	return k.now, nil
}

// All gives every document of some kinds with its content, for reminders and
// searching.
func (s *Service) All(of ...string) []Paper {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []Paper{}
	for _, k := range s.papers {
		if len(of) == 0 || slices.Contains(of, k.now.Kind) {
			out = append(out, k.now)
		}
	}
	newestFirst(out)
	return out
}

// Save stores a change that was made to version p.Version, or a new document
// when p has no ID. If someone else was faster, newer is true and the result is
// what they made.
func (s *Service) Save(p Paper) (_ Paper, newer bool, err error) { return s.save(s.me, p) }

func (s *Service) save(by string, p Paper) (_ Paper, newer bool, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now().UTC()
	p.Title, p.By, p.Gone = strings.TrimSpace(p.Title), by, false
	if p.ID == "" {
		if len(s.papers) >= maxPapers {
			return Paper{}, false, errors.New("there is no room for more documents")
		}
		p.ID, p.Created, p.Version, p.With = rand.Text(), now, 0, nil
	} else {
		k := s.papers[p.ID]
		if k == nil {
			return Paper{}, false, errGone
		}
		if k.now.Version != p.Version {
			return k.now, true, nil
		}
		p.Kind, p.Created, p.With = k.now.Kind, k.now.Created, k.now.With
	}
	p.Changed = now
	p.Version++
	if err := p.validate(); err != nil {
		return Paper{}, false, err
	}
	return p, false, s.record(p)
}

// Share says who else can read and change a document.
func (s *Service) Share(id string, with []string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	k := s.papers[id]
	if k == nil {
		return errGone
	}
	friends := map[string]bool{}
	for _, c := range s.node.Friends() {
		if fp, err := c.Fingerprint(); err == nil {
			friends[fp] = true
		}
	}
	for _, w := range with {
		if !friends[w] {
			return fmt.Errorf("you can only share with friends")
		}
	}
	p := k.now
	p.With = slices.Compact(slices.Sorted(slices.Values(with)))
	if err := p.validate(); err != nil {
		return err
	}
	return s.record(p)
}

// Delete takes a document away, with its earlier versions.
func (s *Service) Delete(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.papers[id] == nil {
		return errGone
	}
	return s.record(Paper{ID: id, Gone: true})
}

// Earlier lists older versions, newest first, without the content.
func (s *Service) Earlier(id string) ([]Paper, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	k := s.papers[id]
	if k == nil {
		return nil, errGone
	}
	out := []Paper{}
	for _, p := range slices.Backward(k.old) {
		out = append(out, p.without())
	}
	return out, nil
}

// GoBack makes an older version the newest. What it replaces is kept too.
func (s *Service) GoBack(id string, version int) (Paper, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	k := s.papers[id]
	if k == nil {
		return Paper{}, errGone
	}
	n := slices.IndexFunc(k.old, func(p Paper) bool { return p.Version == version })
	if n < 0 {
		return Paper{}, errors.New("that version is no longer kept")
	}
	p := k.now
	p.Title, p.Body = k.old[n].Title, k.old[n].Body
	p.Changed, p.By = time.Now().UTC(), s.me
	p.Version++
	return p, s.record(p)
}

// Close stops serving and closes the log.
func (s *Service) Close() error {
	var err error
	if s.server != nil {
		err = s.server.Close()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return errors.Join(err, s.log.Close())
}

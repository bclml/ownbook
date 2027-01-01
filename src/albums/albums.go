// Package albums lets people who share a box keep photos, videos and documents
// together, and talk about them.
//
// Everyone's own section is locked with their password, so a shared album can't
// live in one of them. It has a folder and a key of its own. Each member keeps
// that key in their section, and only gets it from another member while both are
// signed in on this box. Whoever runs the box can't open it otherwise.
//
// What is added is a copy. So it stays when the person who added it changes
// their own library or moves to another box.
package albums

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/bclml/yourbook/src/backup"
	"github.com/bclml/yourbook/src/media"
	"github.com/bclml/yourbook/src/store"
)

const (
	logFile  = "album.log"
	maxName  = 60
	maxLine  = 4_000
	maxItems = 20_000
	shown    = 300 // lines
)

// Key opens one album. It is as secret as the album.
type Key struct {
	ID  string `json:"id"`
	Dir string `json:"dir"`
	Key []byte `json:"key"`
}

// Member is someone on this box.
type Member struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// Item is something in an album.
type Item struct {
	ID    string     `json:"id"`
	Name  string     `json:"name"`
	Kind  media.Kind `json:"kind"`
	Size  int64      `json:"size"`
	Date  time.Time  `json:"date"`
	By    string     `json:"by"`
	Added time.Time  `json:"added"`
	// ViewOnly is for what a young person added. Others can look, not keep it.
	ViewOnly bool        `json:"viewOnly,omitempty"`
	File     backup.File `json:"file"`
}

// Line is something a member wrote.
type Line struct {
	ID   string    `json:"id"`
	By   string    `json:"by"`
	Body string    `json:"body"`
	Sent time.Time `json:"sent"`
}

// event is one stored change. Exactly one field is set.
type event struct {
	Name  string  `json:"name,omitempty"`
	Join  *Member `json:"join,omitempty"`
	Leave string  `json:"leave,omitempty"`
	Item  *Item   `json:"item,omitempty"`
	Drop  string  `json:"drop,omitempty"`
	Line  *Line   `json:"line,omitempty"`
	Close bool    `json:"close,omitempty"`
}

// Album is one open album.
type Album struct {
	key   Key
	store *backup.Store
	log   *store.Log

	mu      sync.Mutex
	name    string
	members []Member // the first one can remove others and close it
	items   []Item
	lines   []Line
	closed  bool
}

// Shelf holds the albums that are open on this box, so that every member uses
// the same one.
type Shelf struct {
	mu   sync.Mutex
	open map[string]*Album
}

func checkName(s string) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" || !utf8.ValidString(s) || utf8.RuneCountInString(s) > maxName {
		return "", fmt.Errorf("an album needs a name of up to %d characters", maxName)
	}
	return s, nil
}

// Create makes an album in a new folder inside dir.
func (s *Shelf) Create(dir, name string, by Member) (Key, error) {
	name, err := checkName(name)
	if err != nil {
		return Key{}, err
	}
	k := Key{ID: rand.Text(), Key: make([]byte, 32)}
	rand.Read(k.Key)
	k.Dir = filepath.Join(dir, "yourbook-album-"+strings.ToLower(k.ID[:10]))
	if _, err := backup.Create(k.Dir, k.Key); err != nil {
		return Key{}, err
	}
	a, err := s.Open(k)
	if err != nil {
		return Key{}, err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return k, errors.Join(a.record(event{Name: name}), a.record(event{Join: &by}))
}

// Open opens an album, or returns the one that is open already.
func (s *Shelf) Open(k Key) (*Album, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if a := s.open[k.ID]; a != nil {
		if !bytes.Equal(a.key.Key, k.Key) {
			return nil, errors.New("that is another album")
		}
		return a, nil
	}
	a := &Album{key: k}
	var err error
	if a.store, err = backup.Open(k.Dir, k.Key); err != nil {
		return nil, fmt.Errorf("the drive with this album can't be opened: %w", err)
	}
	if a.log, err = store.Open(filepath.Join(k.Dir, logFile), store.Lock{Key: k.Key}, func(raw json.RawMessage) error {
		var e event
		if err := json.Unmarshal(raw, &e); err != nil {
			return err
		}
		a.apply(e)
		return nil
	}); err != nil {
		return nil, err
	}
	if s.open == nil {
		s.open = map[string]*Album{}
	}
	s.open[k.ID] = a
	return a, nil
}

// Close closes every album.
func (s *Shelf) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	var errs []error
	for _, a := range s.open {
		errs = append(errs, a.log.Close())
	}
	s.open = nil
	return errors.Join(errs...)
}

func (a *Album) apply(e event) {
	switch {
	case e.Name != "":
		a.name = e.Name
	case e.Join != nil:
		if !a.has(e.Join.ID) {
			a.members = append(a.members, *e.Join)
		}
	case e.Leave != "":
		a.members = slices.DeleteFunc(a.members, func(m Member) bool { return m.ID == e.Leave })
	case e.Item != nil:
		a.items = append(a.items, *e.Item)
	case e.Drop != "":
		a.items = slices.DeleteFunc(a.items, func(i Item) bool { return i.ID == e.Drop })
	case e.Line != nil:
		a.lines = append(a.lines, *e.Line)
	case e.Close:
		a.closed = true
	}
}

// record saves a change, then applies it. The caller holds mu.
func (a *Album) record(e event) error {
	if err := a.log.Append(e); err != nil {
		return fmt.Errorf("save: %w", err)
	}
	a.apply(e)
	return nil
}

func (a *Album) has(id string) bool {
	return slices.ContainsFunc(a.members, func(m Member) bool { return m.ID == id })
}

// Having a key is not enough, as someone who was taken out still knows it.
var errOut = errors.New("you are not in this album")

// edit makes a change for a member.
func (a *Album) edit(by string, do func() (event, error)) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed || !a.has(by) {
		return errOut
	}
	e, err := do()
	if err != nil {
		return err
	}
	return a.record(e)
}

// View is an album as a member sees it.
type View struct {
	ID      string   `json:"id"`
	Name    string   `json:"name"`
	Members []Member `json:"members"`
	Items   []Item   `json:"items"` // newest first
	Lines   []Line   `json:"lines"`
	Own     bool     `json:"own"` // can remove others and close it
}

// See shows the album to a member.
func (a *Album) See(by string) (View, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed || !a.has(by) {
		return View{}, errOut
	}
	v := View{
		ID: a.key.ID, Name: a.name, Members: slices.Clone(a.members), Items: slices.Clone(a.items),
		Lines: append([]Line{}, a.lines[max(0, len(a.lines)-shown):]...), Own: a.members[0].ID == by,
	}
	for i := range v.Items {
		v.Items[i].File = backup.File{} // the page doesn't need it
	}
	slices.SortStableFunc(v.Items, func(x, y Item) int { return y.Date.Compare(x.Date) })
	return v, nil
}

// Join lets someone in. Whoever does it must hand them the key as well.
func (a *Album) Join(by string, m Member) error {
	return a.edit(by, func() (event, error) { return event{Join: &m}, nil })
}

// Leave takes someone out: themselves, or anyone if the album is by's own.
func (a *Album) Leave(by, who string) error {
	return a.edit(by, func() (event, error) {
		if by != who && a.members[0].ID != by {
			return event{}, errors.New("only whoever made the album can take others out")
		}
		return event{Leave: who}, nil
	})
}

// Shut closes the album for everyone. Its folder stays where it is.
func (a *Album) Shut(by string) error {
	return a.edit(by, func() (event, error) {
		if a.members[0].ID != by {
			return event{}, errors.New("only whoever made the album can close it")
		}
		return event{Close: true}, nil
	})
}

// Say writes something under the album.
func (a *Album) Say(by, body string) error {
	if strings.TrimSpace(body) == "" || !utf8.ValidString(body) || utf8.RuneCountInString(body) > maxLine {
		return fmt.Errorf("a message needs 1 to %d characters", maxLine)
	}
	return a.edit(by, func() (event, error) {
		return event{Line: &Line{ID: rand.Text(), By: by, Body: body, Sent: time.Now().UTC()}}, nil
	})
}

// Add copies something into the album.
func (a *Album) Add(ctx context.Context, i Item, in io.Reader) error {
	a.mu.Lock()
	ok, full := !a.closed && a.has(i.By), len(a.items) >= maxItems
	a.mu.Unlock()
	if !ok {
		return errOut
	}
	if full {
		return errors.New("this album is full")
	}
	i.ID, i.Added = rand.Text(), time.Now().UTC()
	// The size is counted, as a copy for others can be smaller than the original.
	i.File = backup.File{Path: path.Base(strings.ReplaceAll(i.Name, `\`, "/")), Size: -1, Modified: i.Date}
	if _, err := backup.Fill(ctx, &i.File, in, a.store); err != nil {
		return err
	}
	i.Size = i.File.Size
	return a.edit(i.By, func() (event, error) { return event{Item: &i}, nil })
}

// Drop takes something out of the album.
func (a *Album) Drop(by, id string) error {
	return a.edit(by, func() (event, error) {
		n := slices.IndexFunc(a.items, func(i Item) bool { return i.ID == id })
		if n < 0 {
			return event{}, errors.New("that is already gone")
		}
		if a.items[n].By != by && a.members[0].ID != by {
			return event{}, errors.New("only whoever added this, or made the album, can take it out")
		}
		return event{Drop: id}, nil
	})
}

// Items lists everything, with what is needed to read it.
func (a *Album) Items(by string) (string, []Item, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed || !a.has(by) {
		return "", nil, errOut
	}
	return a.name, slices.Clone(a.items), nil
}

// Read opens one item.
func (a *Album) Read(by, id string) (Item, io.ReadSeeker, error) {
	_, items, err := a.Items(by)
	if err != nil {
		return Item{}, nil, err
	}
	n := slices.IndexFunc(items, func(i Item) bool { return i.ID == id })
	if n < 0 {
		return Item{}, nil, errors.New("that is no longer in the album")
	}
	return items[n], a.store.Open(items[n].File), nil
}

// Small is a small version of a photo.
func (a *Album) Small(by, id string) ([]byte, error) {
	i, in, err := a.Read(by, id)
	if err != nil {
		return nil, err
	}
	if i.Kind != media.Photo {
		return nil, media.ErrCannotDraw
	}
	return a.store.Cached("small/"+id, func() ([]byte, error) { return media.Small(in) })
}

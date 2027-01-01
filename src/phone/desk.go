package phone

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/bclml/yourbook/src/store"
)

// firstExtension leaves room under it, as emergency numbers such as 110 and 112
// must never be someone's extension.
const firstExtension = 201

// Person is someone on the box who can be reached through its switchboard.
type Person struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Extension string `json:"extension"`
	Young     bool   `json:"young,omitempty"` // callers from outside don't get to them by themselves
	Here      bool   `json:"here"`            // their section is open, so their YourBook can ring
}

// Desk is the switchboard of a box: everyone's extension, and the way from one
// line to another. Nothing of a call goes through it, it only knows who is who.
type Desk struct {
	path string

	// People lists who lives on the box: their ID and name.
	People func() []Person
	// Speak turns text into 16-bit samples, 8000 a second.
	Speak func(ctx context.Context, text string) ([]byte, error)
	// Think answers a question in JSON, if a language model is connected.
	Think func(ctx context.Context, rules, question string) (string, error)

	mu    sync.Mutex
	hear  func(ctx context.Context, samples []byte) (string, error)
	can   func() bool
	ext   map[string]string // extension by person
	lines map[string]*Service
}

// NewDesk reads everyone's extensions.
func NewDesk(path string) (*Desk, error) {
	d := &Desk{path: path, ext: map[string]string{}, lines: map[string]*Service{}}
	data, err := os.ReadFile(path)
	if err == nil {
		err = json.Unmarshal(data, &d.ext)
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	return d, nil
}

// Teach lets the desk understand speech, with what the box uses for that.
func (d *Desk) Teach(hear func(ctx context.Context, samples []byte) (string, error), can func() bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.hear, d.can = hear, can
}

func (d *Desk) canWrite() bool {
	if d == nil {
		return false
	}
	d.mu.Lock()
	can := d.can
	d.mu.Unlock()
	return can != nil && can()
}

func (d *Desk) write(ctx context.Context, samples []byte) (string, error) {
	d.mu.Lock()
	hear := d.hear
	d.mu.Unlock()
	if hear == nil {
		return "", errors.New("this box can't understand speech yet")
	}
	return hear(ctx, samples)
}

// adults are those whom a caller from outside can ask for.
func adults(people []Person) []Person {
	return slices.DeleteFunc(slices.Clone(people), func(p Person) bool { return p.Young })
}

// All lists everyone, and gives an extension to whoever is new.
func (d *Desk) All() []Person {
	if d == nil || d.People == nil {
		return nil
	}
	people := d.People()
	d.mu.Lock()
	defer d.mu.Unlock()
	fresh := false
	for i := range people {
		p := &people[i]
		if d.ext[p.ID] == "" {
			d.ext[p.ID], fresh = d.free(), true
		}
		p.Extension, p.Here = d.ext[p.ID], d.lines[p.ID] != nil
	}
	if fresh {
		if data, err := json.Marshal(d.ext); err == nil {
			_ = store.Replace(d.path, data) // the same numbers come out the next time
		}
	}
	slices.SortStableFunc(people, func(a, b Person) int {
		x, _ := strconv.Atoi(a.Extension)
		y, _ := strconv.Atoi(b.Extension)
		return x - y
	})
	return people
}

func (d *Desk) free() string {
	for n := firstExtension; ; n++ {
		s, taken := strconv.Itoa(n), false
		for _, e := range d.ext {
			taken = taken || e == s
		}
		if !taken {
			return s
		}
	}
}

// at finds someone by their ID or extension.
func (d *Desk) at(who string) (Person, *Service) {
	for _, p := range d.All() {
		if p.ID == who || p.Extension == who {
			d.mu.Lock()
			defer d.mu.Unlock()
			return p, d.lines[p.ID]
		}
	}
	return Person{}, nil
}

// Join connects a person's line to the switchboard.
func (d *Desk) Join(id string, s *Service) {
	if d == nil {
		return
	}
	d.mu.Lock()
	d.lines[id] = s
	d.mu.Unlock()
	s.mu.Lock()
	s.desk, s.me = d, id
	s.mu.Unlock()
}

func (d *Desk) leave(id string, s *Service) {
	if d == nil {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.lines[id] == s {
		delete(d.lines, id)
	}
}

// Key is what one key of the menu does.
type Key struct {
	Key string   `json:"key"`
	Do  string   `json:"do"`           // "ring", "message" or "say"
	To  []string `json:"to,omitempty"` // who rings, all at the same time
	Say string   `json:"say"`          // such as "the office", or what is said
}

// Menu is what callers from outside get, before anyone rings.
type Menu struct {
	// Way is "" for ringing at once, "menu" for "press 1 for", and "assistant"
	// for one that asks who is calling and what about.
	Way   string `json:"way"`
	Hello string `json:"hello"` // what is said first
	Keys  []Key  `json:"keys"`
	// Hours are when people can be rung. Outside them callers leave a message.
	Hours bool   `json:"hours"`
	From  int    `json:"from"` // minutes after midnight, where the box is
	Until int    `json:"until"`
	Days  []int  `json:"days"`             // 0 is Sunday
	Away  string `json:"closed,omitempty"` // what is said then
}

func (m Menu) open(now time.Time) bool {
	if !m.Hours {
		return true
	}
	at, day := now.Hour()*60+now.Minute(), int(now.Weekday())
	if m.From <= m.Until {
		return slices.Contains(m.Days, day) && at >= m.From && at < m.Until
	}
	// Over midnight: the early morning still belongs to the day before.
	return slices.Contains(m.Days, day) && at >= m.From || slices.Contains(m.Days, (day+6)%7) && at < m.Until
}

func (m *Menu) check(d *Desk) error {
	if !slices.Contains([]string{"", "menu", "assistant"}, m.Way) {
		return errors.New("choose what callers get")
	}
	m.Hello, m.Away = clip(m.Hello, 400), clip(m.Away, 400)
	if m.From < 0 || m.From > 1439 || m.Until < 0 || m.Until > 1440 || len(m.Days) > 7 || m.Hours && len(m.Days) == 0 {
		return errors.New("choose the days and hours")
	}
	used := ""
	for i := range m.Keys {
		k := &m.Keys[i]
		if len(k.Key) != 1 || k.Key[0] < '0' || k.Key[0] > '9' || slices.Contains([]byte(used), k.Key[0]) {
			return errors.New("every line of the menu needs its own key, from 0 to 9")
		}
		used += k.Key
		if k.Say = clip(k.Say, 200); k.Say == "" && k.Do != "message" {
			return errors.New("write what is said for key " + k.Key)
		}
		switch k.Do {
		case "ring":
			k.To = slices.DeleteFunc(k.To, func(id string) bool { p, _ := d.at(id); return p.ID == "" })
			if len(k.To) == 0 {
				return errors.New("choose who rings for key " + k.Key)
			}
		case "message", "say":
			k.To = nil
		default:
			return errors.New("choose what key " + k.Key + " does")
		}
	}
	return nil
}

// Menu gives what callers get, with a good start for who never set it.
func (s *Service) Menu() Menu {
	s.mu.Lock()
	m, d := s.state.Menu, s.desk
	s.mu.Unlock()
	if m.Keys == nil {
		m.Keys = []Key{}
		for i, p := range adults(d.All()) {
			if i < 8 {
				m.Keys = append(m.Keys, Key{Key: strconv.Itoa(i + 1), Do: "ring", To: []string{p.ID}, Say: p.Name})
			}
		}
		m.Keys = append(m.Keys, Key{Key: "0", Do: "message"})
		m.From, m.Until, m.Days = 9*60, 17*60, []int{1, 2, 3, 4, 5}
	}
	return m
}

// SetMenu changes what callers get.
func (s *Service) SetMenu(m Menu) error {
	s.mu.Lock()
	d := s.desk
	s.mu.Unlock()
	if d == nil {
		return errors.New("this box has no switchboard")
	}
	if err := m.check(d); err != nil {
		return err
	}
	if m.Way != "" {
		// It is better to hear of a missing voice now than from a caller.
		if _, err := d.speak(s.ctx, "Hello."); err != nil {
			return err
		}
	}
	if m.Way == "assistant" && !d.canWrite() {
		return errors.New("the assistant has to understand speech first. Open Hardware for what it needs")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.state.Menu = m
	return s.save()
}

func (d *Desk) speak(ctx context.Context, text string) ([]byte, error) {
	if d == nil || d.Speak == nil {
		return nil, errors.New("this box has no voice")
	}
	return d.Speak(ctx, text)
}

// Extensions is everyone on the box, for the page.
func (s *Service) Extensions() []Person {
	s.mu.Lock()
	d := s.desk
	s.mu.Unlock()
	return append([]Person{}, d.All()...)
}

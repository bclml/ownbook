// Package sponsor holds the few cards that pay for YourBook's own costs.
//
// The project publishes one small signed list, and every box downloads the same
// one, once a day. So nobody learns who sees which card, and nothing about a
// person is ever sent anywhere. Cards are only words and a link: a picture
// would have to be fetched from somewhere, and would tell who looked.
//
// They show only between posts and between creators' videos. Never in
// messages, albums, documents, search, the shop or Hardware, and never to
// young people.
package sponsor

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/bclml/yourbook/src/store"
	"github.com/bclml/yourbook/src/update"
)

const (
	// Name is the list's file, and Label what its signature is for.
	Name  = "yourbook-sponsors.json"
	Label = "ownbook sponsors\x00"
	every = 24 * time.Hour
	most  = 100
)

// Card is one sponsor.
type Card struct {
	Who       string    `json:"who"`
	Text      string    `json:"text"`
	Link      string    `json:"link"`
	Until     time.Time `json:"until,omitzero"`
	Affiliate bool      `json:"affiliate"` // the project earns when someone buys
}

// List is what the project signs.
type List struct {
	Date  time.Time `json:"date"`
	Cards []Card    `json:"cards"`
}

// Check explains what is wrong with a list.
func (l List) Check() error {
	if len(l.Cards) > most {
		return errors.New("that is too many cards")
	}
	for _, c := range l.Cards {
		if c.Who == "" || c.Text == "" || utf8.RuneCountInString(c.Who) > 60 || utf8.RuneCountInString(c.Text) > 200 || !strings.HasPrefix(c.Link, "https://") || len(c.Link) > 500 {
			return errors.New("each card needs a name, up to 200 letters of text, and an https link")
		}
	}
	return nil
}

// Board keeps the list up to date.
type Board struct {
	file string
	mu   sync.Mutex
	list List
}

// New reads the last list from dir.
func New(dir string) *Board {
	b := &Board{file: filepath.Join(dir, "sponsors.json")}
	if data, err := os.ReadFile(b.file); err == nil {
		_ = b.take(data) // without one, there simply are no cards
	}
	return b
}

func (b *Board) take(data []byte) error {
	var l List
	if err := update.Signed(Label, data, &l); err != nil {
		return err
	}
	if err := l.Check(); err != nil {
		return err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if l.Date.Before(b.list.Date) {
		return errors.New("that list is older")
	}
	b.list = l
	return nil
}

// Run asks for the list once a day, until ctx ends.
func (b *Board) Run(ctx context.Context) {
	for wait := time.Minute; ; wait = every {
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		data, err := update.Small(ctx, Name)
		if err == nil && b.take(data) == nil {
			_ = store.Replace(b.file, data) // it is asked again tomorrow
		}
	}
}

// Cards gives those that still run.
func (b *Board) Cards() []Card {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := []Card{}
	for _, c := range b.list.Cards {
		if c.Until.IsZero() || time.Now().Before(c.Until) {
			out = append(out, c)
		}
	}
	return out
}

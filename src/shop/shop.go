// Package shop lets friends buy from each other. YourBook takes nothing, and
// never touches the money: the buyer pays the seller directly, in the way the
// seller asks for, and the seller says when it arrived.
//
// Every order lives on both boxes. The seller's box has the last word on how far
// it is, and the buyer's box asks for news.
package shop

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/bclml/yourbook/src/between"
	"github.com/bclml/yourbook/src/mesh"
	"github.com/bclml/yourbook/src/store"
)

const (
	maxListings = 1000
	maxPhotos   = 8
	maxText     = 5000
	maxOpen     = 20 // orders one friend can have waiting
	maxPrice    = 100_000_000
	// An order nobody answers lets go of what it holds after this long.
	holds = 3 * 24 * time.Hour
)

// Listing is one thing for sale.
type Listing struct {
	ID       string    `json:"id"`
	Title    string    `json:"title"`
	Text     string    `json:"text"`
	Cents    int64     `json:"cents"`
	Currency string    `json:"currency"`
	Left     int       `json:"left"`            // how many; -1 for as many as people want
	Items    []string  `json:"items,omitempty"` // photos in the seller's library
	File     string    `json:"file,omitempty"`  // what a buyer downloads, in the seller's library
	FileName string    `json:"fileName,omitempty"`
	Hidden   bool      `json:"hidden,omitempty"`
	Gone     bool      `json:"gone,omitempty"`
	Changed  time.Time `json:"changed"`
}

// Front is what the seller says about the whole shop.
type Front struct {
	Open    bool   `json:"open"`
	About   string `json:"about"`
	Pay     string `json:"pay"`     // how to pay, in the seller's words
	PayLink string `json:"payLink"` // a page to pay on
	Pickup  string `json:"pickup"`  // how things get to the buyer
}

// State is how far an order is.
type State string

const (
	Asked     State = "asked"
	Accepted  State = "accepted" // now the buyer pays
	Paid      State = "paid"     // the seller has the money
	Ready     State = "ready"    // sent, or ready to pick up
	Done      State = "done"
	Cancelled State = "cancelled"
)

// next says what a seller can do from each state.
var next = map[State][]State{
	Asked: {Accepted, Cancelled}, Accepted: {Paid, Cancelled}, Paid: {Ready, Done, Cancelled}, Ready: {Done, Cancelled},
}

// Order is one sale, as both sides know it.
type Order struct {
	ID       string    `json:"id"`
	Buyer    string    `json:"buyer"`
	Seller   string    `json:"seller"`
	Listing  string    `json:"listing"`
	Title    string    `json:"title"`
	Count    int       `json:"count"`
	Cents    int64     `json:"cents"` // for all of them
	Currency string    `json:"currency"`
	Note     string    `json:"note,omitempty"`  // from the buyer
	Words    string    `json:"words,omitempty"` // from the seller
	State    State     `json:"state"`
	Made     time.Time `json:"made"`
	Changed  time.Time `json:"changed"`
	File     string    `json:"file,omitempty"` // in the seller's library
	FileName string    `json:"fileName,omitempty"`
	Stamp    *Stamp    `json:"stamp,omitempty"`
}

// Stamp is a buyer's word about a finished sale. The buyer signs it, so a seller
// can hide one but not invent or change one.
type Stamp struct {
	Good   bool      `json:"good"`
	Words  string    `json:"words"`
	Order  string    `json:"order"`
	Seller string    `json:"seller"`
	Time   time.Time `json:"time"`
	By     string    `json:"by"` // the buyer's public identity
	Sign   []byte    `json:"sign"`
}

const stampLabel = "shop stamp"

func (s Stamp) signed() []byte {
	s.Sign = nil
	data, _ := json.Marshal(s)
	return data
}

// event is one stored change. Exactly one field is set.
type event struct {
	Front   *Front   `json:"front,omitempty"`
	Listing *Listing `json:"listing,omitempty"`
	Order   *Order   `json:"order,omitempty"`
}

// Options connects a shop to the rest of the box.
type Options struct {
	Node *mesh.Node
	// Photo opens a photo as friends may see it, and File opens a file as it is.
	Photo, File func(item string) (io.ReadSeekCloser, error)
	Sign        func(label string, data []byte) []byte
	// Young people neither sell nor buy here.
	Young func() bool
}

// Service is a person's shop, and what they bought.
type Service struct {
	opts Options
	me   string
	log  *store.Log
	door *between.Door

	mu       sync.Mutex
	front    Front
	listings map[string]Listing
	orders   map[string]Order // by ID, both sold and bought
}

// Open reads the shop from path and opens its door to friends.
func Open(path string, lock store.Lock, opts Options) (*Service, error) {
	me, err := opts.Node.Owner().Fingerprint()
	if err != nil {
		return nil, err
	}
	s := &Service{opts: opts, me: me, listings: map[string]Listing{}, orders: map[string]Order{}}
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
	return s, s.serve()
}

func (s *Service) apply(e event) {
	switch {
	case e.Front != nil:
		s.front = *e.Front
	case e.Listing != nil && e.Listing.Gone:
		delete(s.listings, e.Listing.ID)
	case e.Listing != nil:
		s.listings[e.Listing.ID] = *e.Listing
	case e.Order != nil:
		s.orders[e.Order.ID] = *e.Order
	}
}

func (s *Service) record(e event) error {
	if err := s.log.Append(e); err != nil {
		return err
	}
	s.apply(e)
	return nil
}

var (
	errYoung = errors.New("a young person's account can't buy or sell")
	errGone  = errors.New("that is no longer for sale")
	currency = regexp.MustCompile(`^[A-Z]{3}$`)
)

func short(what, text string, most int) error {
	if !utf8.ValidString(text) || utf8.RuneCountInString(text) > most {
		return errors.New(what + " is too long")
	}
	return nil
}

// Mine is everything the seller sees.
type Mine struct {
	Front    Front     `json:"front"`
	Listings []Listing `json:"listings"`
	Sold     []Order   `json:"sold"`
	Bought   []Order   `json:"bought"`
}

// Look gives the whole shop to its owner.
func (s *Service) Look() Mine {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := Mine{Front: s.front, Listings: []Listing{}, Sold: []Order{}, Bought: []Order{}}
	for _, l := range s.listings {
		out.Listings = append(out.Listings, l)
	}
	for _, o := range s.orders {
		if o.Seller == s.me {
			out.Sold = append(out.Sold, o)
		} else {
			out.Bought = append(out.Bought, o)
		}
	}
	slices.SortFunc(out.Listings, func(a, b Listing) int { return b.Changed.Compare(a.Changed) })
	newest := func(a, b Order) int { return b.Made.Compare(a.Made) }
	slices.SortFunc(out.Sold, newest)
	slices.SortFunc(out.Bought, newest)
	return out
}

// SetFront opens or closes the shop and says how to pay.
func (s *Service) SetFront(f Front) error {
	if f.Open && s.opts.Young() {
		return errYoung
	}
	f.PayLink = strings.TrimSpace(f.PayLink)
	if f.PayLink != "" {
		if u, err := url.Parse(f.PayLink); err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil {
			return errors.New("the payment page must be a full address that starts with https://")
		}
	}
	if err := errors.Join(short("the text", f.About, maxText), short("how to pay", f.Pay, maxText), short("how it gets there", f.Pickup, maxText), short("the address", f.PayLink, 500)); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.record(event{Front: &f})
}

// Put adds or changes something for sale.
func (s *Service) Put(l Listing) (Listing, error) {
	if s.opts.Young() {
		return l, errYoung
	}
	l.Title, l.Gone, l.Changed = strings.TrimSpace(l.Title), false, time.Now().UTC()
	switch {
	case l.Title == "":
		return l, errors.New("give it a name")
	case l.Cents < 0 || l.Cents > maxPrice || !currency.MatchString(l.Currency):
		return l, errors.New("check the price, and write the currency as three letters such as CAD")
	case l.Left < -1 || l.Left > 1_000_000 || len(l.Items) > maxPhotos:
		return l, errors.New("check how many there are, and use at most 8 photos")
	}
	if err := errors.Join(short("the name", l.Title, 200), short("the text", l.Text, maxText), short("the file name", l.FileName, 200)); err != nil {
		return l, err
	}
	for _, item := range l.Items {
		in, err := s.opts.Photo(item)
		if err != nil {
			return l, err
		}
		in.Close()
	}
	if l.File != "" {
		in, err := s.opts.File(l.File)
		if err != nil {
			return l, err
		}
		in.Close()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if l.ID == "" {
		if len(s.listings) >= maxListings {
			return l, errors.New("the shop is full")
		}
		l.ID = rand.Text()
	} else if _, ok := s.listings[l.ID]; !ok {
		return l, errGone
	}
	return l, s.record(event{Listing: &l})
}

// Drop takes something out of the shop. Orders for it stay.
func (s *Service) Drop(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.listings[id]; !ok {
		return errGone
	}
	return s.record(event{Listing: &Listing{ID: id, Gone: true}})
}

// held counts how many of something are promised to others. The caller holds mu.
func (s *Service) held(listing string) (n int) {
	for _, o := range s.orders {
		if o.Seller == s.me && o.Listing == listing && (o.State == Accepted || o.State == Asked && time.Since(o.Made) < holds) {
			n += o.Count
		}
	}
	return n
}

// Move brings an order further, as the seller.
func (s *Service) Move(id string, to State, words string) error {
	if err := short("the message", words, maxText); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	o, ok := s.orders[id]
	if !ok || o.Seller != s.me || !slices.Contains(next[o.State], to) {
		return errors.New("that can't be done with this order")
	}
	l, listed := s.listings[o.Listing]
	stock := listed && l.Left >= 0
	switch {
	case stock && to == Accepted && l.Left < s.held(l.ID)-heldBy(o)+o.Count:
		return errors.New("there are not enough left")
	case stock && to == Paid:
		l.Left = max(0, l.Left-o.Count)
	case stock && to == Cancelled && (o.State == Paid || o.State == Ready):
		l.Left += o.Count
	default:
		stock = false
	}
	o.State, o.Changed = to, time.Now().UTC()
	if words = strings.TrimSpace(words); words != "" {
		o.Words = words
	}
	if err := s.record(event{Order: &o}); err != nil || !stock {
		return err
	}
	return s.record(event{Listing: &l})
}

// heldBy is how much of the stock one order already holds.
func heldBy(o Order) int {
	if o.State == Accepted || o.State == Asked && time.Since(o.Made) < holds {
		return o.Count
	}
	return 0
}

// Close stops serving and closes the log.
func (s *Service) Close() error {
	err := s.door.Close()
	s.mu.Lock()
	defer s.mu.Unlock()
	return errors.Join(err, s.log.Close())
}

// Waiting counts orders the seller has to answer.
func (s *Service) Waiting() (n int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, o := range s.orders {
		if o.Seller == s.me && o.State == Asked {
			n++
		}
	}
	return n
}

package shop

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/bclml/yourbook/src/between"
	"github.com/bclml/yourbook/src/identity"
	"github.com/bclml/yourbook/src/share"
)

type nothing struct{}

// Window is what friends see of a shop.
type Window struct {
	Seller   string    `json:"seller"`
	Name     string    `json:"name"`
	Front    Front     `json:"front"`
	Listings []Listing `json:"listings"`
	Stamps   []Opinion `json:"stamps"`
}

// Opinion is a stamp that was checked.
type Opinion struct {
	Stamp
	Name string `json:"name"`
	// Known means that the buyer is a friend of the person looking.
	Known bool `json:"known"`
}

type wish struct {
	ID      string `json:"id"`
	Listing string `json:"listing"`
	Count   int    `json:"count"`
	Note    string `json:"note"`
}

type about struct {
	Order string `json:"order"`
	Stamp *Stamp `json:"stamp,omitempty"`
}

func (s *Service) serve() error {
	s.door = between.NewDoor(s.opts.Node, share.Shop)
	between.On(s.door, "/window", func(context.Context, between.Who, nothing) (Window, error) { return s.window() })
	between.On(s.door, "/order", func(_ context.Context, who between.Who, in wish) (Order, error) { return s.ordered(who.ID, in) })
	between.On(s.door, "/orders", func(_ context.Context, who between.Who, _ nothing) ([]Order, error) {
		out := []Order{}
		for _, o := range s.Look().Sold {
			if o.Buyer == who.ID && len(out) < 300 {
				out = append(out, forBuyer(o))
			}
		}
		return out, nil
	})
	between.On(s.door, "/cancel", func(_ context.Context, who between.Who, in about) (nothing, error) {
		s.mu.Lock()
		defer s.mu.Unlock()
		o, ok := s.orders[in.Order]
		if !ok || o.Seller != s.me || o.Buyer != who.ID || o.State != Asked && o.State != Accepted {
			return nothing{}, between.Refused{Why: "it is too late to cancel. Write to the seller instead."}
		}
		o.State, o.Changed = Cancelled, time.Now().UTC()
		return nothing{}, s.record(event{Order: &o})
	})
	between.On(s.door, "/stamp", func(_ context.Context, who between.Who, in about) (nothing, error) {
		s.mu.Lock()
		defer s.mu.Unlock()
		o, ok := s.orders[in.Order]
		if !ok || in.Stamp == nil || o.Seller != s.me || o.Buyer != who.ID || o.State != Done {
			return nothing{}, errGone
		}
		if c, err := checkStamp(*in.Stamp, s.me); err != nil || c.ID != who.ID || in.Stamp.Order != o.ID {
			return nothing{}, errors.New("not signed by them")
		}
		o.Stamp = in.Stamp
		return nothing{}, s.record(event{Order: &o})
	})
	between.File(s.door, "/photo", func(_ between.Who, query func(string) string) (io.ReadSeekCloser, error) {
		n, err := strconv.Atoi(query("n"))
		s.mu.Lock()
		l, ok := s.listings[query("listing")]
		open := s.front.Open
		s.mu.Unlock()
		if err != nil || !ok || !open || l.Hidden || n < 0 || n >= len(l.Items) {
			return nil, errGone
		}
		return s.opts.Photo(l.Items[n])
	})
	between.File(s.door, "/file", func(who between.Who, query func(string) string) (io.ReadSeekCloser, error) {
		s.mu.Lock()
		o, ok := s.orders[query("order")]
		s.mu.Unlock()
		if !ok || o.Seller != s.me || o.Buyer != who.ID || o.File == "" || !canFetch(o.State) {
			return nil, errGone
		}
		return s.opts.File(o.File)
	})
	return s.door.Open()
}

func canFetch(s State) bool { return s == Paid || s == Ready || s == Done }

// forBuyer leaves out where the file is in the seller's library.
func forBuyer(o Order) Order {
	if o.File != "" {
		o.File = "file"
	}
	return o
}

func (s *Service) window() (Window, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.front.Open {
		return Window{}, errGone
	}
	out := Window{Front: s.front, Listings: []Listing{}, Stamps: []Opinion{}}
	for _, l := range s.listings {
		if l.Hidden {
			continue
		}
		if l.Left >= 0 {
			l.Left = max(0, l.Left-s.held(l.ID))
		}
		l.Items = make([]string, len(l.Items)) // only how many
		if l.File != "" {
			l.File = "file"
		}
		out.Listings = append(out.Listings, l)
	}
	slices.SortFunc(out.Listings, func(a, b Listing) int { return b.Changed.Compare(a.Changed) })
	for _, o := range s.orders {
		if o.Seller == s.me && o.Stamp != nil {
			out.Stamps = append(out.Stamps, Opinion{Stamp: *o.Stamp})
		}
	}
	slices.SortFunc(out.Stamps, func(a, b Opinion) int { return b.Time.Compare(a.Time) })
	out.Stamps = out.Stamps[:min(len(out.Stamps), 100)]
	return out, nil
}

func (s *Service) ordered(buyer string, in wish) (Order, error) {
	if in.ID == "" || len(in.ID) > 64 || in.Count < 1 || in.Count > 10_000 || short("note", in.Note, maxText) != nil {
		return Order{}, errors.New("not an order")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if old, ok := s.orders[in.ID]; ok { // sent twice, because the answer got lost
		if old.Buyer != buyer || old.Seller != s.me {
			return Order{}, errors.New("not theirs")
		}
		return forBuyer(old), nil
	}
	l, ok := s.listings[in.Listing]
	if !ok || l.Hidden || !s.front.Open {
		return Order{}, between.Refused{Why: errGone.Error()}
	}
	if l.Left >= 0 && in.Count > l.Left-s.held(l.ID) {
		return Order{}, between.Refused{Why: "there are not enough left"}
	}
	waiting := 0
	for _, o := range s.orders {
		if o.Seller == s.me && o.Buyer == buyer && (o.State == Asked || o.State == Accepted) {
			waiting++
		}
	}
	if waiting >= maxOpen {
		return Order{}, between.Refused{Why: "you have many orders waiting already"}
	}
	now := time.Now().UTC()
	o := Order{
		ID: in.ID, Buyer: buyer, Seller: s.me, Listing: l.ID, Title: l.Title, Count: in.Count, Cents: l.Cents * int64(in.Count), Currency: l.Currency,
		Note: strings.TrimSpace(in.Note), State: Asked, Made: now, Changed: now, File: l.File, FileName: l.FileName,
	}
	if o.Cents == 0 && o.File != "" {
		o.State = Paid // a free download needs nobody
	}
	return forBuyer(o), s.record(event{Order: &o})
}

// checkStamp makes sure a stamp is about this seller and was signed by whoever
// it says.
func checkStamp(st Stamp, seller string) (between.Who, error) {
	c, err := identity.ParseContact(st.By)
	if err != nil {
		return between.Who{}, err
	}
	id, err := c.Fingerprint()
	if err != nil || st.Seller != seller || short("words", st.Words, 500) != nil || !c.Signed(stampLabel, st.signed(), st.Sign) {
		return between.Who{}, errors.New("not a real stamp")
	}
	return between.Who{ID: id, Contact: c}, nil
}

// Visit looks at the shops of friends whose boxes are on.
func (s *Service) Visit(ctx context.Context) []Window {
	friends := map[string]bool{s.me: true}
	for _, c := range s.opts.Node.Friends() {
		if id, err := c.Fingerprint(); err == nil {
			friends[id] = true
		}
	}
	out := []Window{}
	between.Everyone(ctx, s.opts.Node, share.Shop, "/window", nothing{}, func(who between.Who, w Window) {
		w.Seller, w.Name = who.ID, who.Contact.Name()
		w.Stamps = slices.DeleteFunc(w.Stamps, func(o Opinion) bool {
			_, err := checkStamp(o.Stamp, who.ID)
			return err != nil
		})
		for n := range w.Stamps {
			by, _ := checkStamp(w.Stamps[n].Stamp, who.ID)
			w.Stamps[n].Name, w.Stamps[n].Known, w.Stamps[n].By = by.Contact.Name(), friends[by.ID], ""
		}
		if u, err := url.Parse(w.Front.PayLink); err != nil || u.Scheme != "https" {
			w.Front.PayLink = ""
		}
		out = append(out, w)
	})
	slices.SortFunc(out, func(a, b Window) int { return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)) })
	return out
}

func (s *Service) ask(ctx context.Context, seller, path string, in, out any) error {
	c, err := between.Friend(s.opts.Node, seller)
	if err != nil {
		return err
	}
	_, err = between.Ask(ctx, s.opts.Node, c, share.Shop, path, in, out)
	return err
}

// theirs takes over what a seller's box says about an order of this person's.
// The facts that were agreed can't change any more. The caller holds mu.
func (s *Service) theirs(seller string, now Order) error {
	old, ok := s.orders[now.ID]
	if !ok || old.Seller != seller || old.Buyer != s.me || now.Words == old.Words && now.State == old.State && now.FileName == old.FileName {
		return nil
	}
	if _, known := next[now.State]; !known && now.State != Done && now.State != Cancelled {
		return errors.New("their box sent something unknown")
	}
	if short("words", now.Words, maxText) != nil || short("name", now.FileName, 200) != nil {
		return errors.New("their box sent something too long")
	}
	old.State, old.Words, old.Changed = now.State, now.Words, now.Changed
	return s.record(event{Order: &old})
}

// Buy orders something from a friend. Cents is what the buyer saw, so that a
// price that changed meanwhile is not a surprise.
func (s *Service) Buy(ctx context.Context, seller, listing string, count int, cents int64, note, id string) (Order, error) {
	if s.opts.Young() {
		return Order{}, errYoung
	}
	var w Window
	if err := s.ask(ctx, seller, "/window", nothing{}, &w); err != nil {
		return Order{}, err
	}
	n := slices.IndexFunc(w.Listings, func(l Listing) bool { return l.ID == listing })
	if n < 0 {
		return Order{}, errGone
	}
	if w.Listings[n].Cents != cents {
		return Order{}, errors.New("the price just changed; look at it again")
	}
	var o Order
	if err := s.ask(ctx, seller, "/order", wish{ID: id, Listing: listing, Count: count, Note: note}, &o); err != nil {
		return Order{}, err
	}
	if o.ID != id || o.Count != count || o.Cents != cents*int64(count) || short("title", o.Title, 200) != nil || short("name", o.FileName, 200) != nil || !currency.MatchString(o.Currency) ||
		o.State != Asked && o.State != Paid || short("words", o.Words, maxText) != nil || short("note", o.Note, maxText) != nil {
		return Order{}, errors.New("their box sent something else; write to the seller")
	}
	o.Seller, o.Buyer, o.Listing, o.Stamp = seller, s.me, listing, nil
	s.mu.Lock()
	defer s.mu.Unlock()
	return o, s.record(event{Order: &o})
}

// News asks sellers how orders are going.
func (s *Service) News(ctx context.Context) {
	waiting := map[string]bool{}
	for _, o := range s.Look().Bought {
		if o.State != Done && o.State != Cancelled {
			waiting[o.Seller] = true
		}
	}
	for seller := range waiting {
		c, err := between.Friend(s.opts.Node, seller)
		if err != nil || !s.opts.Node.Connected(c) {
			continue
		}
		var all []Order
		if s.ask(ctx, seller, "/orders", nothing{}, &all) != nil {
			continue
		}
		s.mu.Lock()
		for _, o := range all {
			s.theirs(seller, o)
		}
		s.mu.Unlock()
	}
}

func (s *Service) bought(id string) (Order, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	o, ok := s.orders[id]
	if !ok || o.Buyer != s.me {
		return Order{}, errors.New("you have no such order")
	}
	return o, nil
}

// Cancel takes back an order that isn't paid.
func (s *Service) Cancel(ctx context.Context, id string) error {
	o, err := s.bought(id)
	if err != nil {
		return err
	}
	var ok nothing
	if err := s.ask(ctx, o.Seller, "/cancel", about{Order: id}, &ok); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	o.State, o.Changed = Cancelled, time.Now().UTC()
	return s.record(event{Order: &o})
}

// Rate gives the seller a stamp for a finished order.
func (s *Service) Rate(ctx context.Context, id string, good bool, words string) error {
	o, err := s.bought(id)
	if err != nil {
		return err
	}
	if o.State != Done {
		return errors.New("wait until the seller says it is finished")
	}
	if err := short("the text", words, 500); err != nil {
		return err
	}
	me, err := s.opts.Node.Owner().PEM()
	if err != nil {
		return err
	}
	st := Stamp{Good: good, Words: strings.TrimSpace(words), Order: id, Seller: o.Seller, Time: time.Now().UTC().Truncate(time.Second), By: me}
	st.Sign = s.opts.Sign(stampLabel, st.signed())
	var ok nothing
	if err := s.ask(ctx, o.Seller, "/stamp", about{Order: id, Stamp: &st}, &ok); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	o.Stamp = &st
	return s.record(event{Order: &o})
}

// ServePhoto shows a photo of something for sale.
func (s *Service) ServePhoto(w http.ResponseWriter, r *http.Request, seller, listing string, n int) error {
	c, err := between.Friend(s.opts.Node, seller)
	if err != nil {
		return err
	}
	q := url.Values{"listing": {listing}, "n": {strconv.Itoa(n)}}
	return between.Fetch(w, r, s.opts.Node, c, share.Shop, "/photo?"+q.Encode(), func(h http.Header) { h.Set("Content-Type", "image/jpeg") })
}

// ServeFile saves a download that was bought.
func (s *Service) ServeFile(w http.ResponseWriter, r *http.Request, id string, as func(http.Header, string)) error {
	o, err := s.bought(id)
	if err != nil {
		return err
	}
	c, err := between.Friend(s.opts.Node, o.Seller)
	if err != nil {
		return err
	}
	return between.Fetch(w, r, s.opts.Node, c, share.Shop, "/file?"+url.Values{"order": {id}}.Encode(), func(h http.Header) { as(h, o.FileName) })
}

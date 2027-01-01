// Package channel is a creator's channel: videos that are free or paid, with
// subscriptions, the creator's own ads, statistics, and codes for posters.
//
// The same engine runs in two places. On a box, friends watch over the private
// network. On a server, anyone can watch over ordinary HTTPS. It has its own
// signing key, so a server never holds the creator's identity, photos or
// messages.
//
// Money goes from the viewer to the creator's own payment account (pay.go).
// YourBook takes nothing and never sees a card number.
//
// Files, in reading order: channel.go (what is stored), videos.go, access.go
// (who may watch), pay.go, stats.go, network.go (creators together), public.go
// (for viewers) and studio.go (for the creator).
package channel

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/bclml/yourbook/src/store"
)

// Tier is a monthly subscription.
type Tier struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Price int64  `json:"price"` // in cents, per month
	Trial int    `json:"trial"` // free days first
	NoAds bool   `json:"noAds"`
}

// Code is for a poster, a video or a website. Any number of people can use it.
type Code struct {
	ID       string    `json:"id"`
	Label    string    `json:"label"`
	Until    time.Time `json:"until"`    // zero for no end
	Limit    int       `json:"limit"`    // sign-ups, 0 for no limit
	Discount int       `json:"discount"` // percent
	Trial    int       `json:"trial"`    // free days, if longer than the tier's
	Off      bool      `json:"off"`
	Scans    int       `json:"scans"`
	Buyers   int       `json:"buyers"`
	Income   int64     `json:"income"`
}

func (c Code) usable() bool {
	return !c.Off && (c.Until.IsZero() || time.Now().Before(c.Until)) && (c.Limit == 0 || c.Buyers < c.Limit)
}

// Ticket is a code the creator gives to one person, as a gift or after being
// paid some other way.
type Ticket struct {
	Code  string    `json:"code"`
	What  string    `json:"what"`
	Days  int       `json:"days"` // 0 for good
	Note  string    `json:"note"`
	Made  time.Time `json:"made"`
	Taken bool      `json:"taken"`
}

// Report is a viewer saying that something is wrong with a video.
type Report struct {
	ID    string    `json:"id"`
	Video string    `json:"video"`
	Why   string    `json:"why"`
	At    time.Time `json:"at"`
}

// state is everything except the videos and the statistics.
type state struct {
	Name      string              `json:"name"`
	About     string              `json:"about"`
	Key       []byte              `json:"key"` // signs passes and videos
	Currency  string              `json:"currency"`
	Stripe    string              `json:"stripe"`    // the creator's own key
	Grace     int                 `json:"grace"`     // days after a failed payment
	StudioKey string              `json:"studioKey"` // hash
	Tiers     []Tier              `json:"tiers"`
	Codes     []Code              `json:"codes"`
	Tickets   []Ticket            `json:"tickets"`
	Reports   []Report            `json:"reports"`
	Videos    map[string]*Video   `json:"videos"`
	Grants    map[string][]Grant  `json:"grants"`  // by viewer
	Pending   map[string]Purchase `json:"pending"` // by checkout
	Sales     []Sale              `json:"sales"`
	Networks  []Joined            `json:"networks"` // this channel is in
	Members   []Member            `json:"members"`  // of this network
	Split     Split               `json:"split"`
	Proposed  *Split              `json:"proposed"`
}

// Channel is one creator's channel, or a network of several.
type Channel struct {
	dir   string
	lock  store.Lock
	owner string // name when new
	// Base is where viewers find the channel, such as https://example.com. It
	// is empty on a box, where nothing can be paid online.
	base string

	mu    sync.Mutex
	s     state
	stats stats
	live  map[string]*viewing
	dirty bool // statistics changed
	limit limiter
	stop  context.CancelFunc
	done  sync.WaitGroup
}

const (
	stateLabel = "ownbook channel"
	maxName    = 80
	maxAbout   = 5000
)

// Open loads a channel, or starts a new one called name.
func Open(dir string, lock store.Lock, name, base string) (*Channel, error) {
	c := &Channel{dir: dir, lock: lock, base: strings.TrimSuffix(base, "/"), live: map[string]*viewing{}}
	data, err := lock.Read(filepath.Join(dir, "channel.json"), stateLabel)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		seed := make([]byte, ed25519.SeedSize)
		rand.Read(seed)
		c.s = state{Name: name, Key: seed, Currency: "usd", Grace: 3}
	case err != nil:
		return nil, fmt.Errorf("channel: %w", err)
	default:
		if err := json.Unmarshal(data, &c.s); err != nil {
			return nil, fmt.Errorf("channel: %w", err)
		}
	}
	if len(c.s.Key) != ed25519.SeedSize {
		return nil, errors.New("the channel's key is damaged")
	}
	if c.s.Videos == nil {
		c.s.Videos = map[string]*Video{}
	}
	if c.s.Grants == nil {
		c.s.Grants = map[string][]Grant{}
	}
	if c.s.Pending == nil {
		c.s.Pending = map[string]Purchase{}
	}
	if err := c.loadStats(); err != nil {
		return nil, err
	}
	ctx, stop := context.WithCancel(context.Background())
	c.stop = stop
	c.done.Go(func() { c.look(ctx) })
	return c, nil
}

// look saves statistics, and checks payments and networks, now and then.
func (c *Channel) look(ctx context.Context) {
	save, pay, network := time.NewTicker(time.Minute), time.NewTicker(5*time.Minute), time.NewTicker(time.Hour)
	defer save.Stop()
	defer pay.Stop()
	defer network.Stop()
	c.askMembers(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-save.C:
			c.saveStats()
		case <-pay.C:
			c.checkPayments(ctx)
		case <-network.C:
			c.askMembers(ctx)
		}
	}
}

// Close saves and stops.
func (c *Channel) Close() error {
	c.stop()
	c.done.Wait()
	return c.saveStats()
}

// change edits what is stored, and keeps the old state if it can't be saved.
func (c *Channel) change(edit func(*state) error) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.changeLocked(edit)
}

func (c *Channel) changeLocked(edit func(*state) error) error {
	before, err := json.Marshal(c.s)
	if err != nil {
		return err
	}
	undo := func(err error) error {
		var old state
		if json.Unmarshal(before, &old) == nil {
			c.s = old
		}
		return err
	}
	if err := edit(&c.s); err != nil {
		return undo(err)
	}
	after, err := json.Marshal(c.s)
	if err != nil {
		return undo(err)
	}
	if err := os.MkdirAll(c.dir, 0o700); err != nil {
		return undo(err)
	}
	if err := c.lock.Write(filepath.Join(c.dir, "channel.json"), stateLabel, after); err != nil {
		return undo(err)
	}
	return nil
}

func (c *Channel) private() ed25519.PrivateKey { return ed25519.NewKeyFromSeed(c.s.Key) }

// ID is the channel's public key, by which others recognise it.
func (c *Channel) ID() string {
	return hex.EncodeToString(c.private().Public().(ed25519.PublicKey))
}

// Signed is something a channel vouches for.
type Signed struct {
	Data []byte `json:"data"`
	Sig  []byte `json:"sig"`
}

// The purpose keeps a signature for one thing from being used for another.
func message(purpose string, data []byte) []byte {
	return append([]byte("ownbook channel "+purpose+"\n"), data...)
}

func (c *Channel) sign(purpose string, v any) (Signed, error) {
	data, err := json.Marshal(v)
	return Signed{data, ed25519.Sign(c.private(), message(purpose, data))}, err
}

// Check reads what the channel with this ID signed.
func Check(id, purpose string, s Signed, v any) error {
	key, err := hex.DecodeString(id)
	if err != nil || len(key) != ed25519.PublicKeySize || !ed25519.Verify(key, message(purpose, s.Data), s.Sig) {
		return errors.New("this does not come from that channel")
	}
	return json.Unmarshal(s.Data, v)
}

// Listing is what a channel shows to everyone.
type Listing struct {
	ID       string    `json:"id"`
	Name     string    `json:"name"`
	About    string    `json:"about"`
	Currency string    `json:"currency"`
	Sells    bool      `json:"sells"` // can be paid online
	Tiers    []Tier    `json:"tiers"`
	Videos   []Shown   `json:"videos"`
	Members  []Member  `json:"members"`
	At       time.Time `json:"at"`
}

// Listing describes the channel now.
func (c *Channel) Listing() Listing {
	c.mu.Lock()
	defer c.mu.Unlock()
	l := Listing{
		ID: c.ID(), Name: c.s.Name, About: c.s.About, Currency: c.s.Currency, Sells: c.sells(),
		Tiers: append([]Tier{}, c.s.Tiers...), Videos: []Shown{}, Members: []Member{}, At: time.Now().UTC(),
	}
	for _, v := range c.s.Videos {
		if v.Ready && !v.Hidden && v.Sponsor == "" {
			l.Videos = append(l.Videos, v.Shown)
		}
	}
	slices.SortFunc(l.Videos, func(a, b Shown) int { return b.Added.Compare(a.Added) })
	for _, m := range c.s.Members {
		m.Problem = ""
		l.Members = append(l.Members, m)
	}
	return l
}

func (c *Channel) sells() bool { return c.s.Stripe != "" && c.base != "" }

// Settings are what the creator can set about the whole channel.
type Settings struct {
	Name     string `json:"name"`
	About    string `json:"about"`
	Currency string `json:"currency"`
	Grace    int    `json:"grace"`
	Tiers    []Tier `json:"tiers"`
}

func text(what, s string, limit int, needed bool) (string, error) {
	s = strings.TrimSpace(s)
	if needed && s == "" {
		return "", fmt.Errorf("%s is empty", what)
	}
	if !utf8.ValidString(s) || utf8.RuneCountInString(s) > limit {
		return "", fmt.Errorf("%s is longer than %d characters", what, limit)
	}
	return s, nil
}

// SetSettings changes the channel's name, prices and so on. People keep what
// they already paid for.
func (c *Channel) SetSettings(in Settings) error {
	name, err := text("the name", in.Name, maxName, true)
	if err != nil {
		return err
	}
	about, err := text("the description", in.About, maxAbout, false)
	if err != nil {
		return err
	}
	currency := strings.ToLower(in.Currency)
	if len(currency) != 3 || strings.Trim(currency, "abcdefghijklmnopqrstuvwxyz") != "" {
		return errors.New("write the currency as three letters, such as USD")
	}
	if in.Grace < 0 || in.Grace > 30 || len(in.Tiers) > 10 {
		return errors.New("that is more than a channel can have")
	}
	for i := range in.Tiers {
		t := &in.Tiers[i]
		if t.Name, err = text("the subscription's name", t.Name, maxName, true); err != nil {
			return err
		}
		if err := checkPrice(t.Price); err != nil || t.Price == 0 || t.Trial < 0 || t.Trial > 365 {
			return errors.New("check the price and trial of " + t.Name)
		}
		if t.ID == "" {
			t.ID = rand.Text()
		}
	}
	return c.change(func(s *state) error {
		for i, t := range in.Tiers {
			known := slices.ContainsFunc(s.Tiers, func(o Tier) bool { return o.ID == t.ID })
			if !known { // the page doesn't choose IDs
				in.Tiers[i].ID = rand.Text()
			}
		}
		s.Name, s.About, s.Currency, s.Grace, s.Tiers = name, about, currency, in.Grace, in.Tiers
		return nil
	})
}

func checkPrice(cents int64) error {
	if cents != 0 && (cents < 50 || cents > 100_000_000) { // a million isn't much in every currency
		return errors.New("a price is between 0.50 and 1,000,000")
	}
	return nil
}

// SaveCode adds a code, or changes one.
func (c *Channel) SaveCode(in Code) (Code, error) {
	label, err := text("the code's name", in.Label, maxName, true)
	if err != nil {
		return Code{}, err
	}
	if in.Discount < 0 || in.Discount > 90 || in.Limit < 0 || in.Trial < 0 || in.Trial > 365 {
		return Code{}, errors.New("check the limit, trial and discount: a discount goes up to 90%")
	}
	in.Label = label
	err = c.change(func(s *state) error {
		i := slices.IndexFunc(s.Codes, func(o Code) bool { return o.ID == in.ID })
		if i < 0 {
			in.ID, in.Scans, in.Buyers, in.Income = rand.Text()[:12], 0, 0, 0
			s.Codes = append(s.Codes, in)
			return nil
		}
		in.Scans, in.Buyers, in.Income = s.Codes[i].Scans, s.Codes[i].Buyers, s.Codes[i].Income
		s.Codes[i] = in
		return nil
	})
	return in, err
}

// CodeURL is what a QR code holds.
func (c *Channel) CodeURL(id string) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !slices.ContainsFunc(c.s.Codes, func(o Code) bool { return o.ID == id }) {
		return "", errors.New("no such code")
	}
	return c.base + "/c/" + url.PathEscape(id), nil
}

// NewTicket makes a gift code for one person. What is a video or a tier.
func (c *Channel) NewTicket(what string, days int, note string) (Ticket, error) {
	note, err := text("the note", note, 200, false)
	if err != nil || days < 0 || days > 3650 {
		return Ticket{}, errors.Join(errors.New("check the days and the note"), err)
	}
	t := Ticket{Code: rand.Text(), What: what, Days: days, Note: note, Made: time.Now().UTC()}
	return t, c.change(func(s *state) error {
		if !s.exists(what) {
			return errors.New("choose a video or a subscription")
		}
		s.Tickets = append(s.Tickets, t)
		return nil
	})
}

// exists reports whether something can be bought or given: "video:ID" or
// "tier:ID".
func (s *state) exists(what string) bool {
	kind, id, _ := strings.Cut(what, ":")
	switch kind {
	case "video":
		return s.Videos[id] != nil
	case "tier":
		return slices.ContainsFunc(s.Tiers, func(t Tier) bool { return t.ID == id })
	}
	return false
}

func hash(secret string) string {
	sum := sha256.Sum256([]byte("ownbook viewer\n" + secret))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

func sortedKeys[V any](m map[string]V) []string { return slices.Sorted(maps.Keys(m)) }

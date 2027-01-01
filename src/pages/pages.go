// Package pages remembers the web pages a person read, so that they can find
// them again, and keeps copies of the ones they visit often or save.
//
// Nothing of it leaves the box, except for the pages a person offers to friends
// one by one. Pages with a password field, banks, shops' checkouts and mail are
// never remembered.
package pages

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"crypto/sha256"
	"encoding/hex"

	"github.com/bclml/ownbook/src/between"
	"github.com/bclml/ownbook/src/mesh"
	"github.com/bclml/ownbook/src/share"
	"github.com/bclml/ownbook/src/store"
	"github.com/bclml/ownbook/src/webpage"
)

const (
	maxPages  = 20000
	maxKept   = 4000 // letters of a page's text
	often     = 3    // visits in a month
	month     = 30 * 24 * time.Hour
	fresh     = 24 * time.Hour
	maxFound  = 60
	copyLabel = "ownbook web page "
)

// Page is one that was read.
type Page struct {
	ID     string      `json:"id"`
	URL    string      `json:"url"`
	Title  string      `json:"title"`
	Text   string      `json:"text,omitempty"`
	Seen   []time.Time `json:"seen"` // the last few visits
	Saved  bool        `json:"saved,omitempty"`
	Shared bool        `json:"shared,omitempty"`
	Copied time.Time   `json:"copied,omitzero"`
	Size   int64       `json:"size,omitempty"` // of the copy
}

func (p Page) last() time.Time {
	if len(p.Seen) == 0 {
		return time.Time{}
	}
	return p.Seen[len(p.Seen)-1]
}

// Rules are the person's wishes.
type Rules struct {
	Off     bool     `json:"off"`     // remember nothing
	NoCopy  bool     `json:"noCopy"`  // no copies of pages visited often
	Blocked []string `json:"blocked"` // sites never to remember
	Room    int64    `json:"room"`    // for copies, in bytes
}

type event struct {
	Page  *Page  `json:"page,omitempty"`
	Gone  string `json:"gone,omitempty"`
	Rules *Rules `json:"rules,omitempty"`
}

// Service is a person's pages.
type Service struct {
	node *mesh.Node
	path string
	dir  string
	lock store.Lock
	door *between.Door

	mu    sync.Mutex
	log   *store.Log
	pages map[string]Page
	rules Rules
}

// Open reads the pages from path. Copies go in dir.
func Open(node *mesh.Node, path, dir string, lock store.Lock) (*Service, error) {
	s := &Service{node: node, path: path, dir: dir, lock: lock, pages: map[string]Page{}, rules: Rules{Room: 2 << 30}}
	if err := s.read(); err != nil {
		return nil, err
	}
	return s, s.serve()
}

func (s *Service) read() (err error) {
	s.log, err = store.Open(s.path, s.lock, func(raw json.RawMessage) error {
		var e event
		if err := json.Unmarshal(raw, &e); err != nil {
			return err
		}
		s.apply(e)
		return nil
	})
	return err
}

func (s *Service) apply(e event) {
	if e.Page != nil {
		s.pages[e.Page.ID] = *e.Page
	}
	if e.Gone != "" {
		delete(s.pages, e.Gone)
	}
	if e.Rules != nil {
		s.rules = *e.Rules
	}
}

func (s *Service) record(e event) error {
	if err := s.log.Append(e); err != nil {
		return err
	}
	s.apply(e)
	return nil
}

// Close stops serving and closes the log.
func (s *Service) Close() error {
	err := s.door.Close()
	s.mu.Lock()
	defer s.mu.Unlock()
	return errors.Join(err, s.log.Close())
}

// Words in an address that say that it is nobody's business.
var private = regexp.MustCompile(`(?i)(^|[./?&=_-])(log-?in|sign-?in|sign-?up|logon|auth|oauth2?|sso|account|accounts|password|bank|banking|ebanking|checkout|cart|payment|pay|billing|wallet|webmail|mail|inbox|outlook|gmail|paypal|interac)([./?&=_-]|$)`)

// Who sent someone to a page is not part of its address.
var tracking = regexp.MustCompile(`^(utm_.*|fbclid|gclid|dclid|msclkid|igshid|mc_eid|mc_cid|ref|ref_src|_ga|yclid|twclid|ttclid|si|spm)$`)

// Clean gives an address without tracking. It is empty for pages that are never
// remembered.
func Clean(address string) string {
	u, err := url.Parse(strings.TrimSpace(address))
	if err != nil || u.Scheme != "https" && u.Scheme != "http" || u.User != nil || len(address) > 2000 || !strings.Contains(u.Hostname(), ".") {
		return ""
	}
	if private.MatchString(u.Hostname()) || private.MatchString(u.Path) {
		return ""
	}
	q := u.Query()
	for key := range q {
		if tracking.MatchString(strings.ToLower(key)) {
			q.Del(key)
		}
		if private.MatchString(key) || strings.Contains(strings.ToLower(key), "token") || strings.Contains(strings.ToLower(key), "session") {
			return ""
		}
	}
	u.RawQuery, u.Fragment, u.Host = q.Encode(), "", strings.ToLower(u.Host)
	return u.String()
}

func idOf(address string) string {
	sum := sha256.Sum256([]byte(address))
	return hex.EncodeToString(sum[:12])
}

func (s *Service) blocked(address string) bool { // the caller holds mu
	u, err := url.Parse(address)
	if err != nil {
		return true
	}
	host := u.Hostname()
	return slices.ContainsFunc(s.rules.Blocked, func(b string) bool { return host == b || strings.HasSuffix(host, "."+b) })
}

// Visit is a page that someone stayed on.
type Visit struct {
	URL   string `json:"url"`
	Title string `json:"title"`
	Text  string `json:"text"`
}

func clip(t string, n int) string {
	t = strings.Join(strings.Fields(strings.ToValidUTF8(t, "")), " ")
	if len(t) > n {
		t = strings.ToValidUTF8(t[:n], "")
	}
	return t
}

// Seen remembers a visit. It tells if a copy of the page is wanted now.
func (s *Service) Seen(v Visit) (id string, copy bool, err error) {
	address := Clean(v.URL)
	s.mu.Lock()
	defer s.mu.Unlock()
	if address == "" || s.rules.Off || s.blocked(address) {
		return "", false, nil
	}
	now := time.Now().UTC()
	p, known := s.pages[idOf(address)]
	if !known {
		if err := s.makeRoom(); err != nil {
			return "", false, err
		}
		p = Page{ID: idOf(address), URL: address}
	}
	p.Title, p.Text = clip(v.Title, 300), clip(v.Text, maxKept)
	p.Seen = append(slices.DeleteFunc(slices.Clone(p.Seen), func(t time.Time) bool { return now.Sub(t) > month }), now)
	p.Seen = p.Seen[max(0, len(p.Seen)-10):]
	want := (p.Saved || !s.rules.NoCopy && len(p.Seen) >= often) && now.Sub(p.Copied) > fresh
	return p.ID, want, s.record(event{Page: &p})
}

// makeRoom drops the page that was read longest ago. The caller holds mu.
func (s *Service) makeRoom() error {
	if len(s.pages) < maxPages {
		return nil
	}
	oldest := Page{}
	for _, p := range s.pages {
		if !p.Saved && !p.Shared && (oldest.ID == "" || p.last().Before(oldest.last())) {
			oldest = p
		}
	}
	if oldest.ID == "" {
		return errors.New("there is no room for more pages")
	}
	s.dropCopy(oldest.ID)
	return s.record(event{Gone: oldest.ID})
}

func (s *Service) file(id string) string { return filepath.Join(s.dir, id) }

func (s *Service) dropCopy(id string) { _ = os.Remove(s.file(id)) } // it may not have one

// Keep stores a copy, which must come from package webpage.
func (s *Service) Keep(id string, html []byte) error {
	if len(html) == 0 || len(html) > webpage.MaxSize {
		return errors.New("this page is too big to save")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.pages[id]
	if !ok {
		return errors.New("that page is gone")
	}
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return err
	}
	if err := s.lock.Write(s.file(id), copyLabel+id, html); err != nil {
		return err
	}
	p.Copied, p.Size = time.Now().UTC(), int64(len(html))
	if err := s.record(event{Page: &p}); err != nil {
		return err
	}
	return s.trim(id)
}

// trim drops the oldest copies nobody saved, until the rest fits. The caller
// holds mu.
func (s *Service) trim(not string) error {
	all, size := []Page{}, int64(0)
	for _, p := range s.pages {
		size += p.Size
		if p.Size > 0 && !p.Saved && !p.Shared && p.ID != not {
			all = append(all, p)
		}
	}
	slices.SortFunc(all, func(a, b Page) int { return a.last().Compare(b.last()) })
	for _, p := range all {
		if size <= s.rules.Room {
			break
		}
		size -= p.Size
		s.dropCopy(p.ID)
		p.Size, p.Copied = 0, time.Time{}
		if err := s.record(event{Page: &p}); err != nil {
			return err
		}
	}
	return nil
}

// Read opens a copy.
func (s *Service) Read(id string) ([]byte, error) {
	s.mu.Lock()
	p, ok := s.pages[id]
	s.mu.Unlock()
	if !ok || p.Size == 0 {
		return nil, errors.New("there is no copy of that page")
	}
	data, err := s.lock.Read(s.file(p.ID), copyLabel+p.ID)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, errors.New("there is no copy of that page any more")
	}
	return data, err
}

// Save fetches a page now and keeps it for good.
func (s *Service) Save(ctx context.Context, address string) (Page, error) {
	got, at, err := webpage.Fetch(ctx, address)
	if err != nil {
		return Page{}, err
	}
	if at = Clean(at); at == "" {
		return Page{}, errors.New("Ownbook doesn't save pages about accounts, mail or payments")
	}
	s.mu.Lock()
	p := s.pages[idOf(at)]
	p.ID, p.URL, p.Title, p.Text, p.Saved = idOf(at), at, cmp.Or(clip(got.Title, 300), at), clip(got.Text, maxKept), true
	p.Seen = append(slices.Clone(p.Seen), time.Now().UTC())
	err = s.record(event{Page: &p})
	s.mu.Unlock()
	if err != nil {
		return p, err
	}
	return p, s.Keep(p.ID, got.HTML)
}

// Set changes whether a page is saved for good, and offered to friends.
func (s *Service) Set(id string, saved, shared bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.pages[id]
	if !ok {
		return errors.New("that page is gone")
	}
	p.Saved, p.Shared = saved, shared
	return s.record(event{Page: &p})
}

// Forget removes pages for real: also from the file. Without an ID, everything
// since a time goes, except what was saved.
func (s *Service) Forget(id string, since time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	events := []any{event{Rules: &s.rules}}
	for _, p := range s.pages {
		if p.ID == id || id == "" && !p.Saved && !p.Shared && p.last().After(since) {
			s.dropCopy(p.ID)
			continue
		}
		events = append(events, event{Page: &p})
	}
	if err := s.log.Close(); err != nil {
		return err
	}
	err := store.Rewrite(s.path, s.lock, events)
	s.pages = map[string]Page{}
	return errors.Join(err, s.read())
}

// Rules gives the person's wishes.
func (s *Service) Rules() Rules {
	s.mu.Lock()
	defer s.mu.Unlock()
	r := s.rules
	r.Blocked = append([]string{}, r.Blocked...)
	return r
}

// SetRules changes them.
func (s *Service) SetRules(r Rules) error {
	if len(r.Blocked) > 500 || r.Room < 100<<20 || r.Room > 1<<40 {
		return errors.New("give the copies between 100 MB and 1 TB")
	}
	clean := []string{}
	for _, b := range r.Blocked {
		b = strings.ToLower(strings.TrimSpace(b))
		if u, err := url.Parse(b); err == nil && u.Host != "" {
			b = u.Hostname()
		}
		if b = strings.TrimPrefix(b, "www."); b != "" && len(b) < 254 {
			clean = append(clean, b)
		}
	}
	r.Blocked = clean
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.record(event{Rules: &r}); err != nil {
		return err
	}
	return s.trim("")
}

// Found is an answer to a search.
type Found struct {
	ID     string    `json:"id"`
	URL    string    `json:"url"`
	Title  string    `json:"title"`
	Piece  string    `json:"piece"`
	Last   time.Time `json:"last"`
	Copy   bool      `json:"copy"`
	Saved  bool      `json:"saved"`
	Shared bool      `json:"shared"`
	Owner  string    `json:"owner,omitempty"` // a friend
	Person string    `json:"person,omitempty"`
}

// Words splits what someone types.
func Words(s string) []string {
	w := strings.Fields(strings.ToLower(s))
	return w[:min(len(w), 12)]
}

// Match scores a text: all words must be there, and titles count more.
func Match(words []string, title, text string) (score int) {
	title, text = strings.ToLower(title), strings.ToLower(text)
	for _, w := range words {
		in, n := strings.Contains(title, w), strings.Count(text, w)
		if !in && n == 0 {
			return 0
		}
		score += min(n, 5) + 1
		if in {
			score += 10
		}
	}
	return score
}

// Piece is the part of a text around the first word found.
func Piece(words []string, text string) string {
	low, at := strings.ToLower(text), -1
	for _, w := range words {
		if i := strings.Index(low, w); i >= 0 && (at < 0 || i < at) {
			at = i
		}
	}
	// Some letters change length in lower case, so the place is only near.
	start := min(max(0, at-60), len(text))
	piece := text[start:min(len(text), start+220)]
	if start > 0 {
		if _, rest, ok := strings.Cut(piece, " "); ok {
			piece = "…" + rest
		}
	}
	return strings.ToValidUTF8(piece, "")
}

func (s *Service) find(typed string, only func(Page) bool) []Found {
	words := Words(typed)
	type hit struct {
		Found
		score int
	}
	hits := []hit{}
	s.mu.Lock()
	for _, p := range s.pages {
		if !only(p) {
			continue
		}
		score := 1
		if len(words) > 0 {
			if score = Match(words, p.Title+" "+p.URL, p.Text); score == 0 {
				continue
			}
			score += 2 * len(p.Seen)
		}
		hits = append(hits, hit{Found{ID: p.ID, URL: p.URL, Title: p.Title, Piece: Piece(words, p.Text), Last: p.last(), Copy: p.Size > 0, Saved: p.Saved, Shared: p.Shared}, score})
	}
	s.mu.Unlock()
	slices.SortFunc(hits, func(a, b hit) int { return cmp.Or(b.score-a.score, b.Last.Compare(a.Last)) })
	out := []Found{}
	for _, h := range hits[:min(len(hits), maxFound)] {
		out = append(out, h.Found)
	}
	return out
}

// Find searches the person's own pages. Without words it gives the newest.
func (s *Service) Find(typed string) []Found { return s.find(typed, func(Page) bool { return true }) }

type question struct {
	Words string `json:"words"`
}

func (s *Service) serve() error {
	s.door = between.NewDoor(s.node, share.Search)
	between.On(s.door, "/find", func(_ context.Context, _ between.Who, in question) ([]Found, error) {
		if len(Words(in.Words)) == 0 || len(in.Words) > 300 {
			return []Found{}, nil
		}
		// Friends see what was offered to them, and not when or how often it
		// was read.
		found := s.find(in.Words, func(p Page) bool { return p.Shared })
		for i := range found {
			found[i].Last, found[i].Copy, found[i].Saved, found[i].Shared = time.Time{}, false, false, false
		}
		return found[:min(len(found), 20)], nil
	})
	return s.door.Open()
}

// Friends asks friends for pages they offered. They see the words.
func (s *Service) Friends(ctx context.Context, typed string) []Found {
	out := []Found{}
	between.Everyone(ctx, s.node, share.Search, "/find", question{typed}, func(who between.Who, all []Found) {
		for _, f := range all[:min(len(all), 20)] {
			if f.URL = Clean(f.URL); f.URL == "" {
				continue
			}
			f.Title, f.Piece = clip(f.Title, 300), clip(f.Piece, 300)
			f.Owner, f.Person = who.ID, who.Contact.Name()
			out = append(out, f)
		}
	})
	return out
}

// Package podcast follows podcasts by their feeds, and downloads episodes for
// listening without internet. The box asks the maker's own server directly;
// nobody else learns what the person listens to.
package podcast

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/bclml/ownbook/src/store"
)

const (
	label       = "ownbook podcasts"
	maxShows    = 300
	maxEpisodes = 300
	maxFeed     = 30 << 20
	maxEpisode  = 2 << 30
	every       = 3 * time.Hour
)

// Show is a podcast.
type Show struct {
	ID       string    `json:"id"`
	Feed     string    `json:"feed"`
	Title    string    `json:"title"`
	About    string    `json:"about,omitempty"`
	Keep     int       `json:"keep"` // newest episodes to download by itself
	Looked   time.Time `json:"looked"`
	Problem  string    `json:"problem,omitempty"`
	Episodes []Episode `json:"episodes"`
}

// Episode is one of its recordings.
type Episode struct {
	ID    string    `json:"id"`
	Title string    `json:"title"`
	About string    `json:"about,omitempty"`
	Date  time.Time `json:"date"`
	URL   string    `json:"url"`
	Kind  string    `json:"kind"`
	Long  string    `json:"long,omitempty"`
	Here  bool      `json:"here"` // downloaded
	At    int       `json:"at"`   // seconds listened
	Done  bool      `json:"done"`
}

// Service is a person's podcasts.
type Service struct {
	path, dir string
	lock      store.Lock
	client    *http.Client // only for addresses on the internet
	ctx       context.Context
	stop      context.CancelFunc
	work      sync.WaitGroup
	wake      chan struct{}

	mu    sync.Mutex
	shows []Show
	busy  string               // the episode that is being downloaded
	later map[string]time.Time // episodes that failed, and when to try again
}

// Open reads what the person follows. Episodes are kept in dir.
func Open(path, dir string, lock store.Lock, client *http.Client) (*Service, error) {
	s := &Service{path: path, dir: dir, lock: lock, client: client, later: map[string]time.Time{}, wake: make(chan struct{}, 1)}
	data, err := lock.Read(path, label)
	if err == nil {
		err = json.Unmarshal(data, &s.shows)
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	s.ctx, s.stop = context.WithCancel(context.Background())
	s.work.Go(s.run)
	return s, nil
}

// Close stops downloading.
func (s *Service) Close() error {
	s.stop()
	s.work.Wait()
	return nil
}

func (s *Service) save() error { // the caller holds mu
	data, err := json.Marshal(s.shows)
	if err != nil {
		return err
	}
	return s.lock.Write(s.path, label, data)
}

func (s *Service) run() {
	tick := time.NewTicker(time.Minute)
	defer tick.Stop()
	for {
		s.mu.Lock()
		due, want := "", [2]string{}
		for _, show := range s.shows {
			if time.Since(show.Looked) > every {
				due = show.ID
			}
			for i, e := range show.Episodes {
				if i < show.Keep && !e.Here && !e.Done && want[1] == "" && time.Now().After(s.later[e.ID]) {
					want = [2]string{show.ID, e.ID}
				}
			}
		}
		s.mu.Unlock()
		again := false
		if due != "" {
			s.look(s.ctx, due)
			again = true
		} else if want[1] != "" {
			again = s.Fetch(s.ctx, want[0], want[1]) == nil
		}
		if again && s.ctx.Err() == nil {
			continue
		}
		select {
		case <-s.ctx.Done():
			return
		case <-s.wake:
		case <-tick.C:
		}
	}
}

func (s *Service) show(id string) *Show { // the caller holds mu
	if i := slices.IndexFunc(s.shows, func(o Show) bool { return o.ID == id }); i >= 0 {
		return &s.shows[i]
	}
	return nil
}

// Shows lists everything, and the episode that is being downloaded.
func (s *Service) Shows() ([]Show, string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := slices.Clone(s.shows)
	for i := range out {
		out[i].Episodes = append([]Episode{}, out[i].Episodes...)
	}
	return out, s.busy
}

func idOf(s string) string { h := sha256.Sum256([]byte(s)); return hex.EncodeToString(h[:12]) }

// Follow adds a podcast by its feed's address.
func (s *Service) Follow(ctx context.Context, address string) error {
	address = strings.TrimSpace(address)
	if rest, ok := strings.CutPrefix(address, "feed://"); ok {
		address = "https://" + rest
	}
	u, err := url.Parse(address)
	if err != nil || u.Scheme != "https" && u.Scheme != "http" || u.Host == "" {
		return errors.New("paste the address of the podcast's RSS feed. It is on the podcast's own page")
	}
	show, err := s.read(ctx, address)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.show(show.ID) != nil {
		return errors.New("you follow that one already")
	}
	if len(s.shows) >= maxShows {
		return errors.New("that is too many podcasts")
	}
	show.Keep, show.Looked = 2, time.Now().UTC()
	s.shows = append(s.shows, show)
	s.nudge()
	return s.save()
}

func (s *Service) nudge() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

func (s *Service) look(ctx context.Context, id string) {
	s.mu.Lock()
	feed := ""
	if o := s.show(id); o != nil {
		feed = o.Feed
	}
	s.mu.Unlock()
	got, err := s.read(ctx, feed)
	s.mu.Lock()
	defer s.mu.Unlock()
	o := s.show(id)
	if o == nil || ctx.Err() != nil {
		return
	}
	o.Looked, o.Problem = time.Now().UTC(), ""
	if err != nil {
		o.Problem = err.Error()
	} else {
		for _, old := range o.Episodes {
			i := slices.IndexFunc(got.Episodes, func(e Episode) bool { return e.ID == old.ID })
			if i >= 0 {
				got.Episodes[i].Here, got.Episodes[i].At, got.Episodes[i].Done = old.Here, old.At, old.Done
			} else if old.Here { // gone there, but still here
				got.Episodes = append(got.Episodes, old)
			}
		}
		o.Title, o.About, o.Episodes = got.Title, got.About, got.Episodes
	}
	if err := s.save(); err != nil {
		o.Problem = err.Error()
	}
}

type feed struct {
	Channel struct {
		Title string `xml:"title"`
		About string `xml:"description"`
		Items []struct {
			Title string `xml:"title"`
			About string `xml:"description"`
			ID    string `xml:"guid"`
			Date  string `xml:"pubDate"`
			Long  string `xml:"http://www.itunes.com/dtds/podcast-1.0.dtd duration"`
			File  struct {
				URL  string `xml:"url,attr"`
				Kind string `xml:"type,attr"`
			} `xml:"enclosure"`
		} `xml:"item"`
	} `xml:"channel"`
}

func (s *Service) get(ctx context.Context, address string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Ownbook")
	res, err := s.client.Do(req)
	if err != nil {
		return nil, errors.New("the podcast's server can't be reached")
	}
	if res.StatusCode != http.StatusOK {
		res.Body.Close()
		return nil, fmt.Errorf("the podcast's server refused (%d)", res.StatusCode)
	}
	return res, nil
}

func (s *Service) read(ctx context.Context, address string) (Show, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	res, err := s.get(ctx, address)
	if err != nil {
		return Show{}, err
	}
	defer res.Body.Close()
	var f feed
	d := xml.NewDecoder(io.LimitReader(res.Body, maxFeed))
	d.Strict = false
	d.Entity = xml.HTMLEntity
	d.CharsetReader = func(_ string, in io.Reader) (io.Reader, error) { return in, nil }
	if err := d.Decode(&f); err != nil || f.Channel.Title == "" {
		return Show{}, errors.New("that page is not a podcast feed")
	}
	out := Show{ID: idOf(address), Feed: address, Title: clean(f.Channel.Title, 200), About: clean(f.Channel.About, 1000), Episodes: []Episode{}}
	for _, i := range f.Channel.Items {
		u, err := url.Parse(strings.TrimSpace(i.File.URL))
		if err != nil || u.Scheme != "https" && u.Scheme != "http" {
			continue
		}
		e := Episode{ID: idOf(cmp.Or(i.ID, i.File.URL)), Title: clean(i.Title, 300), About: clean(i.About, 2000), URL: u.String(), Kind: "audio/mpeg", Long: length(i.Long)}
		if strings.HasPrefix(i.File.Kind, "audio/") || strings.HasPrefix(i.File.Kind, "video/") {
			e.Kind = clean(i.File.Kind, 60)
		}
		for _, layout := range []string{time.RFC1123Z, time.RFC1123, "Mon, 2 Jan 2006 15:04:05 -0700", "Mon, 2 Jan 2006 15:04:05 MST", "2 Jan 2006 15:04:05 -0700"} {
			if t, err := time.Parse(layout, strings.TrimSpace(i.Date)); err == nil {
				e.Date = t.UTC()
				break
			}
		}
		if !slices.ContainsFunc(out.Episodes, func(o Episode) bool { return o.ID == e.ID }) {
			out.Episodes = append(out.Episodes, e)
		}
	}
	slices.SortStableFunc(out.Episodes, func(a, b Episode) int { return b.Date.Compare(a.Date) })
	out.Episodes = out.Episodes[:min(len(out.Episodes), maxEpisodes)]
	return out, nil
}

var tags = regexp.MustCompile(`<[^>]*>`)

func clean(s string, n int) string {
	s = strings.Join(strings.Fields(tags.ReplaceAllString(strings.ToValidUTF8(s, ""), " ")), " ")
	if r := []rune(s); len(r) > n {
		s = string(r[:n]) + "…"
	}
	return s
}

func length(s string) string {
	if n, err := strconv.Atoi(strings.TrimSpace(s)); err == nil {
		return fmt.Sprintf("%d min", max(1, n/60))
	}
	return clean(s, 12)
}

func (s *Service) file(show, episode string) string {
	return filepath.Join(s.dir, idOf(show+"/"+episode)+".media")
}

// Fetch downloads an episode.
func (s *Service) Fetch(ctx context.Context, show, episode string) error {
	s.mu.Lock()
	address := ""
	if o := s.show(show); o != nil {
		for _, e := range o.Episodes {
			if e.ID == episode {
				address = e.URL
			}
		}
	}
	busy := s.busy != ""
	if address != "" && !busy {
		s.busy = episode
	}
	s.mu.Unlock()
	if address == "" {
		return errors.New("that episode is gone")
	}
	if busy {
		return errors.New("another episode is being downloaded. Try again in a moment")
	}
	err := s.fetch(ctx, address, s.file(show, episode))
	s.mu.Lock()
	defer s.mu.Unlock()
	s.busy = ""
	o := s.show(show)
	if o == nil {
		return errors.Join(err, s.drop(show, episode))
	}
	if err != nil {
		o.Problem = err.Error()
		s.later[episode] = time.Now().Add(time.Hour)
		return err
	}
	for i := range o.Episodes {
		if o.Episodes[i].ID == episode {
			o.Episodes[i].Here = true
		}
	}
	return s.save()
}

func (s *Service) fetch(ctx context.Context, address, path string) error {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Hour)
	defer cancel()
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return err
	}
	res, err := s.get(ctx, address)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	out, err := os.Create(path + ".part")
	if err != nil {
		return err
	}
	n, err := io.Copy(out, io.LimitReader(res.Body, maxEpisode))
	if err == nil && (n == 0 || res.ContentLength > 0 && n != res.ContentLength) {
		err = errors.New("the download stopped early")
	}
	if err = errors.Join(err, out.Close()); err != nil {
		return errors.Join(err, os.Remove(path+".part"))
	}
	return os.Rename(path+".part", path)
}

func (s *Service) drop(show, episode string) error {
	if err := os.Remove(s.file(show, episode)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// Mark remembers how far someone listened. A finished episode gives its room
// back.
func (s *Service) Mark(show, episode string, at int, done, forget bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	o := s.show(show)
	if o == nil {
		return errors.New("you don't follow that one")
	}
	for i := range o.Episodes {
		e := &o.Episodes[i]
		if e.ID != episode {
			continue
		}
		e.At, e.Done = max(0, at), done
		if forget || done {
			err := s.drop(show, episode)
			if err != nil && forget {
				return err
			}
			e.Here = err != nil // while it is still open, it can't go
		}
	}
	return s.save()
}

// Change sets how many new episodes are downloaded, or stops following with -1.
func (s *Service) Change(show string, keep int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	o := s.show(show)
	if o == nil {
		return errors.New("you don't follow that one")
	}
	if keep < 0 {
		var errs []error
		for _, e := range o.Episodes {
			if e.Here {
				errs = append(errs, s.drop(show, e.ID))
			}
		}
		s.shows = slices.DeleteFunc(s.shows, func(o Show) bool { return o.ID == show })
		return errors.Join(append(errs, s.save())...)
	}
	o.Keep = min(keep, 20)
	s.nudge()
	return s.save()
}

// Serve plays an episode, from here or from the maker's server.
func (s *Service) Serve(w http.ResponseWriter, r *http.Request, show, episode string) error {
	s.mu.Lock()
	var e Episode
	if o := s.show(show); o != nil {
		for _, one := range o.Episodes {
			if one.ID == episode {
				e = one
			}
		}
	}
	s.mu.Unlock()
	if e.ID == "" {
		return errors.New("that episode is gone")
	}
	w.Header().Set("Content-Type", e.Kind)
	if e.Here {
		in, err := os.Open(s.file(show, episode))
		if err != nil {
			return err
		}
		defer in.Close()
		http.ServeContent(w, r, "", e.Date, in)
		return nil
	}
	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, e.URL, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "Ownbook")
	if part := r.Header.Get("Range"); part != "" {
		req.Header.Set("Range", part)
	}
	res, err := s.client.Do(req)
	if err != nil {
		return errors.New("the podcast's server can't be reached")
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK && res.StatusCode != http.StatusPartialContent {
		return fmt.Errorf("the podcast's server refused (%d)", res.StatusCode)
	}
	for _, h := range []string{"Content-Length", "Content-Range", "Accept-Ranges"} {
		if v := res.Header.Get(h); v != "" {
			w.Header().Set(h, v)
		}
	}
	w.WriteHeader(res.StatusCode)
	_, _ = io.Copy(w, res.Body) // the listener can stop at any time
	return nil
}

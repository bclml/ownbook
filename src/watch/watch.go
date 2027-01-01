// Package watch is the viewer's side of creator channels. It follows channels,
// plays their videos, and helps to spread them.
//
// A video comes in pieces. Each piece may come from this box's own copy, from a
// friend's box that has one, or from the channel, and is checked against the
// list that the channel signed. So a friend can't change a video, and the more
// people share it, the less the creator's server has to send.
//
// Boxes only ever ask their friends, and only for pieces. A friend learns that
// this person watches that video; strangers learn nothing.
package watch

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/bclml/yourbook/src/channel"
	"github.com/bclml/yourbook/src/mesh"
	"github.com/bclml/yourbook/src/store"
	"github.com/bclml/yourbook/src/talk"
)

// How long to keep someone else's video, in days.
const (
	KeepNot     = 0  // gone soon after watching
	KeepForever = -1 // until this person removes it
)

const (
	label       = "ownbook watching"
	friendsOwn  = "friend:"     // a channel on a friend's box, by their fingerprint
	lookAgain   = time.Hour     // at each channel's list
	notKept     = 2 * time.Hour // for videos that are not kept
	maxFollowed = 500
)

// Followed is a channel this person watches.
type Followed struct {
	ID      string `json:"id"`
	Address string `json:"address"` // https://, or friend:
	// Secret is this person's access there. Channels can't compare notes, as
	// each gets another one.
	Secret  string          `json:"secret"`
	Listing channel.Listing `json:"listing"`
	Mine    channel.Mine    `json:"mine"`
	Looked  time.Time       `json:"looked"`
	Problem string          `json:"problem,omitempty"`
	// Quiet channels came with a shared video, and were not followed on purpose.
	Quiet bool `json:"quiet,omitempty"`
}

// Copy is a video, or part of one, kept on this box.
type Copy struct {
	Channel string    `json:"channel"`
	Video   string    `json:"video"`
	Title   string    `json:"title"`
	List    string    `json:"list"` // which exact pieces
	Bytes   int64     `json:"bytes"`
	Used    time.Time `json:"used"`
	Until   time.Time `json:"until"`         // zero to keep
	Key     []byte    `json:"key,omitempty"` // only for videos that are free to spread
}

// Settings are this person's choices.
type Settings struct {
	Keep  int  `json:"keep"`  // days, see above
	Space int  `json:"space"` // gigabytes for others' videos
	Help  bool `json:"help"`  // let friends watch from this box
	Speed int  `json:"speed"` // most megabits per second for that, 0 for no limit
}

type state struct {
	Settings Settings         `json:"settings"`
	Channels []Followed       `json:"channels"`
	Copies   map[string]*Copy `json:"copies"` // by list
}

// Service is what one person watches.
type Service struct {
	node   *mesh.Node
	dir    string
	lock   store.Lock
	own    func() *channel.Channel // this person's channel, or nil
	server *http.Server
	speed  limit

	mu     sync.Mutex
	s      state
	open   map[string]*video // being watched, by channel and video
	ctx    context.Context
	stop   context.CancelFunc
	done   sync.WaitGroup
	lookUp chan struct{}
}

// Open loads what someone watches, and starts answering friends. Own returns
// their channel, which friends watch through the same door.
func Open(node *mesh.Node, dir string, lock store.Lock, own func() *channel.Channel) (*Service, error) {
	s := &Service{
		node: node, dir: dir, lock: lock, own: own, open: map[string]*video{}, lookUp: make(chan struct{}, 1),
		s: state{Settings: Settings{Keep: 7, Space: 20, Help: true}},
	}
	data, err := lock.Read(s.file(), label)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("channels you watch: %w", err)
	}
	if err == nil {
		if err := json.Unmarshal(data, &s.s); err != nil {
			return nil, fmt.Errorf("channels you watch: %w", err)
		}
	}
	if s.s.Copies == nil {
		s.s.Copies = map[string]*Copy{}
	}
	s.speed.set(s.s.Settings.Speed)
	if err := s.serve(); err != nil {
		return nil, err
	}
	s.ctx, s.stop = context.WithCancel(context.Background())
	s.done.Go(func() { s.look(s.ctx) })
	return s, nil
}

func (s *Service) file() string { return filepath.Join(s.dir, "watching.json") }

// Close stops everything.
func (s *Service) Close() error {
	s.stop()
	err := s.server.Close()
	s.done.Wait()
	s.mu.Lock()
	defer s.mu.Unlock()
	return errors.Join(err, s.save())
}

func (s *Service) save() error {
	data, err := json.Marshal(s.s)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return err
	}
	return s.lock.Write(s.file(), label, data)
}

func (s *Service) look(ctx context.Context) {
	tick := time.NewTicker(5 * time.Minute)
	defer tick.Stop()
	for {
		s.mu.Lock()
		due := []string{}
		for _, f := range s.s.Channels {
			if time.Since(f.Looked) > lookAgain {
				due = append(due, f.ID)
			}
		}
		s.mu.Unlock()
		for _, id := range due {
			if ctx.Err() != nil {
				return
			}
			s.Refresh(ctx, id)
		}
		s.tidy()
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		case <-s.lookUp:
		}
	}
}

// Follow starts watching a channel. Quiet ones came with a shared video.
func (s *Service) Follow(ctx context.Context, address string, quiet bool) (string, error) {
	address = strings.TrimSpace(address)
	if !strings.HasPrefix(address, friendsOwn) {
		var err error
		// People also paste the address of a QR code, or of a video.
		address, _, _ = strings.Cut(address, "/c/")
		address, _, _ = strings.Cut(address, "#")
		address, _, _ = strings.Cut(address, "?")
		if address, err = channel.CleanURL(address); err != nil {
			return "", err
		}
	}
	f := Followed{Address: address, Secret: channel.NewViewer(), Quiet: quiet, Looked: time.Now().UTC()}
	client, base, err := s.reach(f)
	if err != nil {
		return "", err
	}
	if err := channel.Ask(ctx, client, base+"/api/channel", "listing", "", &f.Listing); err != nil {
		return "", err
	}
	f.ID = f.Listing.ID
	s.mu.Lock()
	defer s.mu.Unlock()
	if i := s.at(f.ID); i >= 0 {
		// It may have moved. Only this person can say so: a link in a friend's
		// post could lead to a server that pretends, and would get the secret.
		if !quiet {
			s.s.Channels[i].Address, s.s.Channels[i].Listing = address, f.Listing
		}
		s.s.Channels[i].Quiet = s.s.Channels[i].Quiet && quiet
		return f.ID, s.save()
	}
	if len(s.s.Channels) >= maxFollowed {
		return "", errors.New("you follow as many channels as a box can hold")
	}
	s.s.Channels = append(s.s.Channels, f)
	return f.ID, s.save()
}

// at finds a channel. The caller holds mu.
func (s *Service) at(id string) int {
	return slices.IndexFunc(s.s.Channels, func(f Followed) bool { return f.ID == id })
}

func (s *Service) followed(id string) (Followed, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if i := s.at(id); i >= 0 {
		return s.s.Channels[i], nil
	}
	return Followed{}, errors.New("you don't follow that channel")
}

// Unfollow forgets a channel. Access that was paid for is lost with its secret,
// so the page asks first.
func (s *Service) Unfollow(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.s.Channels = slices.DeleteFunc(s.s.Channels, func(f Followed) bool { return f.ID == id })
	errs := []error{}
	for list, c := range s.s.Copies {
		if c.Channel == id {
			errs = append(errs, s.drop(list))
		}
	}
	return errors.Join(append(errs, s.save())...)
}

// Refresh asks a channel what it has now. Videos the creator took away are
// deleted here too.
func (s *Service) Refresh(ctx context.Context, id string) error {
	f, err := s.followed(id)
	if err != nil {
		return err
	}
	var l channel.Listing
	var mine channel.Mine
	client, base, err := s.reach(f)
	if err == nil {
		err = channel.Ask(ctx, client, base+"/api/channel", "listing", f.ID, &l)
	}
	if err == nil {
		err = s.ask(ctx, client, f, http.MethodGet, base+"/api/me", nil, &mine)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	i := s.at(id)
	if i < 0 {
		return nil
	}
	c := &s.s.Channels[i]
	c.Looked = time.Now().UTC()
	if err != nil {
		c.Problem = err.Error()
		return errors.Join(err, s.save())
	}
	if l.At.Before(c.Listing.At) {
		return errors.New("that channel showed an old list")
	}
	c.Problem, c.Listing, c.Mine = "", l, mine
	for list, kept := range s.s.Copies {
		if kept.Channel == id && !slices.ContainsFunc(l.Videos, func(v channel.Shown) bool { return v.List == list && v.Spread != channel.SpreadNever }) {
			if err := s.drop(list); err != nil {
				return err
			}
		}
	}
	return s.save()
}

// View is what the page shows.
type View struct {
	Settings Settings   `json:"settings"`
	Channels []Followed `json:"channels"`
	Copies   []Copy     `json:"copies"`
}

// View lists channels and copies, without secrets.
func (s *Service) View() View {
	s.mu.Lock()
	defer s.mu.Unlock()
	v := View{Settings: s.s.Settings, Channels: []Followed{}, Copies: []Copy{}}
	for _, f := range s.s.Channels {
		f.Secret = ""
		v.Channels = append(v.Channels, f)
	}
	for _, c := range s.s.Copies {
		shown := *c
		shown.Key = nil
		v.Copies = append(v.Copies, shown)
	}
	slices.SortFunc(v.Copies, func(a, b Copy) int { return b.Used.Compare(a.Used) })
	return v
}

// Set changes this person's choices.
func (s *Service) Set(in Settings) error {
	if in.Keep < KeepForever || in.Keep > 3650 || in.Space < 1 || in.Space > 100_000 || in.Speed < 0 || in.Speed > 100_000 {
		return errors.New("check the days, space and speed")
	}
	s.mu.Lock()
	s.s.Settings = in
	err := s.save()
	s.mu.Unlock()
	s.speed.set(in.Speed)
	s.tidy()
	return err
}

// Keep changes how long one video stays, or removes it with KeepNot.
func (s *Service) Keep(list string, days int) error {
	if days < KeepForever || days > 3650 {
		return errors.New("check the days")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.s.Copies[list]
	if c == nil {
		return errors.New("that video is not on this box")
	}
	if days == KeepNot {
		return errors.Join(s.drop(list), s.save())
	}
	c.Until = s.until(days, c.Channel, c.Video)
	return s.save()
}

// until works out when a copy goes. The creator's own limit comes first.
func (s *Service) until(days int, channelID, videoID string) time.Time {
	now := time.Now().UTC()
	out := now.AddDate(0, 0, days)
	switch days {
	case KeepForever:
		out = time.Time{}
	case KeepNot:
		out = now.Add(notKept)
	}
	if i := s.at(channelID); i >= 0 {
		for _, v := range s.s.Channels[i].Listing.Videos {
			if v.ID == videoID && v.KeepDays > 0 {
				if last := now.AddDate(0, 0, v.KeepDays); out.IsZero() || last.Before(out) {
					out = last
				}
			}
		}
	}
	return out
}

func validName(list string) bool {
	return len(list) == 64 && strings.Trim(list, "0123456789abcdef") == ""
}

func (s *Service) folder(list string) string { return filepath.Join(s.dir, "pieces", list) }

// drop deletes a copy. The caller holds mu.
func (s *Service) drop(list string) error {
	if !validName(list) {
		return errors.New("bad name")
	}
	delete(s.s.Copies, list)
	return os.RemoveAll(s.folder(list))
}

// tidy deletes copies whose time is over, and then the ones that were not
// watched for longest until the rest fits. These are only ever other people's
// videos.
func (s *Service) tidy() {
	s.mu.Lock()
	defer s.mu.Unlock()
	inUse := map[string]bool{}
	for key, v := range s.open {
		if time.Since(v.lastUsed()) < time.Hour {
			inUse[v.list] = true
		} else {
			delete(s.open, key)
		}
	}
	var total int64
	lists := []string{}
	for list, c := range s.s.Copies {
		if !c.Until.IsZero() && time.Now().After(c.Until) && !inUse[list] {
			s.drop(list)
			continue
		}
		total += c.Bytes
		lists = append(lists, list)
	}
	slices.SortFunc(lists, func(a, b string) int { return s.s.Copies[a].Used.Compare(s.s.Copies[b].Used) })
	for _, list := range lists {
		if total <= int64(s.s.Settings.Space)<<30 {
			break
		}
		if !inUse[list] {
			total -= s.s.Copies[list].Bytes
			s.drop(list)
		}
	}
	s.save()
}

// Link names a shared video, as it goes into a post.
func (s *Service) Link(channelID, videoID string) (talk.Link, error) {
	f, err := s.followed(channelID)
	if err != nil {
		return talk.Link{}, err
	}
	if strings.HasPrefix(f.Address, friendsOwn) {
		return talk.Link{}, errors.New("this channel is only for that person's friends, so its videos can't be shared")
	}
	for _, v := range f.Listing.Videos {
		if v.ID == videoID {
			return talk.Link{Channel: f.ID, Address: f.Address, Video: v.ID, Title: v.Title, Name: f.Listing.Name}, nil
		}
	}
	return talk.Link{}, errors.New("no such video")
}

// Spread downloads a whole video in the background, so friends can watch it
// from here.
func (s *Service) Spread(channelID, videoID string) {
	s.done.Go(func() {
		ctx, cancel := context.WithTimeout(s.ctx, 12*time.Hour)
		defer cancel()
		v, err := s.start(ctx, channelID, videoID)
		if err != nil {
			return // videos that can't be kept are watched from the channel
		}
		s.mu.Lock()
		room := int64(s.s.Settings.Space) << 30
		s.mu.Unlock()
		if v.size > room {
			return // it would push out everything else, and then not stay
		}
		for n := range int64(len(v.sums)) {
			if _, err := v.piece(ctx, n); err != nil {
				return
			}
		}
	})
}

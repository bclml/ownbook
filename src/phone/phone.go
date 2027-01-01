// Package phone calls ordinary phone numbers, and is called on one, through a
// phone company the person chose and pays themself, such as VoIP.ms. Calls
// between friends don't need this; those go from box to box, for free.
//
// The box speaks the phone companies' language (SIP), and carries the sound
// between them and the page. Such calls are as private as any phone call: the
// phone companies on the way can listen in.
//
// Emergency numbers are never called from here. The phone company wouldn't know
// where the caller is, so a real phone has to do that.
package phone

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/bclml/yourbook/src/between"
	"github.com/bclml/yourbook/src/mesh"
	"github.com/bclml/yourbook/src/share"
	"github.com/bclml/yourbook/src/store"
)

const (
	fileLabel   = "ownbook phone"
	voiceLabel  = "ownbook voicemail"
	maxHistory  = 200
	longest     = 4 * time.Hour
	tooQuiet    = 45 * time.Second // without any sound, the line is dead
	maxRecord   = 2 * time.Minute
	maxGreeting = 30 * 8000 * 2
	maxLines    = 6
)

// Account is what the phone company gave the person.
type Account struct {
	Server   string `json:"server"` // such as vancouver.voip.ms
	User     string `json:"user"`
	Login    string `json:"login"` // only if it differs from User
	Password string `json:"password"`
	Way      string `json:"way"`    // "udp", "tcp" or "tls"
	Number   string `json:"number"` // what others dial
	On       bool   `json:"on"`
	Seconds  int    `json:"seconds"` // until voicemail answers, or 0 for never
}

func (a Account) login() string { return cmp.Or(a.Login, a.User) }

// Past is a call that ended.
type Past struct {
	ID      string    `json:"id"`
	Number  string    `json:"number"`
	Name    string    `json:"name,omitempty"`
	In      bool      `json:"in"`
	Missed  bool      `json:"missed,omitempty"`
	Start   time.Time `json:"start"`
	Seconds int       `json:"seconds"`
	Voice   bool      `json:"voice,omitempty"` // they left a message
	Text    string    `json:"text,omitempty"`  // of the message
	About   string    `json:"about,omitempty"` // what they told the assistant
}

// Now describes the line for the page. The password stays here.
type Now struct {
	Account Account `json:"account"`
	Ready   bool    `json:"ready"`
	Problem string  `json:"problem,omitempty"`
	Call    *Live   `json:"call,omitempty"`
	Past    []Past  `json:"past"`
	Greets  bool    `json:"greets"`
	// Own is this person's extension on the box, and People is everyone's.
	Own    string   `json:"own,omitempty"`
	People []Person `json:"people"`
	Menu   Menu     `json:"menu"`
}

// Live is the call going on now.
type Live struct {
	ID     string    `json:"id"`
	Number string    `json:"number"`
	Name   string    `json:"name,omitempty"`
	In     bool      `json:"in"`
	State  string    `json:"state"`           // "ringing", "talking" or "voicemail"
	About  string    `json:"about,omitempty"` // what they told the assistant, or who put them through
	Since  time.Time `json:"since"`
}

type state struct {
	Account Account `json:"account"`
	Past    []Past  `json:"past"`
	Menu    Menu    `json:"menu"`
}

// Service is one person's phone line.
type Service struct {
	node *mesh.Node
	path string
	dir  string // of voicemail
	lock store.Lock
	door *between.Door

	ctx  context.Context
	stop context.CancelFunc
	work sync.WaitGroup
	wake chan struct{}

	mu      sync.Mutex
	state   state
	trunk   *trunk
	problem string
	call    *call            // what this person is in, or what rings
	gone    chan struct{}    // closed when they leave it
	lines   map[string]*call // those on this line, by the phone company's name
	desk    *Desk
	me      string // who this is, at the desk
	last    string // the phone company's name for the last call that came in
}

// Open starts the line, if there is one.
func Open(node *mesh.Node, path, dir string, lock store.Lock) (*Service, error) {
	s := &Service{node: node, path: path, dir: dir, lock: lock, wake: make(chan struct{}, 1), lines: map[string]*call{}}
	data, err := lock.Read(path, fileLabel)
	if err == nil {
		err = json.Unmarshal(data, &s.state)
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	// Friends who may see the number ask for it here. All others don't even
	// reach this door.
	s.door = between.NewDoor(node, share.PhoneNumber)
	between.On(s.door, "/number", func(context.Context, between.Who, struct{}) (string, error) {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.state.Account.Number, nil
	})
	if err := s.door.Open(); err != nil {
		return nil, err
	}
	s.ctx, s.stop = context.WithCancel(context.Background())
	s.work.Go(s.stay)
	return s, nil
}

// Close hangs up.
func (s *Service) Close() error {
	s.mu.Lock()
	d, me := s.desk, s.me
	s.mu.Unlock()
	d.leave(me, s)
	s.Hangup("")
	s.stop()
	s.work.Wait()
	return s.door.Close()
}

func (s *Service) save() error { // the caller holds mu
	data, err := json.Marshal(s.state)
	if err != nil {
		return err
	}
	return s.lock.Write(s.path, fileLabel, data)
}

// Number asks a friend's box for their phone number.
func (s *Service) Number(ctx context.Context, friend string) (string, error) {
	c, err := between.Friend(s.node, friend)
	if err != nil {
		return "", err
	}
	var out string
	_, err = between.Ask(ctx, s.node, c, share.PhoneNumber, "/number", struct{}{}, &out)
	return clip(out, 40), err
}

// Now gives the state.
func (s *Service) Now() Now {
	menu, people := s.Menu(), s.Extensions()
	s.mu.Lock()
	defer s.mu.Unlock()
	n := Now{Account: s.state.Account, Ready: s.trunk != nil && s.problem == "", Problem: s.problem, Past: append([]Past{}, s.state.Past...)}
	if n.Account.Password != "" {
		n.Account.Password = "kept"
	}
	if s.call != nil {
		l := s.call.look()
		n.Call = &l
	}
	_, err := os.Stat(s.greeting())
	n.Greets, n.Menu, n.People = err == nil, menu, people
	for _, p := range people {
		if p.ID == s.me {
			n.Own = p.Extension
		}
	}
	return n
}

// Live gives the call going on, for the state that the page asks often.
func (s *Service) Live() *Live {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.call == nil {
		return nil
	}
	l := s.call.look()
	return &l
}

var (
	goodServer = regexp.MustCompile(`^[a-zA-Z0-9.-]{1,253}(:\d{1,5})?$`)
	goodUser   = regexp.MustCompile(`^[a-zA-Z0-9._+~-]{1,80}$`)
	goodNumber = regexp.MustCompile(`^\+?[0-9*#]{1,20}$`)
)

// Set changes the account. The password "kept" leaves it as it was.
func (s *Service) Set(a Account) error {
	a.Server, a.User, a.Login = strings.TrimSpace(a.Server), strings.TrimSpace(a.User), strings.TrimSpace(a.Login)
	a.Number = clip(strings.TrimSpace(a.Number), 40)
	if a.On && (!goodServer.MatchString(a.Server) || !goodUser.MatchString(a.User) || a.Login != "" && !goodUser.MatchString(a.Login)) {
		return errors.New("check the server and user name that your phone company gave you")
	}
	if !slices.Contains([]string{"udp", "tcp", "tls"}, a.Way) {
		a.Way = "udp"
	}
	a.Seconds = max(0, min(a.Seconds, 60))
	s.mu.Lock()
	if a.Password == "kept" {
		// Another server must not be given this one's password.
		if a.Server != s.state.Account.Server {
			s.mu.Unlock()
			return errors.New("enter the password for the new server")
		}
		a.Password = s.state.Account.Password
	}
	s.state.Account = a
	err, t := s.save(), s.trunk
	s.problem = ""
	s.mu.Unlock()
	if t != nil {
		t.conn.Close()
	}
	select {
	case s.wake <- struct{}{}:
	default:
	}
	return err
}

// stay keeps the line to the phone company open.
func (s *Service) stay() {
	wait := 5 * time.Second
	for s.ctx.Err() == nil {
		s.mu.Lock()
		a := s.state.Account
		s.mu.Unlock()
		pause := time.Hour
		if a.On {
			start := time.Now()
			err := s.connect(a)
			if time.Since(start) > time.Minute {
				wait = 5 * time.Second
			}
			pause, wait = wait, min(2*wait, 5*time.Minute)
			s.mu.Lock()
			s.trunk = nil
			if err != nil && s.state.Account == a {
				s.problem = err.Error()
			}
			s.mu.Unlock()
		}
		select {
		case <-s.ctx.Done():
		case <-s.wake:
			wait = 5 * time.Second
		case <-time.After(pause):
		}
	}
}

func (s *Service) connect(a Account) error {
	ctx, cancel := context.WithCancel(s.ctx)
	defer cancel()
	t, err := dial(ctx, a, s.request)
	if err != nil {
		return err
	}
	defer context.AfterFunc(ctx, func() { t.conn.Close() })()
	ended := make(chan error, 1)
	go func() { ended <- t.listen() }()
	defer t.conn.Close()
	call, n := newTag(), 1
	if err := t.register(ctx, call, n, expires); err != nil {
		return err
	}
	s.mu.Lock()
	s.trunk, s.problem = t, ""
	s.mu.Unlock()
	renew, alive := time.NewTicker(expires/2*time.Second), time.NewTicker(keepOpen)
	defer renew.Stop()
	defer alive.Stop()
	for {
		select {
		case <-ended:
			return errors.New("the connection to the phone company was lost")
		case <-alive.C:
			t.alive()
		case <-renew.C:
			n += 2
			if err := t.register(ctx, call, n, expires); err != nil {
				return err
			}
		}
	}
}

// Emergency tells whether a number is for help in an emergency somewhere.
func Emergency(number string) bool {
	return slices.Contains([]string{"911", "112", "999", "000", "08", "110", "113", "115", "117", "118", "119", "120", "122", "190", "192", "193", "988", "9911", "1911"}, Dialed(number))
}

// Dialed leaves out what people write between the digits.
func Dialed(number string) string {
	return strings.Map(func(r rune) rune {
		if strings.ContainsRune(" -().\u00a0/", r) {
			return -1
		}
		return r
	}, number)
}

// ErrEmergency tells the page to hand the number to a real phone.
var ErrEmergency = errors.New("call this number with a real phone. YourBook can't tell them where you are")

// Dial calls a number.
func (s *Service) Dial(number string) error {
	number = Dialed(number)
	if Emergency(number) {
		return ErrEmergency
	}
	if !goodNumber.MatchString(number) {
		return errors.New("that is not a phone number")
	}
	s.mu.Lock()
	d, me := s.desk, s.me
	s.mu.Unlock()
	if p, other := d.at(number); p.ID != "" && p.Extension == number {
		return s.inside(p, other, me)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.trunk == nil {
		return errors.New("there is no connection to your phone company")
	}
	if s.call != nil {
		return errors.New("you are in a call already")
	}
	l, err := newLine()
	if err != nil {
		return err
	}
	c := s.newCall(number, "", false, l)
	c.line = l
	s.call, s.gone, s.lines[c.id] = c, make(chan struct{}), c
	s.work.Go(func() { s.ended(c, c.dial()) })
	return nil
}

func (s *Service) current(id string) *call {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.call == nil || id != "" && s.call.look().ID != id {
		return nil
	}
	return s.call
}

var errOver = errors.New("that call is over")

// Answer takes a call.
func (s *Service) Answer(id string) error {
	c := s.current(id)
	if c == nil {
		return errOver
	}
	select {
	case c.take <- s:
		return nil
	default:
		return errOver
	}
}

// Hangup ends a call, or refuses it.
func (s *Service) Hangup(id string) {
	c := s.current(id)
	if c == nil {
		return
	}
	c.mu.Lock()
	// Whoever declines a call that is put through to them doesn't end it: the
	// caller can still leave a message, or reach someone else.
	decline := c.live.In && c.live.State == "ringing" && !c.direct
	c.mu.Unlock()
	if !decline {
		c.hangup()
		return
	}
	select {
	case c.refuse <- s:
	default:
	}
}

// Press sends a key.
func (s *Service) Press(id, key string) error {
	if c := s.current(id); c != nil && len(key) == 1 {
		return c.far.press(key[0])
	}
	return errOver
}

// Say sends sound from the page: 16-bit samples, 8000 a second.
func (s *Service) Say(samples []byte) error {
	c := s.current("")
	if c == nil {
		return errOver
	}
	for len(samples) >= 2*Samples {
		select {
		case c.out <- slices.Clone(samples[:2*Samples]):
		default: // old sound is useless
		}
		samples = samples[2*Samples:]
	}
	return nil
}

// Hear gives the sound for the page, until the call ends.
func (s *Service) Hear() (<-chan []byte, <-chan struct{}, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.call == nil {
		return nil, nil, errOver
	}
	return s.call.in, s.gone, nil
}

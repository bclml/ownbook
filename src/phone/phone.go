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
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/bclml/ownbook/src/between"
	"github.com/bclml/ownbook/src/mesh"
	"github.com/bclml/ownbook/src/share"
	"github.com/bclml/ownbook/src/store"
)

const (
	fileLabel   = "ownbook phone"
	voiceLabel  = "ownbook voicemail"
	maxHistory  = 200
	longest     = 4 * time.Hour
	tooQuiet    = 45 * time.Second // without any sound, the line is dead
	maxRecord   = 2 * time.Minute
	maxGreeting = 30 * 8000 * 2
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
}

// Now describes the line for the page. The password stays here.
type Now struct {
	Account Account `json:"account"`
	Ready   bool    `json:"ready"`
	Problem string  `json:"problem,omitempty"`
	Call    *Live   `json:"call,omitempty"`
	Past    []Past  `json:"past"`
	Greets  bool    `json:"greets"`
}

// Live is the call going on now.
type Live struct {
	ID     string    `json:"id"`
	Number string    `json:"number"`
	Name   string    `json:"name,omitempty"`
	In     bool      `json:"in"`
	State  string    `json:"state"` // "ringing", "talking" or "voicemail"
	Since  time.Time `json:"since"`
}

type state struct {
	Account Account `json:"account"`
	Past    []Past  `json:"past"`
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
	call    *call
	last    string // the phone company's name for the last call that came in
}

// Open starts the line, if there is one.
func Open(node *mesh.Node, path, dir string, lock store.Lock) (*Service, error) {
	s := &Service{node: node, path: path, dir: dir, lock: lock, wake: make(chan struct{}, 1)}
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
	between.On(s.door, "number", func(context.Context, between.Who, struct{}) (string, error) {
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
	_, err = between.Ask(ctx, s.node, c, share.PhoneNumber, "number", struct{}{}, &out)
	return clip(out, 40), err
}

// Now gives the state.
func (s *Service) Now() Now {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := Now{Account: s.state.Account, Ready: s.trunk != nil && s.problem == "", Problem: s.problem, Past: append([]Past{}, s.state.Past...)}
	if n.Account.Password != "" {
		n.Account.Password = "kept"
	}
	if s.call != nil {
		l := s.call.live
		n.Call = &l
	}
	_, err := os.Stat(s.greeting())
	n.Greets = err == nil
	return n
}

// Live gives the call going on, for the state that the page asks often.
func (s *Service) Live() *Live {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.call == nil {
		return nil
	}
	l := s.call.live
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
var ErrEmergency = errors.New("call this number with a real phone. Ownbook can't tell them where you are")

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
	defer s.mu.Unlock()
	if s.trunk == nil {
		return errors.New("there is no connection to your phone company")
	}
	if s.call != nil {
		return errors.New("you are in a call already")
	}
	c, err := s.newCall(number, "", false)
	if err != nil {
		return err
	}
	s.call = c
	s.work.Go(func() { s.ended(c, c.dial()) })
	return nil
}

func (s *Service) current(id string) *call {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.call == nil || id != "" && s.call.live.ID != id {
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
	case c.take <- "talking":
		return nil
	default:
		return errOver
	}
}

// Hangup ends a call, or refuses it.
func (s *Service) Hangup(id string) {
	if c := s.current(id); c != nil {
		c.hangup()
	}
}

// Press sends a key.
func (s *Service) Press(id, key string) error {
	if c := s.current(id); c != nil && len(key) == 1 {
		return c.line.press(key[0])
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
	c := s.current("")
	if c == nil {
		return nil, nil, errOver
	}
	return c.in, c.ctx.Done(), nil
}

// ended writes a call into the history.
func (s *Service) ended(c *call, err error) {
	c.hangup()
	c.line.close()
	s.mu.Lock()
	defer s.mu.Unlock()
	p := Past{ID: c.live.ID, Number: c.live.Number, Name: c.live.Name, In: c.live.In, Start: c.start, Missed: c.live.In && c.talked.IsZero()}
	if !c.talked.IsZero() {
		p.Seconds = int(time.Since(c.talked).Seconds())
	}
	if len(c.record) > 8000 { // more than half a second
		if s.lock.Write(s.voice(p.ID), voiceLabel, c.record) == nil {
			p.Voice = true
		}
	}
	s.state.Past = append([]Past{p}, s.state.Past...)
	for len(s.state.Past) > maxHistory {
		s.forget(len(s.state.Past) - 1)
	}
	s.problem = ""
	if err != nil {
		s.problem = err.Error()
	}
	if err := s.save(); err != nil {
		s.problem = err.Error()
	}
	if s.call == c {
		s.call = nil
	}
}

// ToText writes down a message, with what the box uses to understand speech.
func (s *Service) ToText(ctx context.Context, id string, hear func(context.Context, []byte) (string, error)) error {
	samples, err := s.samples(id)
	if err != nil {
		return err
	}
	text, err := hear(ctx, samples)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if i := slices.IndexFunc(s.state.Past, func(p Past) bool { return p.ID == id }); i >= 0 {
		s.state.Past[i].Text = clip(cmp.Or(text, "No words were heard."), 4000)
	}
	return s.save()
}

func (s *Service) voice(id string) string { return filepath.Join(s.dir, id+".voice") }
func (s *Service) greeting() string       { return filepath.Join(s.dir, "greeting.voice") }

func (s *Service) forget(i int) { // the caller holds mu
	if p := s.state.Past[i]; p.Voice {
		if err := os.Remove(s.voice(p.ID)); err != nil && !errors.Is(err, os.ErrNotExist) {
			s.problem = err.Error()
		}
	}
	s.state.Past = slices.Delete(s.state.Past, i, i+1)
}

// Forget deletes a call from the history, with its message.
func (s *Service) Forget(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if i := slices.IndexFunc(s.state.Past, func(p Past) bool { return p.ID == id }); i >= 0 {
		s.forget(i)
	}
	return s.save()
}

// Voice gives a message as a WAV file.
func (s *Service) Voice(id string) ([]byte, error) {
	samples, err := s.samples(id)
	return WAV(samples, 8000), err
}

func (s *Service) samples(id string) ([]byte, error) {
	s.mu.Lock()
	known := slices.ContainsFunc(s.state.Past, func(p Past) bool { return p.ID == id && p.Voice })
	s.mu.Unlock()
	if !known {
		return nil, errors.New("that message is gone")
	}
	return s.lock.Read(s.voice(id), voiceLabel)
}

// SetGreeting keeps what callers hear before the beep: 16-bit samples, 8000 a
// second. Without any, they only hear the beep.
func (s *Service) SetGreeting(samples []byte) error {
	if len(samples) > maxGreeting {
		return errors.New("keep it under 30 seconds")
	}
	if len(samples) == 0 {
		if err := os.Remove(s.greeting()); !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return err
	}
	return s.lock.Write(s.greeting(), voiceLabel, samples)
}

// request answers what the phone company asks.
func (s *Service) request(t *trunk, m *message) {
	s.mu.Lock()
	c := s.call
	s.mu.Unlock()
	own := c != nil && c.id == m.get("call-id")
	say := func(code int, reason string) {
		if err := t.send(t.reply(m, code, reason, "")); err != nil {
			t.conn.Close() // a new connection follows
		}
	}
	switch m.method {
	case "ACK":
		if own {
			c.acked()
		}
	case "OPTIONS", "NOTIFY", "INFO", "UPDATE":
		say(200, "OK")
	case "BYE":
		say(200, "OK")
		if own {
			c.over()
		}
	case "CANCEL":
		say(200, "OK")
		if own {
			c.cancelled()
		}
	case "INVITE":
		if own {
			c.again(m)
			return
		}
		s.mu.Lock()
		over := s.last == m.get("call-id")
		s.mu.Unlock()
		if over { // it comes again because the last answer was late
			return
		}
		s.incoming(t, m)
	default:
		say(501, "Not Implemented")
	}
}

func (s *Service) incoming(t *trunk, m *message) {
	number, name := caller(m.get("from"))
	s.mu.Lock()
	busy := s.call != nil
	var c *call
	err := error(nil)
	if !busy {
		if c, err = s.newCall(cmp.Or(number, "Unknown"), name, true); err == nil {
			c.invite, c.id, c.trunk = m, m.get("call-id"), t
			s.call, s.last = c, c.id
		}
	}
	s.mu.Unlock()
	if busy || err != nil {
		_ = t.send(t.reply(m, 486, "Busy Here", newTag())) // they ask again if it got lost
		return
	}
	s.work.Go(func() { s.ended(c, c.ring()) })
}

// WAV packs 16-bit samples into a file.
func WAV(samples []byte, rate int) []byte {
	head := fmt.Appendf(nil, "RIFF%sWAVEfmt %s", little(36+len(samples)), little(16))
	head = append(head, 1, 0, 1, 0)
	head = append(append(head, little(rate)...), little(2*rate)...)
	head = append(head, 2, 0, 16, 0)
	return append(append(append(head, "data"...), little(len(samples))...), samples...)
}

func little(n int) string { return string([]byte{byte(n), byte(n >> 8), byte(n >> 16), byte(n >> 24)}) }

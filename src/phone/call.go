package phone

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// sound is the way to the other side: a phone line, or someone else's YourBook on
// the same box (see pair.go).
type sound interface {
	say(samples []byte)
	heard() <-chan []byte // 16-bit samples, until it is closed
	pressed() <-chan byte
	press(key byte) error
	silent() time.Duration
	close()
}

// call is one call, from the first ring to the end. It belongs to the line that
// it came in on or went out from. Who talks in it can change, see front.go.
type call struct {
	s     *Service // whose line it is
	trunk *trunk   // nil within the box
	line  *line    // nil within the box
	far   sound
	id    string // the phone company's

	in, out chan []byte // sound to and from the page
	take    chan *Service
	refuse  chan *Service
	move    chan *Service // who it is put through to
	ctx     context.Context
	end     context.CancelFunc
	picked  func() // when someone or something answers, within the box

	mu     sync.Mutex
	live   Live
	start  time.Time
	direct bool // rings without having been answered yet

	// How to reach the other side while talking.
	invite   *message
	answered *message // this side's answer to their invitation
	from, to string
	target   string
	route    []string
	count    int
	theyLeft bool
	ack      chan struct{}
}

func (s *Service) newCall(number, name string, in bool, far sound) *call { // the caller holds mu
	ctx, end := context.WithTimeout(s.ctx, longest)
	id := newTag()
	return &call{s: s, trunk: s.trunk, far: far, live: Live{ID: id, Number: number, Name: name, In: in, State: "ringing", Since: time.Now()}, start: time.Now(),
		id: id + "@yourbook", in: make(chan []byte, 25), out: make(chan []byte, 25), take: make(chan *Service, 1), refuse: make(chan *Service, 20), move: make(chan *Service, 1), ctx: ctx, end: end, ack: make(chan struct{}, 1)}
}

// look describes the call for the page.
func (c *call) look() Live {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.live
}

func (c *call) hangup() { c.end() }

func (c *call) over() {
	c.mu.Lock()
	c.theyLeft = true
	c.mu.Unlock()
	c.end()
}

func (c *call) cancelled() {
	c.mu.Lock()
	ringing := c.direct
	c.mu.Unlock()
	if ringing {
		c.end()
	}
}

func (c *call) acked() {
	select {
	case c.ack <- struct{}{}:
	default:
	}
}

func (c *call) is(state string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.live.State, c.live.Since = state, time.Now()
}

// dial calls out, and stays until the end.
func (c *call) dial() error {
	talked, err := c.reachOut()
	if talked {
		defer c.bye()
	}
	if talked && err == nil && c.ctx.Err() == nil {
		c.talk(c.s)
		return nil
	}
	c.s.note(c, 0, nil)
	c.s.detach(c)
	return err
}

func (c *call) reachOut() (talked bool, err error) {
	t := c.trunk
	c.from, c.target = "<"+t.me()+">;tag="+newTag(), "sip:"+c.look().Number+"@"+t.domain()
	m := t.request("INVITE", c.target, c.from, c.id, 1)
	m.add("content-type", "application/sdp")
	m.add("allow", "INVITE, ACK, BYE, CANCEL, OPTIONS, INFO")
	m.body = c.line.offer(t.host)
	quiet := func() {}
	a, err := t.signed(c.ctx, m, func(a *message) {
		if a.code > 100 && a.code < 200 && len(a.body) > 0 && c.line.answer(a.body) == nil {
			// The ringing, or "this number is not in use".
			ctx, cancel := context.WithCancel(c.ctx)
			quiet()
			quiet = cancel
			go c.carry(ctx)
		}
	})
	quiet()
	if err != nil {
		if c.ctx.Err() != nil {
			return false, nil // hung up
		}
		return false, err
	}
	if a.code >= 300 {
		t.confirm(m, a)
		if c.ctx.Err() != nil {
			return false, nil
		}
		switch a.code {
		case 486, 600, 603:
			return false, errors.New("they are busy")
		case 404, 484, 604:
			return false, errors.New("that number doesn't exist. Try it with the country code")
		case 408, 480, 487:
			return false, errors.New("nobody answers")
		case 402, 403:
			return false, errors.New("your phone company doesn't allow this call. Check your balance and settings there")
		}
		return false, fmt.Errorf("the call didn't work: %s (%d)", clip(a.reason, 80), a.code)
	}
	c.mu.Lock()
	c.to, c.route = a.get("to"), a.all("record-route")
	slices.Reverse(c.route)
	if at := address(a.get("contact")); at != "" {
		c.target = at
	}
	n, _, _ := strings.Cut(m.get("cseq"), " ")
	c.count, _ = strconv.Atoi(n)
	c.mu.Unlock()
	if err := c.say("ACK"); err != nil {
		return false, err
	}
	// It has to be ended properly from here on, whatever happens.
	return true, c.line.answer(a.body)
}

// say sends something within the call.
func (c *call) say(method string) error {
	m := c.inside(method)
	m.set("via", c.trunk.via("z9hG4bK"+newTag()))
	return c.trunk.send(m)
}

func (c *call) inside(method string) *message {
	c.mu.Lock()
	defer c.mu.Unlock()
	if method != "ACK" {
		c.count++
	}
	m := c.trunk.request(method, c.target, c.from, c.id, c.count)
	m.set("to", c.to)
	for _, r := range c.route {
		m.add("route", r)
	}
	return m
}

func (c *call) bye() {
	c.mu.Lock()
	left := c.theyLeft
	c.mu.Unlock()
	if left {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, _ = c.trunk.ask(ctx, c.inside("BYE"), nil) // the call is over either way
}

// ring is called from outside.
func (c *call) ring() error {
	t, tag := c.trunk, newTag()
	reply := func(code int, reason string) *message { return t.reply(c.invite, code, reason, tag) }
	if err := c.line.answer(c.invite.body); err != nil {
		return errors.Join(err, t.send(reply(488, "Not Acceptable Here")))
	}
	if err := t.send(reply(180, "Ringing")); err != nil {
		return err
	}
	menu, who := c.s.Menu(), (*Service)(nil)
	greet := menu.Way != "" || !menu.open(time.Now())
	if !greet {
		wait := c.s.wait()
		mail := wait > 0
		if !mail {
			wait = 90 * time.Second
		}
		c.mu.Lock()
		c.direct = true
		c.mu.Unlock()
		who = c.reach([]*Service{c.s}, wait, false)
		c.mu.Lock()
		c.direct = false
		c.mu.Unlock()
		if c.ctx.Err() != nil { // they gave up, or this person refused
			return t.send(reply(487, "Request Terminated"))
		}
		if who == nil && !mail {
			c.s.note(c, 0, nil)
			return t.send(reply(480, "Temporarily Unavailable"))
		}
	}
	ok := reply(200, "OK")
	ok.add("contact", t.contact())
	ok.add("content-type", "application/sdp")
	ok.body = c.line.offer(t.host)
	c.mu.Lock()
	c.answered = ok
	c.from, c.to = ok.get("to"), c.invite.get("from")
	c.target, c.route = address(c.invite.get("contact")), c.invite.all("record-route")
	c.mu.Unlock()
	if err := c.sure(ok); err != nil {
		if who != nil {
			c.s.note(c, 0, nil)
			who.detach(c)
		}
		return err
	}
	defer c.bye()
	switch {
	case greet:
		c.front(menu)
	case who != nil:
		c.talk(who)
	default:
		c.voicemail(c.s, "")
	}
	return nil
}

// sure repeats an answer until the other side has it.
func (c *call) sure(m *message) error {
	for wait, start := again, time.Now(); time.Since(start) < patience; wait = min(2*wait, 4*time.Second) {
		if err := c.trunk.send(m); err != nil {
			return err
		}
		select {
		case <-c.ack:
			return nil
		case <-c.ctx.Done():
			return nil
		case <-time.After(wait):
		}
	}
	return errors.New("the other side was lost")
}

// again answers when the invitation comes again, either because the answer got
// lost, or because the sound should go elsewhere.
func (c *call) again(m *message) {
	c.mu.Lock()
	ok, first := c.answered, c.invite
	c.mu.Unlock()
	if first != nil && first.get("cseq") == m.get("cseq") {
		if ok != nil {
			_ = c.trunk.send(ok) // they ask again if it got lost
		}
		return
	}
	if len(m.body) > 0 {
		if err := c.line.answer(m.body); err != nil {
			_ = c.trunk.send(c.trunk.reply(m, 488, "Not Acceptable Here", "")) // the call goes on as it was
			return
		}
	}
	a := c.trunk.reply(m, 200, "OK", "")
	a.add("contact", c.trunk.contact())
	a.add("content-type", "application/sdp")
	a.body = c.line.offer(c.trunk.host)
	_ = c.trunk.send(a) // they ask again if it got lost
}

// carry passes sound both ways, until the call ends or is put through to
// someone else.
func (c *call) carry(ctx context.Context) (to *Service) {
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	nothing := make([]byte, 2*Samples)
	for {
		select {
		case <-ctx.Done():
			return nil
		case to := <-c.move:
			return to
		case <-tick.C:
			// Silence is sent too, as it keeps the way through the router open.
			piece := nothing
			select {
			case piece = <-c.out:
			default:
			}
			c.far.say(piece)
			if c.far.silent() > tooQuiet {
				c.end()
				return nil
			}
		case sound, ok := <-c.far.heard():
			if !ok {
				return nil
			}
			select {
			case c.in <- sound:
			default:
			}
		}
	}
}

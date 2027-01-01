package phone

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// call is one call, from the first ring to the end.
type call struct {
	s      *Service
	trunk  *trunk
	line   *line
	live   Live // guarded by the service's mu
	start  time.Time
	talked time.Time // guarded by the service's mu
	id     string    // the phone company's

	in, out chan []byte // sound to and from the page
	take    chan string
	record  []byte
	ctx     context.Context
	end     context.CancelFunc

	// How to reach the other side while talking.
	mu       sync.Mutex
	invite   *message
	answered *message // this side's answer to their invitation
	from, to string
	target   string
	route    []string
	count    int
	theyLeft bool
	ack      chan struct{}
}

func (s *Service) newCall(number, name string, in bool) (*call, error) { // the caller holds mu
	l, err := newLine()
	if err != nil {
		return nil, err
	}
	ctx, end := context.WithTimeout(s.ctx, longest)
	id := newTag()
	return &call{s: s, trunk: s.trunk, line: l, live: Live{ID: id, Number: number, Name: name, In: in, State: "ringing", Since: time.Now()}, start: time.Now(),
		id: id + "@ownbook", in: make(chan []byte, 25), out: make(chan []byte, 25), take: make(chan string, 1), ctx: ctx, end: end, ack: make(chan struct{}, 1)}, nil
}

func (c *call) hangup() { c.end() }

func (c *call) over() {
	c.mu.Lock()
	c.theyLeft = true
	c.mu.Unlock()
	c.end()
}

func (c *call) cancelled() {
	c.s.mu.Lock()
	ringing := c.live.State == "ringing"
	c.s.mu.Unlock()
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
	c.s.mu.Lock()
	defer c.s.mu.Unlock()
	c.live.State, c.live.Since = state, time.Now()
	if state == "talking" {
		c.talked = time.Now()
	}
}

// dial calls out.
func (c *call) dial() error {
	t := c.trunk
	c.from, c.target = "<"+t.me()+">;tag="+newTag(), "sip:"+c.live.Number+"@"+t.domain()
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
			return nil // hung up
		}
		return err
	}
	if a.code >= 300 {
		t.confirm(m, a)
		if c.ctx.Err() != nil {
			return nil
		}
		switch a.code {
		case 486, 600, 603:
			return errors.New("they are busy")
		case 404, 484, 604:
			return errors.New("that number doesn't exist. Try it with the country code")
		case 408, 480, 487:
			return errors.New("nobody answers")
		case 402, 403:
			return errors.New("your phone company doesn't allow this call. Check your balance and settings there")
		}
		return fmt.Errorf("the call didn't work: %s (%d)", clip(a.reason, 80), a.code)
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
		return err
	}
	defer c.bye()
	if c.ctx.Err() != nil {
		return nil
	}
	if err := c.line.answer(a.body); err != nil {
		return err
	}
	c.is("talking")
	c.carry(c.ctx)
	return nil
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
	c.s.mu.Lock()
	wait := time.Duration(c.s.state.Account.Seconds) * time.Second
	c.s.mu.Unlock()
	mail := wait > 0
	if !mail {
		wait = 90 * time.Second
	}
	state := "voicemail"
	select {
	case state = <-c.take:
	case <-time.After(wait):
		if !mail {
			return t.send(reply(480, "Temporarily Unavailable"))
		}
	case <-c.ctx.Done():
		// They gave up, or this person refused.
		return t.send(reply(487, "Request Terminated"))
	}
	c.is(state)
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
		return err
	}
	defer c.bye()
	if state == "voicemail" {
		c.voicemail()
	} else {
		c.carry(c.ctx)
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

// carry passes sound both ways, until the call ends.
func (c *call) carry(ctx context.Context) {
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	nothing := make([]byte, 2*Samples)
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			// Silence is sent too, as it keeps the way through the router open.
			piece := nothing
			select {
			case piece = <-c.out:
			default:
			}
			c.line.say(piece)
			if c.line.silent() > tooQuiet {
				c.end()
				return
			}
		case sound, ok := <-c.line.hear:
			if !ok {
				return
			}
			select {
			case c.in <- sound:
			default:
			}
		}
	}
}

// voicemail plays the greeting and a beep, and records.
func (c *call) voicemail() {
	hello, err := c.s.lock.Read(c.s.greeting(), voiceLabel)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		c.s.mu.Lock()
		c.s.problem = err.Error()
		c.s.mu.Unlock()
	}
	play := bytes.NewReader(append(append(make([]byte, 8000), hello...), beep()...))
	tick, end := time.NewTicker(20*time.Millisecond), time.NewTimer(maxRecord+time.Duration(len(hello)/16)*time.Millisecond)
	defer tick.Stop()
	defer end.Stop()
	for {
		select {
		case <-c.ctx.Done():
			return
		case <-end.C:
			return
		case <-tick.C:
			piece := make([]byte, 2*Samples)
			_, _ = play.Read(piece) // silence after the end
			c.line.say(piece)
			if c.line.silent() > tooQuiet {
				return
			}
		case sound, ok := <-c.line.hear:
			if !ok {
				return
			}
			if play.Len() == 0 {
				c.record = append(c.record, sound...)
			}
		}
	}
}

func beep() []byte {
	out := []byte{}
	for i := range 3200 {
		out = binary.LittleEndian.AppendUint16(out, uint16(int16(8000*math.Sin(2*math.Pi*1000*float64(i)/8000))))
	}
	return out
}

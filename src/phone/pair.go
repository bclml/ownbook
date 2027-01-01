package phone

import (
	"bytes"
	"errors"
	"strings"
	"sync"
	"time"
)

// pair is one end of a call within the box. What goes in here comes out at the
// other end, without any phone company.
type pair struct {
	hear  chan []byte
	keys  chan byte
	other *pair
	mu    sync.Mutex
	over  bool
}

func newPair() (a, b *pair) {
	a, b = &pair{hear: make(chan []byte, 25), keys: make(chan byte, 10)}, &pair{hear: make(chan []byte, 25), keys: make(chan byte, 10)}
	a.other, b.other = b, a
	return a, b
}

func (p *pair) say(samples []byte) {
	o := p.other
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.over {
		return
	}
	select {
	case o.hear <- bytes.Clone(samples):
	default: // old sound is useless
	}
}

func (p *pair) press(key byte) error {
	if !strings.Contains(toneKeys, string(key)) {
		return errors.New("that is not a key of a phone")
	}
	select {
	case p.other.keys <- key:
	default:
	}
	return nil
}

func (p *pair) heard() <-chan []byte  { return p.hear }
func (p *pair) pressed() <-chan byte  { return p.keys }
func (p *pair) silent() time.Duration { return 0 }

func (p *pair) close() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.over {
		p.over = true
		close(p.hear)
	}
}

// inside calls someone on the same box by their extension.
func (s *Service) inside(p Person, other *Service, me string) error {
	if p.ID == me {
		return errors.New("that is your own extension")
	}
	if other == nil {
		return errors.New(p.Name + " has to sign in on the box first")
	}
	var self Person
	for _, q := range s.Extensions() {
		if q.ID == me {
			self = q
		}
	}
	a, b := newPair()
	s.mu.Lock()
	if s.call != nil {
		s.mu.Unlock()
		return errors.New("you are in a call already")
	}
	from := s.newCall(p.Extension, p.Name, false, a)
	from.trunk = nil
	s.call, s.gone = from, make(chan struct{})
	s.mu.Unlock()
	other.mu.Lock()
	to := other.newCall(self.Extension, self.Name, true, b)
	to.trunk = nil
	other.mu.Unlock()
	// Each side ends when the other one does.
	to.picked = func() { from.is("talking") }
	s.work.Go(func() {
		defer to.hangup()
		defer s.ended(from, nil)
		from.talk(s)
	})
	other.work.Go(func() {
		defer from.hangup()
		defer other.ended(to, nil)
		wait := other.wait()
		if wait == 0 {
			wait = 25 * time.Second
		}
		if who := to.reach([]*Service{other}, wait, true); who != nil {
			to.picked()
			to.talk(who)
		} else if to.ctx.Err() == nil {
			to.picked()
			to.voicemail(other, "")
		}
	})
	return nil
}

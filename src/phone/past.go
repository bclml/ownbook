package phone

import (
	"cmp"
	"fmt"
	"os"
	"slices"
	"time"
)

// ended lets go of a call on this line.
func (s *Service) ended(c *call, err error) {
	c.hangup()
	c.far.close()
	s.detach(c)
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.lines, c.id)
	if c.trunk != nil {
		s.problem = ""
	}
	if err != nil {
		s.problem = err.Error()
	}
}

// attach lets a call ring or go on here, unless this person is in another one.
func (s *Service) attach(c *call) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.call != nil || s.ctx.Err() != nil {
		return s.call == c
	}
	s.call, s.gone = c, make(chan struct{})
	return true
}

func (s *Service) detach(c *call) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.call == c {
		s.call = nil
		close(s.gone)
	}
}

// wait is how long it rings here before voicemail answers.
func (s *Service) wait() time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()
	return time.Duration(s.state.Account.Seconds) * time.Second
}

// note writes a call into this person's history, with the message they left.
func (s *Service) note(c *call, talked time.Duration, record []byte) {
	l := c.look()
	p := Past{ID: l.ID, Number: l.Number, Name: l.Name, In: l.In, Start: c.start, Missed: l.In && talked == 0, Seconds: int(talked.Seconds()), About: l.About}
	s.mu.Lock()
	defer s.mu.Unlock()
	if slices.ContainsFunc(s.state.Past, func(o Past) bool { return o.ID == p.ID }) { // it came back to them
		p.ID = newTag()
	}
	var err error
	if len(record) > 8000 { // more than half a second
		if err = os.MkdirAll(s.dir, 0o700); err == nil {
			err = s.lock.Write(s.voice(p.ID), voiceLabel, record)
		}
		if p.Voice = err == nil; err != nil {
			err = fmt.Errorf("a message could not be kept: %w", err)
		}
	}
	s.state.Past = append([]Past{p}, s.state.Past...)
	for len(s.state.Past) > maxHistory {
		s.forget(len(s.state.Past) - 1)
	}
	if err = cmp.Or(err, s.save()); err != nil {
		s.problem = err.Error()
	}
	if d := s.desk; p.Voice && d.canWrite() {
		s.work.Go(func() { _ = s.ToText(s.ctx, p.ID, d.write) }) // there is a button to try again
	}
}

package phone

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"
)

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
	c := s.lines[m.get("call-id")]
	s.mu.Unlock()
	own := c != nil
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
	case "INFO":
		say(200, "OK")
		if own && c.line != nil {
			c.line.pressedIn(string(m.body)) // some companies tell of keys this way
		}
	case "OPTIONS", "NOTIFY", "UPDATE":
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
	menu := s.Menu()
	s.mu.Lock()
	// Several callers can be in the menu at once, or with different people.
	busy := len(s.lines) >= maxLines || s.call != nil && menu.Way == "" && menu.open(time.Now())
	var c *call
	l, err := (*line)(nil), error(nil)
	if !busy {
		if l, err = newLine(); err == nil {
			c = s.newCall(cmp.Or(number, "Unknown"), name, true, l)
			c.line, c.invite, c.id, c.trunk = l, m, m.get("call-id"), t
			s.lines[c.id], s.last = c, c.id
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

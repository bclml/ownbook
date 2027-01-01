package voice

import (
	"net"
	"sync"
	"time"

	"github.com/bclml/ownbook/src/talk"
)

// Visit is this person's place in a room, on this box or on a friend's.
type Visit struct {
	hear  chan []byte
	say   func([]byte)
	leave func()
	once  sync.Once
}

// Hear gives what arrives: see the kinds above. It closes when the room ends.
func (v *Visit) Hear() <-chan []byte { return v.hear }

// Say sends one piece of sound to the others.
func (v *Visit) Say(sound []byte) {
	if len(sound) > 0 && len(sound) < maxSound {
		v.say(sound)
	}
}

// Leave gives up the place.
func (v *Visit) Leave() { v.once.Do(v.leave) }

// EnterCall enters a call this person started, or one that is ringing.
func (s *Service) EnterCall(room string) (*Visit, error) {
	s.mu.Lock()
	host := s.me
	if call, ok := s.ringing[room]; ok {
		host = call.From
		delete(s.ringing, room)
	}
	s.mu.Unlock()
	return s.enter(host, hello{Room: room})
}

// EnterGroup enters a group's voice room. Host is who owns the group.
func (s *Service) EnterGroup(host talk.PersonID, group, channel string) (*Visit, error) {
	return s.enter(host, hello{Group: group, Channel: channel})
}

func (s *Service) enter(host talk.PersonID, h hello) (*Visit, error) {
	if host == s.me {
		seat, err := s.sit(h, s.me, s.name)
		if err != nil {
			return nil, err
		}
		return &Visit{hear: seat.out, say: func(b []byte) { s.spread(h, seat, b) }, leave: func() {
			s.stopRinging(h)
			s.stand(h, seat)
		}}, nil
	}
	conn, err := s.dial(host, h)
	if err != nil {
		return nil, err
	}
	v := &Visit{hear: make(chan []byte, queue), leave: func() { conn.Close() }}
	out := make(chan []byte, queue)
	v.say = func(b []byte) { offer(out, append([]byte{kindSound}, b...), false) }
	done := make(chan struct{})
	s.tasks.Go(func() { s.sendTo(conn, out, done) })
	s.tasks.Go(func() {
		defer close(v.hear)
		defer close(done)
		defer conn.Close()
		for {
			conn.SetReadDeadline(time.Now().Add(silence))
			piece, err := readPiece(conn)
			if err != nil {
				return
			}
			offer(v.hear, piece, piece[0] == kindPeople)
		}
	})
	return v, nil
}

func (s *Service) sendTo(conn net.Conn, out <-chan []byte, done <-chan struct{}) {
	defer conn.Close()
	alive := time.NewTicker(silence / 3)
	defer alive.Stop()
	for {
		piece := []byte{kindAlive}
		select {
		case <-done:
			return
		case <-s.ctx.Done():
			return
		case piece = <-out:
		case <-alive.C:
		}
		conn.SetWriteDeadline(time.Now().Add(silence))
		if writePiece(conn, piece) != nil {
			return
		}
	}
}

// stopRinging tells the others when the caller hangs up before they came.
func (s *Service) stopRinging(h hello) {
	if h.Group != "" {
		return
	}
	s.mu.Lock()
	absent := []talk.PersonID{}
	here := map[talk.PersonID]bool{}
	if r := s.rooms[h.key()]; r != nil {
		for _, o := range r.seats {
			here[o.ID] = true
		}
	}
	for who := range s.calls[h.Room] {
		if !here[who] {
			absent = append(absent, who)
		}
	}
	s.mu.Unlock()
	for _, who := range absent {
		s.tasks.Go(func() {
			if conn, err := s.dial(who, hello{Stop: true, Room: h.Room}); err == nil {
				conn.Close()
			}
		})
	}
}

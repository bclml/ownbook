package voice

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"time"

	"github.com/bclml/yourbook/src/talk"
)

// Visit is this person's place in a room, on this box or on a friend's.
type Visit struct {
	hear  chan []byte
	see   chan []byte
	say   func([]byte)
	show  func([]byte)
	leave func()
	once  sync.Once

	showing sync.Mutex
	part    uint16 // number of the next part of a picture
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
		return &Visit{hear: seat.out, see: seat.see, say: func(b []byte) { s.spread(h, seat, b) }, show: func(b []byte) { s.pictures(h, seat, b) }, leave: func() {
			s.stopRinging(h)
			s.stand(h, seat)
		}}, nil
	}
	conn, err := s.dial(host, h)
	if err != nil {
		return nil, err
	}
	v := &Visit{hear: make(chan []byte, queue), see: make(chan []byte, pictureQueue), leave: func() { conn.Close() }}
	out := make(chan []byte, queue)
	v.say = func(b []byte) { offer(out, append([]byte{kindSound}, b...), false) }
	pictures, sending := make(chan []byte, pictureQueue), gate{}
	v.show = func(b []byte) { sending.pass(pictures, append([]byte{kindPicture, 0}, b...)) }
	done := make(chan struct{})
	s.tasks.Go(func() {
		defer context.AfterFunc(s.ctx, func() { conn.Close() })()
		pump(conn, out, pictures, done)
	})
	s.tasks.Go(func() {
		defer close(v.hear)
		defer close(done)
		defer conn.Close()
		arriving := gate{}
		for {
			conn.SetReadDeadline(time.Now().Add(silence))
			piece, err := readPiece(conn)
			if err != nil {
				return
			}
			if piece[0] == kindPicture {
				if len(piece) > 2 && goodPart(piece[2:]) {
					arriving.pass(v.see, piece)
				}
				continue
			}
			offer(v.hear, piece, piece[0] == kindPeople)
		}
	})
	return v, nil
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

// inside lists who is in each voice room of a group on this box, by channel.
// Only members get an answer.
func (s *Service) inside(group string, who talk.PersonID) map[string][]Person {
	out := map[string][]Person{}
	prefix := hello{Group: group}.key()
	s.mu.Lock()
	for key, r := range s.rooms {
		if channel, ok := strings.CutPrefix(key, prefix); ok {
			for _, o := range r.seats {
				out[channel] = append(out[channel], o.Person)
			}
		}
	}
	s.mu.Unlock()
	for channel := range out { // asked after unlocking, as it has a lock of its own
		if !s.groups.Room(group, channel, who) {
			delete(out, channel)
		}
	}
	return out
}

// Inside asks the group's box who is in its voice rooms.
func (s *Service) Inside(host talk.PersonID, group string) (map[string][]Person, error) {
	if host == s.me {
		return s.inside(group, s.me), nil
	}
	conn, err := s.dial(host, hello{Group: group, Look: true})
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	data, err := readPiece(conn)
	if err != nil {
		return nil, err
	}
	var out map[string][]Person
	err = json.Unmarshal(data, &out)
	return out, err
}

// Package voice carries sound and pictures between boxes, for calls and for
// groups' voice rooms.
//
// Every room is on one box, its host: the caller's box for a call, and the
// group owner's box for a group. The others send their sound there, and the
// host passes it on. The browser makes and plays the sound (Opus); boxes only
// carry it, and never record it. Between boxes it is encrypted like everything
// else, but the host's box could listen in, as it takes part in the room.
//
// Old sound is useless, so when a connection can't keep up, sound is dropped
// instead of saved for later.
package voice

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net"
	"net/netip"
	"slices"
	"sync"
	"time"

	"github.com/bclml/yourbook/src/identity"
	"github.com/bclml/yourbook/src/mesh"
	"github.com/bclml/yourbook/src/share"
	"github.com/bclml/yourbook/src/talk"
)

const (
	boxNumber = 1
	maxSeats  = 25
	maxSound  = 1500 // one piece of sound
	maxNote   = 16 << 10
	queue     = 25 // pieces waiting for a slow listener, about a second
	silence   = 30 * time.Second
	ringFor   = 45 * time.Second

	kindPeople = 0 // JSON list of Person
	kindSound  = 1 // seat number, then Opus
	kindAlive  = 2
	kindNobody = 3 // the call was declined, or nobody answered
)

// Person is someone in a room.
type Person struct {
	Seat int           `json:"seat"`
	ID   talk.PersonID `json:"id"`
	Name string        `json:"name"`
}

// Call is someone ringing.
type Call struct {
	From talk.PersonID `json:"from"`
	Room string        `json:"room"`
	At   time.Time     `json:"at"`
}

// Rooms says who may enter a group's room, and what they are called.
type Rooms interface {
	Room(group, channel string, who talk.PersonID) bool
	NameIn(group string, who talk.PersonID) string
}

// hello is the first thing a box says on a connection.
type hello struct {
	Ring    bool   `json:"ring,omitempty"` // Room is a call, please come
	Look    bool   `json:"look,omitempty"` // who is in the rooms of Group
	Stop    bool   `json:"stop,omitempty"` // no longer ringing, or declined
	Room    string `json:"room,omitempty"`
	Group   string `json:"group,omitempty"`
	Channel string `json:"channel,omitempty"`
}

func (h hello) key() string {
	if h.Group != "" {
		return "group:" + h.Group + ":" + h.Channel
	}
	return "call:" + h.Room
}

// Service is one person's voice.
type Service struct {
	node   *mesh.Node
	me     talk.PersonID
	name   string
	groups Rooms
	doors  []net.Listener
	ctx    context.Context
	stop   context.CancelFunc
	tasks  sync.WaitGroup

	mu      sync.Mutex
	rooms   map[string]*room                  // on this box
	calls   map[string]map[talk.PersonID]bool // who may enter each call on this box
	missed  func(talk.PersonID)
	ringing map[string]Call // for this person, by room
}

type room struct{ seats []*seat }

type seat struct {
	Person
	out     chan []byte
	see     chan []byte // pictures
	gate    gate
	showing bool
}

// Open starts answering friends' boxes.
// Missed is called for each call that stopped ringing unanswered.
func Open(node *mesh.Node, groups Rooms, missed func(talk.PersonID)) (*Service, error) {
	fp, err := node.Owner().Fingerprint()
	if err != nil {
		return nil, err
	}
	s := &Service{
		node: node, me: talk.PersonID(fp), name: node.Owner().Name(), groups: groups, missed: missed,
		rooms: map[string]*room{}, calls: map[string]map[talk.PersonID]bool{}, ringing: map[string]Call{},
	}
	s.ctx, s.stop = context.WithCancel(context.Background())
	for _, f := range []share.Feature{share.Calls, share.GroupVoice} {
		l, err := node.Listen(f)
		if err != nil {
			return nil, errors.Join(err, s.Close())
		}
		s.doors = append(s.doors, l)
		s.tasks.Go(func() { s.answer(l, f) })
	}
	return s, nil
}

// Close ends everything.
func (s *Service) Close() error {
	s.stop()
	var errs []error
	for _, l := range s.doors {
		errs = append(errs, l.Close())
	}
	s.tasks.Wait()
	return errors.Join(errs...)
}

func (s *Service) answer(l net.Listener, f share.Feature) {
	for {
		c, err := l.Accept()
		if err != nil {
			return
		}
		s.tasks.Go(func() {
			defer c.Close()
			defer context.AfterFunc(s.ctx, func() { c.Close() })()
			at, err := netip.ParseAddrPort(c.RemoteAddr().String())
			if err != nil {
				return
			}
			friend, ok := s.node.FriendAt(at.Addr(), f)
			fp, err := friend.Fingerprint()
			if !ok || err != nil {
				return
			}
			s.visitor(c, f, talk.PersonID(fp), friend.Name())
		})
	}
}

// visitor serves one connection from a friend's box.
func (s *Service) visitor(c net.Conn, f share.Feature, who talk.PersonID, name string) {
	c.SetReadDeadline(time.Now().Add(silence))
	first, err := readPiece(c)
	var h hello
	if err != nil || json.Unmarshal(first, &h) != nil || len(h.Room) > 64 {
		return
	}
	// Each door is only for its own kind of room.
	if (h.Group != "") != (f == share.GroupVoice) {
		return
	}
	if h.Ring || h.Stop {
		s.mu.Lock()
		defer s.mu.Unlock()
		if h.Stop {
			if call, ok := s.ringing[h.Room]; ok && call.From == who {
				delete(s.ringing, h.Room)
				s.tasks.Go(func() { s.missed(who) })
			}
			if s.calls[h.Room][who] { // they declined
				delete(s.calls[h.Room], who)
				if r := s.rooms[h.key()]; r != nil {
					for _, o := range r.seats {
						offer(o.out, []byte{kindNobody}, true)
					}
				}
			}
		} else if h.Room != "" && s.mayRing(h.Room, who) {
			s.ringing[h.Room] = Call{From: who, Room: h.Room, At: time.Now()}
			time.AfterFunc(ringFor, func() { s.unanswered(h.Room) })
		}
		return
	}
	if h.Look {
		if data, err := json.Marshal(s.inside(h.Group, who)); err == nil && len(data) <= maxNote {
			c.SetWriteDeadline(time.Now().Add(silence))
			writePiece(c, data)
		}
		return
	}
	seat, err := s.sit(h, who, name)
	if err != nil {
		return
	}
	defer s.stand(h, seat)
	s.tasks.Go(func() { pump(c, seat.out, seat.see, s.ctx.Done()) })
	for {
		c.SetReadDeadline(time.Now().Add(silence))
		piece, err := readPiece(c)
		if err != nil {
			return
		}
		if len(piece) > 1 && piece[0] == kindSound && len(piece) <= maxSound {
			s.spread(h, seat, piece[1:])
		}
		if len(piece) > 2 && piece[0] == kindPicture {
			s.pictures(h, seat, piece[2:]) // the seat in it is ours to say
		}
	}
}

// mayRing keeps one friend from taking over another's call, or from ringing so
// often that nobody else gets through. The caller holds mu.
func (s *Service) mayRing(room string, who talk.PersonID) bool {
	if _, already := s.ringing[room]; already {
		return false
	}
	theirs := 0
	for _, call := range s.ringing {
		if call.From == who {
			theirs++
		}
	}
	return theirs < 3 && len(s.ringing) < 100
}

// sit puts someone in a room on this box.
func (s *Service) sit(h hello, who talk.PersonID, name string) (*seat, error) {
	if h.Group != "" {
		// Asked before locking, as it has a lock of its own.
		if !s.groups.Room(h.Group, h.Channel, who) {
			return nil, errors.New("you can't enter that room")
		}
		if n := s.groups.NameIn(h.Group, who); n != "" {
			name = n
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if h.Group == "" && !s.calls[h.Room][who] {
		return nil, errors.New("that call has ended")
	}
	r := s.rooms[h.key()]
	if r == nil {
		r = &room{}
		s.rooms[h.key()] = r
	}
	if len(r.seats) >= maxSeats {
		return nil, errors.New("that room is full")
	}
	n := 0
	for slices.ContainsFunc(r.seats, func(o *seat) bool { return o.Seat == n }) {
		n++
	}
	mine := &seat{Person: Person{n, who, name}, out: make(chan []byte, queue), see: make(chan []byte, pictureQueue), gate: gate{}}
	for _, o := range r.seats {
		delete(o.gate, byte(n))
	}
	r.seats = append(r.seats, mine)
	s.tell(r)
	return mine, nil
}

func (s *Service) stand(h hello, gone *seat) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r := s.rooms[h.key()]
	if r == nil || !slices.Contains(r.seats, gone) {
		return
	}
	r.seats = slices.DeleteFunc(r.seats, func(o *seat) bool { return o == gone })
	close(gone.out)
	if len(r.seats) == 0 {
		delete(s.rooms, h.key())
		if h.Group == "" {
			delete(s.calls, h.Room)
		}
		return
	}
	s.tell(r)
}

// tell sends everyone in a room the list of who is there. The caller holds mu.
func (s *Service) tell(r *room) {
	if r == nil {
		return
	}
	list := []Person{}
	for _, o := range r.seats {
		list = append(list, o.Person)
	}
	data, err := json.Marshal(list)
	if err != nil {
		return
	}
	for _, o := range r.seats {
		offer(o.out, append([]byte{kindPeople}, data...), true)
	}
}

// offer hands over a piece, and makes room for an important one.
func offer(to chan []byte, piece []byte, important bool) {
	for {
		select {
		case to <- piece:
			return
		default:
		}
		if !important {
			return
		}
		select {
		case <-to:
		default:
		}
	}
}

// spread passes sound on to everyone else in the room.
func (s *Service) spread(h hello, from *seat, sound []byte) {
	piece := append([]byte{kindSound, byte(from.Seat)}, sound...)
	s.mu.Lock()
	defer s.mu.Unlock()
	if r := s.rooms[h.key()]; r != nil {
		for _, o := range r.seats {
			if o != from {
				offer(o.out, piece, false)
			}
		}
	}
}

func readPiece(r io.Reader) ([]byte, error) {
	var size [2]byte
	if _, err := io.ReadFull(r, size[:]); err != nil {
		return nil, err
	}
	n := binary.BigEndian.Uint16(size[:])
	if n == 0 || n > maxNote {
		return nil, errors.New("bad size")
	}
	out := make([]byte, n)
	_, err := io.ReadFull(r, out)
	return out, err
}

func writePiece(w io.Writer, piece []byte) error {
	out := binary.BigEndian.AppendUint16(make([]byte, 0, len(piece)+2), uint16(len(piece)))
	_, err := w.Write(append(out, piece...))
	return err
}

func (s *Service) friend(id talk.PersonID) (identity.Contact, error) {
	for _, c := range s.node.Friends() {
		if fp, err := c.Fingerprint(); err == nil && talk.PersonID(fp) == id {
			return c, nil
		}
	}
	return identity.Contact{}, errors.New("you are not friends")
}

func (s *Service) dial(to talk.PersonID, h hello) (net.Conn, error) {
	c, err := s.friend(to)
	if err != nil {
		return nil, err
	}
	f := share.Calls
	if h.Group != "" {
		f = share.GroupVoice
	}
	ctx, cancel := context.WithTimeout(s.ctx, 10*time.Second)
	defer cancel()
	conn, err := s.node.Dial(ctx, c.DeviceAddress(boxNumber), f)
	if err != nil {
		return nil, errors.New(c.Name() + "'s box can't be reached right now")
	}
	first, err := json.Marshal(h)
	if err == nil {
		conn.SetWriteDeadline(time.Now().Add(silence))
		err = writePiece(conn, first)
	}
	if err != nil {
		return nil, errors.Join(err, conn.Close())
	}
	return conn, nil
}

// Ring calls a friend, and returns the room to enter.
func (s *Service) Ring(to talk.PersonID) (string, error) {
	h := hello{Ring: true, Room: rand.Text()}
	s.mu.Lock()
	s.calls[h.Room] = map[talk.PersonID]bool{s.me: true, to: true}
	s.mu.Unlock()
	conn, err := s.dial(to, h)
	if err != nil {
		s.mu.Lock()
		delete(s.calls, h.Room)
		s.mu.Unlock()
		return "", err
	}
	return h.Room, conn.Close()
}

// Decline stops a call from ringing, and tells the caller.
func (s *Service) Decline(room string) error {
	s.mu.Lock()
	call, ok := s.ringing[room]
	delete(s.ringing, room)
	s.mu.Unlock()
	if !ok {
		return nil
	}
	conn, err := s.dial(call.From, hello{Stop: true, Room: room})
	if err != nil {
		return nil // they will see that nobody came
	}
	return conn.Close()
}

// Ringing lists who is calling now.
func (s *Service) Ringing() []Call {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.AppendSeq([]Call{}, maps.Values(s.ringing))
}

func (s *Service) unanswered(room string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if call, ok := s.ringing[room]; ok && s.ctx.Err() == nil {
		delete(s.ringing, room)
		s.tasks.Go(func() {
			s.missed(call.From)
			// Tell the caller, who can then leave a voice message.
			if conn, err := s.dial(call.From, hello{Stop: true, Room: room}); err == nil {
				conn.Close()
			}
		})
	}
}

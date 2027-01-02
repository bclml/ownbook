package neighbour

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"time"
	"unicode/utf8"

	"golang.org/x/crypto/blake2b"
)

// What HopCell's home radio and a box say to each other: two bytes with the
// length, a step, and what goes with it. See core/src/home.cpp in HopCell.
const (
	stepSorry   = 5 // 1 full, 2 off, 3 wrong code
	stepBox     = 6
	stepList    = 7
	stepCarry   = 8
	stepFriends = 9 // 1 to add a neighbour, 0 to remove one, and their radio

	kindCall = 2 // goes first, and has a small share of its own
	kindRest = 3

	longest    = 1501 // a step and its body
	maxPacket  = 1336 // what one HaLow frame has room for
	version    = 1
	quietAfter = 35 * time.Second // the radio says something every 10 seconds
	// A radio takes 120 frames a second from a box. This keeps room for calls.
	restPerSecond = 80
)

func frame(step byte, body ...[]byte) []byte {
	out := []byte{0, 0, step}
	for _, b := range body {
		out = append(out, b...)
	}
	binary.BigEndian.PutUint16(out, uint16(len(out)-2))
	return out
}

func readFrame(r io.Reader) (step byte, body []byte, err error) {
	head := make([]byte, 2)
	if _, err = io.ReadFull(r, head); err != nil {
		return 0, nil, err
	}
	n := binary.BigEndian.Uint16(head)
	if n == 0 || n > longest {
		return 0, nil, errors.New("that isn't a HopCell radio")
	}
	body = make([]byte, n)
	_, err = io.ReadFull(r, body)
	return body[0], body[1:], err
}

// prove shows that the box has the code, without sending it.
func prove(code string, challenge []byte) []byte {
	key := blake2b.Sum256(append([]byte("HopCell neighbour code\x00"), code...))
	sum, err := blake2b.New256(key[:])
	if err != nil {
		panic(err) // only for a key that is too long
	}
	sum.Write([]byte("HopCell box\x00"))
	sum.Write(challenge)
	return sum.Sum(nil)
}

func sorry(body []byte) error {
	if len(body) > 0 {
		switch body[0] {
		case 1:
			return errFull
		case 2:
			return errOff
		case 3:
			return errCode
		}
	}
	return errors.New("the radio closed the connection")
}

// talk connects to one radio, and returns why it ended.
func (l *Link) talk(ctx context.Context, at, code string) error {
	conn, err := (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, "tcp", at)
	if err != nil {
		return errNone
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer context.AfterFunc(ctx, func() { conn.Close() })()
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(10 * time.Second))
	if _, err = conn.Write(frame(stepBox, []byte{version})); err != nil {
		return errNone
	}
	in := bufio.NewReader(conn)
	step, body, err := readFrame(in)
	switch {
	case err != nil:
		return errOld // one from before this hangs up on a step it doesn't know
	case step == stepSorry:
		return sorry(body)
	case step != stepBox || len(body) != 17:
		return errOld
	}
	if _, err = conn.Write(frame(stepBox, []byte{version}, prove(code, body[1:]))); err != nil {
		return errNone
	}
	written := make(chan struct{})
	defer func() { conn.Close(); cancel(); <-written; l.gone() }()
	started := false
	still := make(chan struct{}, 1)
	go func() {
		defer close(written)
		defer conn.Close()
		l.write(ctx, conn, still)
	}()
	for {
		conn.SetReadDeadline(time.Now().Add(quietAfter))
		step, body, err := readFrame(in)
		if err != nil {
			if !started {
				return errCode
			}
			return errors.New("the radio stopped answering. YourBook keeps trying")
		}
		switch step {
		case stepSorry:
			return sorry(body)
		case stepList:
			started = true
			l.learn(code, body)
			select {
			case still <- struct{}{}:
			default:
			}
		case stepCarry:
			if started {
				l.arrived(body)
			}
		}
	}
}

// write sends what waits. Calls go first.
func (l *Link) write(ctx context.Context, conn net.Conn, still <-chan struct{}) {
	// What was left from before is too old to be of use.
	for len(l.calls) > 0 {
		<-l.calls
	}
	for len(l.rest) > 0 {
		<-l.rest
	}
	send := func(f []byte) bool {
		conn.SetWriteDeadline(time.Now().Add(20 * time.Second))
		_, err := conn.Write(f)
		return err == nil
	}
	pace := time.NewTicker(time.Second / restPerSecond)
	defer pace.Stop()
	for {
		rest := l.rest
		select {
		case <-pace.C:
		default:
			rest = nil // not yet
		}
		ok := true
		select {
		case f := <-l.calls:
			ok = send(f)
		default:
			select {
			case <-ctx.Done():
				return
			case <-still:
				ok = send(frame(stepBox, []byte{version}))
			case f := <-l.calls:
				ok = send(f)
			case f := <-rest:
				ok = send(f)
			case <-time.After(time.Second / restPerSecond):
			}
		}
		if !ok {
			return
		}
	}
}

// learn reads who the neighbours are, and how they are.
func (l *Link) learn(code string, body []byte) {
	if len(body) < 17 {
		return
	}
	tower, own, rest := body[0] == 1, id(body[1:17]), body[17:]
	friends := l.friendRadios() // before the lock: it asks the boxes
	found, met := map[id]Person{}, false
	for len(rest) >= 18 {
		who, state, n := id(rest[:16]), int(rest[16]), int(rest[17])
		if rest = rest[18:]; n > len(rest) {
			return
		}
		name := string(rest[:n])
		if rest = rest[n:]; !utf8.ValidString(name) {
			name = ""
		}
		found[who] = Person{name, state}
	}
	l.mu.Lock()
	if l.file.Code != code { // the settings just changed
		l.mu.Unlock()
		return
	}
	l.state = State{On: true, Tower: tower}
	for _, f := range l.agree(own, friends, found) {
		select {
		case l.rest <- f:
		default: // with the next list
		}
	}
	for who, p := range l.people {
		if _, ok := found[who]; !ok {
			p.close() // the owner removed them
			delete(l.people, who)
		}
	}
	for who, f := range found {
		p := l.people[who]
		if p == nil {
			p = &person{id: who, doors: map[uint16]*door{}}
			l.people[who] = p
		}
		met = met || f.State == Ready && p.state != Ready
		p.name, p.state, p.listed = f.Name, f.State, true
	}
	l.mu.Unlock()
	if met {
		l.hub.Call() // a friend may be there now
	}
}

// gone forgets how everyone is. Their doors stay, so that they have the same
// address when the radio is back.
func (l *Link) gone() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.state.On = false
	for _, p := range l.people {
		p.state = Silent
	}
}

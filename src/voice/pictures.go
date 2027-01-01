package voice

import (
	"encoding/binary"
	"net"
	"time"
)

// A camera or a shared screen travels beside the sound, on the same
// connection. Pictures are big, so each is cut into parts that leave room for
// sound in between, and they have their own, shorter queue.
//
// Most pictures only hold what changed since the one before. So once a part is
// dropped for a slow listener, everything from that sender is useless until the
// next whole picture, and is dropped too. Senders make a whole one every few
// seconds.
//
// A part is: flags, a number that counts up by one, then the data.

const (
	kindPicture = 4 // from a host: seat number, then the part

	flagWhole = 1 // part of a picture that needs no other
	flagFirst = 2
	flagLast  = 4
	flagOver  = 8 // no more pictures

	partSize     = 8 << 10
	partHeader   = 3
	maxPicture   = 1 << 20
	pictureQueue = 2 * maxPicture / partSize
	maxShowing   = 4 // people who show something at once, in one room
)

// Show sends one encoded picture to the others. An empty one means the end.
func (v *Visit) Show(whole bool, picture []byte) {
	if len(picture) > maxPicture {
		return
	}
	v.showing.Lock()
	defer v.showing.Unlock()
	flags := byte(flagFirst)
	if whole {
		flags |= flagWhole
	}
	if len(picture) == 0 {
		flags |= flagOver
	}
	for {
		n := min(partSize, len(picture))
		if n == len(picture) {
			flags |= flagLast
		}
		part := binary.BigEndian.AppendUint16([]byte{flags}, v.part)
		v.part++
		v.show(append(part, picture[:n]...))
		if picture = picture[n:]; len(picture) == 0 {
			return
		}
		flags &^= flagFirst
	}
}

// See gives the pictures that arrive, apart from the sound.
func (v *Visit) See() <-chan []byte { return v.see }

func goodPart(part []byte) bool {
	return len(part) >= partHeader && len(part) <= partHeader+partSize
}

// gate decides which parts a slow listener still gets, per sender.
type gate map[byte]bool // true: waits for the next whole picture

// pass offers a part, seat number first after its kind.
func (g gate) pass(to chan []byte, piece []byte) {
	from, flags := piece[1], piece[2]
	if flags&flagOver != 0 {
		offer(to, piece, true)
		g[from] = true
		return
	}
	waits, known := g[from]
	if flags&flagWhole != 0 && flags&flagFirst != 0 {
		waits, known = false, true
	}
	if !known || waits {
		return
	}
	select {
	case to <- piece:
		g[from] = false
	default:
		g[from] = true
	}
}

// pictures passes a part on to everyone else in the room.
func (s *Service) pictures(h hello, from *seat, part []byte) {
	if !goodPart(part) {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	r := s.rooms[h.key()]
	if r == nil {
		return
	}
	over := part[0]&flagOver != 0
	if !from.showing && !over {
		n := 0
		for _, o := range r.seats {
			if o.showing {
				n++
			}
		}
		if n >= maxShowing {
			return
		}
	}
	from.showing = !over
	piece := append([]byte{kindPicture, byte(from.Seat)}, part...)
	for _, o := range r.seats {
		if o != from {
			o.gate.pass(o.see, piece)
		}
	}
}

// next takes what to send, sound before pictures.
func next(sound, pictures <-chan []byte, alive <-chan time.Time, stop <-chan struct{}) ([]byte, bool) {
	select {
	case p, ok := <-sound:
		return p, ok
	default:
	}
	select {
	case p, ok := <-sound:
		return p, ok
	case p := <-pictures:
		return p, true
	case <-alive:
		return []byte{kindAlive}, true
	case <-stop:
		return nil, false
	}
}

// pump writes to a connection until it, or the room, ends.
func pump(c net.Conn, sound, pictures <-chan []byte, stop <-chan struct{}) {
	defer c.Close()
	alive := time.NewTicker(silence / 3)
	defer alive.Stop()
	for {
		piece, ok := next(sound, pictures, alive.C, stop)
		if !ok {
			return
		}
		c.SetWriteDeadline(time.Now().Add(silence))
		if writePiece(c, piece) != nil {
			return
		}
	}
}

package neighbour

import (
	"encoding/binary"
	"errors"
	"net"
	"net/netip"
	"slices"
	"time"

	"github.com/bclml/yourbook/src/near"
)

// Several people can share a box, and each of them listens on a port of their
// own. So what goes over the radio starts with two ports, from and to, and then
// the packet. Nebula's packets are at most 1332 bytes, which just fits.
//
// Calls of package near are between port 4756 and itself.

const (
	ports     = 4
	maxDoors  = 32  // for each neighbour
	smallCall = 500 // sound fits in this, and big copies don't
	maxShouts = 10  // a second, from each neighbour
)

var here = netip.AddrFrom4([4]byte{127, 0, 0, 1})

// person is a neighbour, and a door for each person on their box.
type person struct {
	id     id
	name   string
	state  int
	listed bool
	doors  map[uint16]*door // by the port on their side

	second time.Time
	shouts int
}

func (p *person) close() {
	for _, d := range p.doors {
		d.conn.Close()
	}
	p.doors = map[uint16]*door{}
}

// door is an address on this computer that stands for one on a neighbour's box.
// Only this computer can reach it.
type door struct {
	conn *net.UDPConn
	at   netip.AddrPort
}

// busy remembers for a moment whether someone is on a call.
type busy struct {
	yes bool
	at  time.Time
}

// door finds or makes the door to a port of a neighbour. The caller holds the
// lock.
func (l *Link) door(p *person, port uint16) *door {
	if d := p.doors[port]; d != nil {
		return d
	}
	if l.closed || len(p.doors) >= maxDoors || port == 0 || port == near.Port {
		return nil
	}
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: here.AsSlice()})
	if err != nil {
		l.log.Warn("could not open a door to a neighbour", "error", err)
		return nil
	}
	local := conn.LocalAddr().(*net.UDPAddr)
	d := &door{conn, netip.AddrPortFrom(here, uint16(local.Port))}
	p.doors[port] = d
	l.work.Go(func() { l.serve(p.id, port, conn) })
	return d
}

// serve sends what this box says to one door over the radio.
func (l *Link) serve(who id, port uint16, conn *net.UDPConn) {
	buf := make([]byte, maxPacket+1)
	for {
		n, from, err := conn.ReadFromUDPAddrPort(buf[ports:])
		if errors.Is(err, net.ErrClosed) {
			return
		}
		if err != nil {
			time.Sleep(20 * time.Millisecond) // too long, or Windows reports a closed port
			continue
		}
		// A longer one doesn't fit, such as one that is passed on for a third
		// person. And other programs on this computer have no business here.
		if n+ports > maxPacket || from.Addr().Unmap() != here || !l.ours(from.Port()) {
			continue
		}
		binary.BigEndian.PutUint16(buf, from.Port())
		binary.BigEndian.PutUint16(buf[2:], port)
		kind := byte(kindRest)
		if n <= smallCall && l.onCall(from.Port()) {
			kind = kindCall
		}
		l.give(who, kind, buf[:ports+n])
	}
}

// give hands a packet to the radio, if the neighbour is there. When too much
// waits it is dropped, and the boxes slow down by themselves.
func (l *Link) give(who id, kind byte, packet []byte) {
	l.mu.Lock()
	p := l.people[who]
	ready := p != nil && p.state == Ready
	l.mu.Unlock()
	if !ready {
		return
	}
	queue := l.rest
	if kind == kindCall {
		queue = l.calls
	}
	select {
	case queue <- frame(stepCarry, who[:], []byte{kind}, packet):
	default:
	}
}

// ours reports whether someone here listens on a port, and may use the radio.
func (l *Link) ours(port uint16) bool {
	return slices.ContainsFunc(l.hub.People(), func(w near.Who) bool { return w.Port == port && !w.Helps })
}

// onCall reports whether the person with this port is on a call.
func (l *Link) onCall(port uint16) bool {
	l.mu.Lock()
	b := l.busy[port]
	l.mu.Unlock()
	if time.Since(b.at) < time.Second/2 {
		return b.yes
	}
	b = busy{at: time.Now()}
	for _, w := range l.hub.People() {
		if w.Port == port && w.OnCall != nil {
			b.yes = w.OnCall()
		}
	}
	l.mu.Lock()
	l.busy[port] = b
	l.mu.Unlock()
	return b.yes
}

// callOut asks every neighbour whether a friend lives there.
func (l *Link) callOut(w near.Who, packet []byte) {
	if w.Helps {
		return
	}
	l.mu.Lock()
	to := []id{}
	for who, p := range l.people {
		if p.state == Ready {
			to = append(to, who)
		}
	}
	l.mu.Unlock()
	for _, who := range to {
		l.shout(who, packet)
	}
}

func (l *Link) shout(who id, packet []byte) {
	head := binary.BigEndian.AppendUint16(nil, near.Port)
	l.give(who, kindRest, append(binary.BigEndian.AppendUint16(head, near.Port), packet...))
}

// arrived takes what a neighbour's box sent. Nothing in it is trusted: it only
// gets to where a friend on the same Wi-Fi could send it too.
func (l *Link) arrived(body []byte) {
	if len(body) <= 17+ports {
		return
	}
	who, packet := id(body[:16]), body[17:]
	from, to := binary.BigEndian.Uint16(packet), binary.BigEndian.Uint16(packet[2:])
	packet = packet[ports:]
	if to == near.Port {
		if l.mayShout(who) {
			l.hub.Heard(packet, func(answer []byte) { l.shout(who, answer) }, func(port uint16) netip.AddrPort {
				l.mu.Lock()
				defer l.mu.Unlock()
				if p := l.people[who]; p != nil {
					if d := l.door(p, port); d != nil {
						return d.at
					}
				}
				return netip.AddrPort{}
			})
		}
		return
	}
	// Otherwise a neighbour could reach every program on this computer.
	if !l.ours(to) {
		return
	}
	l.mu.Lock()
	var d *door
	if p := l.people[who]; p != nil {
		d = l.door(p, from)
	}
	l.mu.Unlock()
	if d != nil {
		d.conn.WriteToUDPAddrPort(packet, netip.AddrPortFrom(here, to))
	}
}

func (l *Link) mayShout(who id) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	p := l.people[who]
	if p == nil {
		return false
	}
	if time.Since(p.second) > time.Second {
		p.second, p.shouts = time.Now(), 0
	}
	p.shouts++
	return p.shouts <= maxShouts
}

package meshcore

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"time"
	"unicode/utf8"
)

const (
	ackDelay      = 200 * time.Millisecond // others do the same, so that the air is free again
	pathDelay     = 500 * time.Millisecond
	textStartsAt  = 5
	maxAckWaiting = 200
)

// tick is called every second, and when something changed. It gives back what
// has to be sent now. Nothing is asked of the hub here, except under home.
func (n *Node) tick(now time.Time, onAir bool) (out []outgoing) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.state.Name == "" {
		return nil
	}
	if now.Sub(n.state.Hello) > helloEvery && (onAir || n.state.Hello.IsZero()) {
		p := flooding(kindAdvert, introduce(n.state.Seed, n.stamp(), n.state.Name))
		// Without a radio the others on the box still hear it. The radio's turn
		// comes as soon as there is one.
		out = append(out, outgoing{from: n, packet: p, rank: rankHello, done: func(flew bool, _ time.Duration) {
			if !flew {
				n.forgetHello()
			}
		}})
		n.state.Hello, n.dirty = now, true
	}
	for _, l := range n.state.Lines {
		if !l.Mine || n.flown[l.ID] || l.State != Waiting && l.State != Sent {
			continue
		}
		c := n.contact(l.Chat)
		if c == nil { // a channel, where nobody answers
			ch := n.channel(l.Chat)
			if l.State == Waiting && ch != nil && (onAir || now.Sub(l.At) < 2*time.Second) {
				body := seal(ch.secret(), textOf(l.Stamp, 0, n.state.Name+": "+l.Text))
				out = append(out, n.fly(l, flooding(kindGroupText, append([]byte{ch.hash()}, body...))))
			}
			continue
		}
		if l.State == Sent && now.Before(n.until[l.ID]) {
			continue
		}
		if l.Tries >= maxTries || now.Sub(l.At) > keepTrying {
			l.State, n.dirty = Lost, true
			continue
		}
		if !onAir && !n.home(c) {
			l.State = Waiting
			continue
		}
		out = append(out, n.try(l, c))
	}
	if n.dirty && now.Second()%20 == 0 {
		_ = n.save() // the next one tries again
	}
	return out
}

// forgetHello makes the next tick with a radio introduce this person.
func (n *Node) forgetHello() {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.state.Hello = time.Now().Add(-helloEvery + time.Second)
}

// try sends a line once more.
func (n *Node) try(l *Line, c *Contact) outgoing {
	if l.Tries >= maxTries/2 {
		c.PathLen, c.Path = noPath, nil // the known way doesn't work any more
	}
	plain := textOf(l.Stamp, l.Tries, l.Text)
	if len(n.acks) > maxAckWaiting {
		clear(n.acks)
	}
	n.acks[ackOf(plain, n.public())] = l.ID
	l.Tries++
	return n.fly(l, n.to(c, kindText, plain))
}

// to locks something for one contact and picks the way to them.
func (n *Node) to(c *Contact, kind byte, plain []byte) packet {
	payload := append([]byte{c.key[0], n.public()[0]}, seal(c.secret, plain)...)
	if c.PathLen == noPath || kind == kindPath {
		return flooding(kind, payload)
	}
	return along(c.PathLen, c.Path, kind, payload)
}

// fly sends a line, and starts waiting for the answer once it is in the air.
func (n *Node) fly(l *Line, p packet) outgoing {
	n.flown[l.ID] = true
	id := l.ID
	return outgoing{from: n, packet: p, rank: rankText, done: func(flew bool, patience time.Duration) {
		n.mu.Lock()
		defer n.mu.Unlock()
		delete(n.flown, id)
		l := n.line(id)
		if l == nil || l.State == Delivered {
			return
		}
		if !flew { // the radio is gone, which is no reason to give up
			l.State, l.Tries = Waiting, max(0, l.Tries-1)
			return
		}
		l.State = Sent
		n.until[id], n.dirty = time.Now().Add(patience), true
		_ = n.save()
	}}
}

// hear handles a packet that came from the radio, or from someone else on the
// box. Mine means it was for this person alone, so nobody else needs it.
func (n *Node) hear(p packet) (mine bool, out []outgoing) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.state.Name == "" {
		return false, nil
	}
	switch p.kind {
	case kindAdvert:
		n.meet(p.payload)
	case kindGroupText:
		n.hearChannel(p.payload)
	case kindAck:
		return n.hearAck(p.payload), nil
	case kindMultipart: // the same answer, sent more than once
		return len(p.payload) > 4 && p.payload[0]&15 == kindAck && n.hearAck(p.payload[1:]), nil
	case kindText, kindPath:
		if len(p.payload) < 4 || p.payload[0] != n.public()[0] {
			return false, nil
		}
		for _, c := range n.state.Contacts {
			if c.key[0] != p.payload[1] {
				continue
			}
			plain, ok := unseal(c.secret, p.payload[2:])
			if !ok {
				continue
			}
			if c.Blocked || n.young && !n.home(c) {
				return true, nil
			}
			if p.kind == kindText {
				return true, n.hearText(c, p, plain)
			}
			return true, n.hearPath(c, p, plain)
		}
	}
	return false, nil
}

// meet adds someone to the list, or updates them.
func (n *Node) meet(data []byte) {
	a, ok := readAdvert(data)
	if !ok || a.kind != chatNode || bytes.Equal(a.key, n.public()) {
		return // repeaters and sensors don't chat
	}
	c := n.contact(hex.EncodeToString(a.key))
	if c == nil {
		c = &Contact{ID: hex.EncodeToString(a.key), PathLen: noPath}
		if !n.know(c) {
			return
		}
		n.makeRoom()
		n.state.Contacts = append(n.state.Contacts, c)
	} else if a.at <= c.Advert {
		return // an old one, perhaps played again by someone else
	}
	c.Name, c.Advert, c.Heard = a.name, a.at, time.Now().UTC()
	n.dirty = true
}

// makeRoom forgets whoever was heard longest ago and never wrote.
func (n *Node) makeRoom() {
	if len(n.state.Contacts) < maxContacts {
		return
	}
	wrote := map[string]bool{}
	for _, l := range n.state.Lines {
		wrote[l.Chat] = true
	}
	oldest := -1
	for i, c := range n.state.Contacts {
		if !wrote[c.ID] && !c.Blocked && (oldest < 0 || c.Heard.Before(n.state.Contacts[oldest].Heard)) {
			oldest = i
		}
	}
	oldest = max(oldest, 0)
	n.state.Contacts = append(n.state.Contacts[:oldest], n.state.Contacts[oldest+1:]...)
}

// words reads the text that starts at a place, up to the zeros after it.
func words(plain []byte) (string, bool) {
	if len(plain) <= textStartsAt || plain[4]>>2 != 0 { // other kinds are for commands
		return "", false
	}
	text, _, _ := bytes.Cut(plain[textStartsAt:], []byte{0})
	return string(text), len(text) > 0 && utf8.Valid(text)
}

func stampOf(plain []byte) uint32 {
	return uint32(plain[0]) | uint32(plain[1])<<8 | uint32(plain[2])<<16 | uint32(plain[3])<<24
}

// known finds a message that was sent again because the answer got lost.
func (n *Node) known(chat, from, text string, stamp uint32) bool {
	for _, l := range n.state.Lines {
		if !l.Mine && l.Stamp == stamp && l.Chat == chat && l.From == from && l.Text == text {
			return true
		}
	}
	return false
}

func (n *Node) hearText(c *Contact, p packet, plain []byte) []outgoing {
	text, ok := words(plain)
	if !ok {
		return nil
	}
	c.Heard, n.dirty = time.Now().UTC(), true
	if stamp := stampOf(plain); !n.known(c.ID, c.Name, text, stamp) {
		n.add(&Line{ID: newLineID(), Chat: c.ID, From: c.Name, Text: text, At: time.Now().UTC(), Stamp: stamp})
		_ = n.save()
	}
	sum := ackOf(plain[:textStartsAt+len(text)], c.key)
	// Four bytes of proof, the number of the try, and a random one, so that
	// repeaters don't take a second answer for the first.
	ack := append(sum[:], 0, 0)
	if at := textStartsAt + len(text) + 1; at < len(plain) {
		ack[4] = plain[at]
	}
	rand.Read(ack[5:])
	if p.flooded() { // tell them the way here as well
		return []outgoing{{from: n, packet: n.to(c, kindPath, way(p, kindAck, ack)), rank: rankAnswer, wait: ackDelay}}
	}
	answer := flooding(kindAck, ack)
	if c.PathLen != noPath {
		answer = along(c.PathLen, c.Path, kindAck, ack)
	}
	return []outgoing{{from: n, packet: answer, rank: rankAnswer, wait: ackDelay}}
}

// way describes how a packet came here, with something extra.
func way(p packet, extra byte, data []byte) []byte {
	return append(append(append([]byte{p.pathLen}, p.path...), extra), data...)
}

func (n *Node) hearPath(c *Contact, p packet, plain []byte) []outgoing {
	size, ok := pathBytes(plain[0])
	if !ok || len(plain) < 1+size+1 {
		return nil
	}
	c.PathLen, c.Path = plain[0], bytes.Clone(plain[1:1+size])
	c.Heard, n.dirty = time.Now().UTC(), true
	if rest := plain[1+size:]; rest[0]&15 == kindAck {
		n.hearAck(rest[1:])
	}
	if !p.flooded() {
		return nil
	}
	// Now they need to know the way from here, and it can go straight there.
	unique := make([]byte, 4)
	rand.Read(unique)
	back := n.to(c, kindPath, way(p, 0xFF, unique))
	return []outgoing{{from: n, packet: along(c.PathLen, c.Path, kindPath, back.payload), rank: rankAnswer, wait: pathDelay}}
}

func (n *Node) hearAck(data []byte) bool {
	if len(data) < 4 {
		return false
	}
	id, ok := n.acks[[4]byte(data)]
	if !ok {
		return false
	}
	if l := n.line(id); l != nil && l.State != Delivered {
		l.State = Delivered
		_ = n.save()
	}
	delete(n.until, id)
	return true
}

func (n *Node) hearChannel(data []byte) {
	if n.young {
		return
	}
	for _, ch := range n.channels() {
		if len(data) < 2 || ch.hash() != data[0] {
			continue
		}
		plain, ok := unseal(ch.secret(), data[1:])
		if !ok {
			continue
		}
		text, ok := words(plain)
		if !ok {
			return
		}
		// The name is only what the sender says. Nobody signs messages here.
		from, said, found := bytes.Cut([]byte(text), []byte(": "))
		if !found {
			from, said = nil, []byte(text)
		}
		stamp := stampOf(plain)
		if !n.known(ch.Name, string(from), string(said), stamp) {
			n.add(&Line{ID: newLineID(), Chat: ch.Name, From: string(from), Text: string(said), At: time.Now().UTC(), Stamp: stamp})
			n.dirty = true
		}
		return
	}
}

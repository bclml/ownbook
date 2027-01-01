// Package meshcore lets everyone on a box use MeshCore, the text messages that
// travel from radio to radio without internet or a phone company.
//
// A MeshCore radio normally is one person: it holds their name and their key.
// Here the radio on the box holds nobody. Everyone on the box has a Node, which
// is a whole MeshCore chat node made in software, with its own name and key.
// The Hub joins them: what the radio hears goes to every node, and what a node
// says goes to the radio, as the finished packets that fly through the air.
//
//	packet.go    how packets look
//	crypt.go     keys, locking messages, and introductions (adverts)
//	node.go      one person: contacts, chats, sending again until it arrives
//	receive.go   what a node does with each kind of packet
//	hub.go       all nodes of a box, and the one radio they share
//	companion.go, kiss.go   the two kinds of firmware a radio can have
//	serial_*.go  USB ports
//
// The protocol is MeshCore's own, from https://github.com/meshcore-dev/MeshCore
// (MIT). Numbers in packets are little-endian.
package meshcore

import (
	"bytes"
	"crypto/sha256"
	"errors"
)

const (
	maxPacket  = 255 // what one radio message can hold
	maxPayload = 184
	maxPath    = 64
	noPath     = 0xFF // as the length of a path that isn't known
)

// The two lowest bits of the header say how a packet travels. Flood goes to
// everyone, and each repeater adds itself to the path. Direct follows a path,
// and each repeater takes itself off. The other two also name a region.
const (
	regionFlood = iota
	flood
	direct
	regionDirect
)

// The next four bits say what is inside.
const (
	kindText      = 2
	kindAck       = 3
	kindAdvert    = 4
	kindGroupText = 5
	kindPath      = 8
	kindMultipart = 10
)

type packet struct {
	route   byte
	kind    byte
	version byte
	region  []byte // 4 bytes, only for the two region routes
	pathLen byte   // the count in the low 6 bits, the size of each less one above
	path    []byte
	payload []byte
}

var errPacket = errors.New("not a MeshCore packet")

// pathBytes is how long a path is, if that length can be right.
func pathBytes(length byte) (int, bool) {
	size := int(length>>6) + 1
	n := int(length&63) * size
	return n, size < 4 && n <= maxPath
}

// parse copies what it keeps.
func parse(raw []byte) (p packet, err error) {
	if len(raw) < 3 || len(raw) > maxPacket {
		return p, errPacket
	}
	raw = bytes.Clone(raw)
	p.route, p.kind, p.version = raw[0]&3, raw[0]>>2&15, raw[0]>>6
	raw = raw[1:]
	if p.route == regionFlood || p.route == regionDirect {
		if len(raw) < 6 {
			return p, errPacket
		}
		p.region, raw = raw[:4:4], raw[4:]
	}
	p.pathLen = raw[0]
	n, ok := pathBytes(p.pathLen)
	if raw = raw[1:]; !ok || len(raw) <= n || len(raw)-n > maxPayload {
		return p, errPacket
	}
	p.path, p.payload = raw[:n:n], raw[n:]
	return p, nil
}

func (p packet) raw() []byte {
	out := append([]byte{p.route | p.kind<<2 | p.version<<6}, p.region...)
	out = append(append(out, p.pathLen), p.path...)
	return append(out, p.payload...)
}

func (p packet) flooded() bool { return p.route == flood || p.route == regionFlood }

// mark is the same for every copy of a packet, whichever way it came.
func (p packet) mark() (m [8]byte) {
	sum := sha256.Sum256(append([]byte{p.kind}, p.payload...))
	copy(m[:], sum[:])
	return m
}

func flooding(kind byte, payload []byte) packet {
	return packet{route: flood, kind: kind, payload: payload}
}

func along(length byte, path []byte, kind byte, payload []byte) packet {
	return packet{route: direct, kind: kind, pathLen: length, path: path, payload: payload}
}

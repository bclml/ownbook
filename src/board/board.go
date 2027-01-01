// Package board is a tiny notice board for boxes that have lost each other. A
// friend's box that can be reached from the internet keeps it. Two people leave
// sealed notes there saying where they are, even if one of them is a stranger
// to the board's owner. It never carries messages or files.
package board

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"net"
	"net/netip"
	"time"
)

const (
	// LabelSize is the length of the name a note is kept under.
	LabelSize = 16
	// MaxNote is the longest sealed note. Notes fit in one packet.
	MaxNote = 900

	nonceSize = 16
	headSize  = 4 + nonceSize + 2*LabelSize
	askSize   = headSize + MaxNote
	tries     = 4
	tryFor    = 700 * time.Millisecond
)

// Overlay packets start with 0x1, and answers from address services with 0x0,
// so these can share a connection with both.
var magic = []byte("OBN1")

// Label names a note. Only the two people it is between, and friends who carry
// their notes, can know it.
type Label [LabelSize]byte

// Ask is a request to leave one note and read another.
type Ask struct {
	nonce []byte
	Leave Label
	Want  Label
	Note  []byte // empty to leave nothing
}

// IsPacket reports whether a packet is for a board.
func IsPacket(b []byte) bool { return bytes.HasPrefix(b, magic) }

// ParseAsk reads a request. Requests are always full length, so that an answer
// is never longer: otherwise a board could be used to flood someone else.
func ParseAsk(b []byte) (Ask, error) {
	if len(b) != askSize || !IsPacket(b) {
		return Ask{}, errors.New("not a request")
	}
	a := Ask{nonce: b[4 : 4+nonceSize]}
	copy(a.Leave[:], b[4+nonceSize:])
	copy(a.Want[:], b[4+nonceSize+LabelSize:])
	size := int(b[headSize])<<8 | int(b[headSize+1])
	if size > MaxNote-2 {
		return Ask{}, errors.New("note too long")
	}
	a.Note = b[headSize+2:][:size]
	return a, nil
}

// Answer makes the reply, with the wanted note if there is one.
func (a Ask) Answer(note []byte) []byte {
	if len(note) > MaxNote {
		note = nil
	}
	out := append(bytes.Clone(magic), a.nonce...)
	return append(out, note...)
}

// Visit asks a board over a new connection. An answer also shows that the board
// can be reached by someone it has not contacted from there first.
func Visit(ctx context.Context, at netip.AddrPort, leave, want Label, note []byte) ([]byte, error) {
	if len(note) > MaxNote-2 {
		return nil, errors.New("note too long")
	}
	conn, err := net.DialUDP("udp", nil, net.UDPAddrFromAddrPort(at))
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	defer context.AfterFunc(ctx, func() { conn.Close() })()
	ask := make([]byte, askSize)
	copy(ask, magic)
	nonce := ask[4 : 4+nonceSize]
	rand.Read(nonce)
	copy(ask[4+nonceSize:], leave[:])
	copy(ask[4+nonceSize+LabelSize:], want[:])
	ask[headSize], ask[headSize+1] = byte(len(note)>>8), byte(len(note))
	copy(ask[headSize+2:], note)
	answer := make([]byte, 2048)
	for range tries { // packets get lost
		if _, err := conn.Write(ask); err != nil && ctx.Err() != nil {
			return nil, ctx.Err()
		}
		conn.SetReadDeadline(time.Now().Add(tryFor))
		for {
			n, err := conn.Read(answer)
			if err != nil {
				break
			}
			if n >= 4+nonceSize && IsPacket(answer[:n]) && bytes.Equal(answer[4:4+nonceSize], nonce) {
				return answer[4+nonceSize : n], nil
			}
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
	}
	return nil, errors.New("the helper's box did not answer")
}

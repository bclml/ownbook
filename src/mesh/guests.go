package mesh

import (
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/bclml/yourbook/src/identity"
)

// Guest is a friend of a friend. Guests can only help carry sealed traffic, or
// have theirs carried: no rule lets them reach any feature of this box.
type Guest struct {
	Contact identity.Contact
	Reach   Reach // set when they carry for this box
}

// SetGuests replaces all guests. Someone who is also a friend stays a friend.
func (n *Node) SetGuests(guests []Guest) error {
	next := map[string]Guest{}
	mine, err := n.Owner().Fingerprint()
	if err != nil {
		return err
	}
	for _, g := range guests {
		id, err := g.Contact.Fingerprint()
		if err != nil {
			return err
		}
		if id != mine {
			next[id] = g
		}
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	previous := n.guests
	n.guests = next
	if err := n.reload(); err != nil {
		n.guests = previous
		return errors.Join(fmt.Errorf("apply guests: %w", err), n.reload())
	}
	return nil
}

// Carry limits how much sealed traffic this box passes on for others.
type Carry struct {
	Speed   int64 // bytes per second, 0 for no limit
	Monthly int64 // bytes, 0 for no limit
}

// carrying counts and limits passed-on traffic. Packets over the limit are
// dropped, which the boxes at both ends take as a slow connection.
type carrying struct {
	mu    sync.Mutex
	limit Carry
	month string
	used  int64
	room  float64
	last  time.Time
}

// SetCarry changes the limits. Used is what was already carried in a month,
// written like 2026-12.
func (n *Node) SetCarry(c Carry, month string, used int64) {
	k := &n.conn.carry
	k.mu.Lock()
	defer k.mu.Unlock()
	k.limit = c
	if k.month != month || used > k.used {
		k.month, k.used = month, used
	}
}

// Carried is how much was passed on this month.
func (n *Node) Carried() (month string, bytes int64) {
	k := &n.conn.carry
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.month, k.used
}

// carried reports whether a packet is one that a box passes on. In Nebula's
// header the first byte holds the version and the type, here "message", and
// the second holds the subtype, here "relay".
func carried(packet []byte) bool {
	return len(packet) > 1 && packet[0]&0x0f == 1 && packet[1] == 1
}

func (k *carrying) allow(size int) bool {
	k.mu.Lock()
	defer k.mu.Unlock()
	now := time.Now()
	if month := now.UTC().Format("2006-01"); month != k.month {
		k.month, k.used = month, 0
	}
	if k.limit.Monthly > 0 && k.used+int64(size) > k.limit.Monthly {
		return false
	}
	if speed := float64(k.limit.Speed); speed > 0 {
		k.room = min(speed, k.room+now.Sub(k.last).Seconds()*speed) // up to a second's worth at once
		k.last = now
		if k.room < float64(size) {
			return false
		}
		k.room -= float64(size)
	}
	k.used += int64(size)
	return true
}

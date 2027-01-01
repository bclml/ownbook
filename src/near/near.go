// Package near finds friends' boxes on the same network, without the internet.
// Boxes normally learn each other's address from the internet. Neighbours who
// are joined by radio bridges, such as HaLow, or by a cable, have no need for
// that, and this is how they still find each other when the internet is out.
//
// A box calls out now and then to everyone on its networks. Only friends can
// tell who it is: the call carries no name, but a proof that can be checked by
// whoever knows that person's contact already. It looks different each time, so
// others can't follow it around. An answer isn't trusted either. It only says
// where to try, and the connection that follows checks the keys.
package near

import (
	"bytes"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"log/slog"
	"net"
	"net/netip"
	"slices"
	"sync"
	"time"

	"github.com/bclml/yourbook/src/netinfo"
)

// Port is where boxes listen for each other.
const Port = 4756

const (
	mark      = "ownbook near 1"
	size      = len(mark) + 1 + 2 + nonceSize + proofSize
	nonceSize = 16
	proofSize = 16

	asking, answering = 1, 2

	callEvery = time.Minute
	lookEvery = 10 * time.Second // for a cable or a radio that was just connected
	most      = 50               // calls that are read in a second
)

// Who is one person whose box can be found. Friends and Found are called at any
// time, and must not wait for anything.
type Who struct {
	ID      string // the fingerprint that only friends know
	Port    uint16 // where their box listens
	Friends func() []string
	Found   func(friend string, at netip.AddrPort)
}

// Hub calls and listens for everyone on this computer.
type Hub struct {
	conn  *net.UDPConn
	extra []netip.AddrPort
	home  bool // also call on the networks at home
	log   *slog.Logger
	wake  chan struct{}
	stop  chan struct{}
	work  sync.WaitGroup
	once  sync.Once

	mu     sync.Mutex
	people []*Who
}

// Open starts listening. It calls on every home network if it listens on all of
// them, and always at the extra addresses.
func Open(listen netip.AddrPort, log *slog.Logger, extra ...netip.AddrPort) (*Hub, error) {
	conn, err := net.ListenUDP("udp4", net.UDPAddrFromAddrPort(listen))
	if err != nil {
		return nil, err
	}
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	h := &Hub{conn: conn, extra: extra, home: listen.Addr().IsUnspecified(), log: log, wake: make(chan struct{}, 1), stop: make(chan struct{})}
	h.work.Go(h.listen)
	h.work.Go(h.call)
	return h, nil
}

func (h *Hub) Close() error {
	var err error
	h.once.Do(func() {
		close(h.stop)
		err = h.conn.Close()
		h.work.Wait()
	})
	return err
}

// Join makes a person's box one that can be found, until leave is called.
func (h *Hub) Join(w Who) (leave func()) {
	p := &w
	h.mu.Lock()
	h.people = append(h.people, p)
	h.mu.Unlock()
	h.Call()
	return func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		h.people = slices.DeleteFunc(h.people, func(x *Who) bool { return x == p })
	}
}

// Call looks for friends now, such as after someone made a new one.
func (h *Hub) Call() {
	select {
	case h.wake <- struct{}{}:
	default:
	}
}

func (h *Hub) everyone() []*Who {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.people)
}

func (h *Hub) call() {
	tick := time.NewTicker(lookEvery)
	defer tick.Stop()
	var last time.Time
	var before []netip.AddrPort
	for {
		to := h.networks()
		if woken := last.IsZero(); woken || time.Since(last) >= callEvery || !slices.Equal(to, before) {
			last, before = time.Now(), to
			for _, p := range h.everyone() {
				packet := pack(p, asking)
				for _, at := range to {
					h.conn.WriteToUDPAddrPort(packet, at) // one that fails is tried again later
				}
			}
		}
		select {
		case <-h.stop:
			return
		case <-h.wake:
			last = time.Time{}
		case <-tick.C:
		}
	}
}

// networks are the addresses that reach everyone on each network.
func (h *Hub) networks() []netip.AddrPort {
	out := slices.Clone(h.extra)
	if !h.home {
		return out
	}
	for _, p := range netinfo.Addresses() {
		a := p.Addr().Unmap()
		if !a.Is4() || a.IsLoopback() || !netinfo.Private(a) {
			continue
		}
		ip, mask := a.As4(), net.CIDRMask(p.Bits(), 32)
		for i := range ip {
			ip[i] |= ^mask[i]
		}
		if at := netip.AddrPortFrom(netip.AddrFrom4(ip), Port); !slices.Contains(out, at) {
			out = append(out, at)
		}
	}
	return out
}

func (h *Hub) listen() {
	buf := make([]byte, size+1)
	var second time.Time
	count := 0
	for {
		n, from, err := h.conn.ReadFromUDPAddrPort(buf)
		if errors.Is(err, net.ErrClosed) {
			return
		}
		if err != nil {
			time.Sleep(50 * time.Millisecond) // Windows reports other people's closed ports here
			continue
		}
		if time.Since(second) > time.Second {
			second, count = time.Now(), 0
		}
		if count++; count > most {
			continue
		}
		from = netip.AddrPortFrom(from.Addr().Unmap(), from.Port())
		if netinfo.Private(from.Addr()) {
			h.heard(buf[:n], from)
		}
	}
}

func (h *Hub) heard(packet []byte, from netip.AddrPort) {
	kind, port, ok := read(packet)
	if !ok {
		return
	}
	for _, me := range h.everyone() {
		for _, friend := range me.Friends() {
			if friend == me.ID || !hmac.Equal(proof(friend, packet), packet[size-proofSize:]) {
				continue
			}
			if kind == asking {
				h.conn.WriteToUDPAddrPort(pack(me, answering), from)
			}
			me.Found(friend, netip.AddrPortFrom(from.Addr(), port))
		}
	}
}

// pack makes a call: the mark, its kind, the port, something that is new each
// time, and the proof of who it is.
func pack(w *Who, kind byte) []byte {
	out := append(make([]byte, 0, size), mark...)
	out = binary.BigEndian.AppendUint16(append(out, kind), w.Port)
	nonce := make([]byte, nonceSize)
	rand.Read(nonce)
	out = append(out, nonce...)
	return append(out, proof(w.ID, out)...)
}

func proof(id string, packet []byte) []byte {
	sum := hmac.New(sha256.New, []byte(id))
	sum.Write(packet[:size-proofSize])
	return sum.Sum(nil)[:proofSize]
}

func read(packet []byte) (kind byte, port uint16, ok bool) {
	if len(packet) != size || !bytes.HasPrefix(packet, []byte(mark)) {
		return 0, 0, false
	}
	kind, port = packet[len(mark)], binary.BigEndian.Uint16(packet[len(mark)+1:])
	return kind, port, port != 0 && (kind == asking || kind == answering)
}

package phone

import (
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Phone lines carry 8000 samples a second. They travel in packets of 20
// milliseconds (RTP), each sample squeezed into one byte (G.711).
const (
	Samples = 160 // in each piece
	ulaw    = 0
	alaw    = 8
	keys    = 101 // for pressed keys

	toneKeys = "0123456789*#ABCD"
)

func squeezeU(v int16) byte {
	s, n := byte(0), int(v)
	if n < 0 {
		s, n = 0x80, -n
	}
	n = min(n, 32635) + 132
	e := 7
	for m := 0x4000; e > 0 && n&m == 0; m >>= 1 {
		e--
	}
	return ^(s | byte(e<<4) | byte(n>>(e+3)&0x0f))
}

func stretchU(b byte) int16 {
	b = ^b
	n := (int(b&0x0f)<<3+132)<<(b>>4&7) - 132
	if b&0x80 != 0 {
		n = -n
	}
	return int16(n)
}

func squeezeA(v int16) byte {
	s, n := byte(0x80), int(v)
	if n < 0 {
		s, n = 0, -n-1
	}
	e := 7
	for m := 0x4000; e > 0 && n&m == 0; m >>= 1 {
		e--
	}
	low := n >> 4
	if e > 0 {
		low = n >> (e + 3)
	}
	return (s | byte(e<<4) | byte(low&0x0f)) ^ 0x55
}

func stretchA(b byte) int16 {
	b ^= 0x55
	e, n := int(b>>4&7), int(b&0x0f)<<4+8
	if e > 0 {
		n = (n + 0x100) << (e - 1)
	}
	if b&0x80 == 0 {
		n = -n
	}
	return int16(n)
}

// line is the sound of one call.
type line struct {
	conn *net.UDPConn
	hear chan []byte // 16-bit samples, as the page plays them
	keys chan byte

	mu    sync.Mutex
	to    netip.AddrPort
	kind  byte
	seq   uint16
	stamp uint32
	id    uint32
	quiet time.Time // when something was last heard
	tone  byte      // how they name a pressed key
	last  uint32    // the time of the last key, as each comes several times
}

func newLine() (*line, error) {
	conn, err := net.ListenUDP("udp4", nil)
	if err != nil {
		return nil, err
	}
	b := make([]byte, 10)
	rand.Read(b)
	l := &line{conn: conn, hear: make(chan []byte, 25), keys: make(chan byte, 10), tone: keys, id: binary.BigEndian.Uint32(b), seq: binary.BigEndian.Uint16(b[4:]), stamp: binary.BigEndian.Uint32(b[6:]), quiet: time.Now()}
	go l.listen()
	return l, nil
}

func (l *line) port() int { return l.conn.LocalAddr().(*net.UDPAddr).Port }

// offer describes how this side hears (SDP).
func (l *line) offer(host string) []byte {
	l.mu.Lock()
	tone := strconv.Itoa(int(l.tone))
	kinds := "0 8 " + tone
	if l.to.IsValid() {
		kinds = strconv.Itoa(int(l.kind)) + " " + tone
	}
	l.mu.Unlock()
	return fmt.Appendf(nil, "v=0\r\no=yourbook %d 1 IN IP4 %s\r\ns=-\r\nc=IN IP4 %s\r\nt=0 0\r\nm=audio %d RTP/AVP %s\r\na=rtpmap:0 PCMU/8000\r\na=rtpmap:8 PCMA/8000\r\na=rtpmap:%s telephone-event/8000\r\na=fmtp:%s 0-15\r\na=ptime:20\r\na=sendrecv\r\n",
		l.id, host, host, l.port(), kinds, tone, tone)
}

// answer takes what the other side says about how it hears.
func (l *line) answer(sdp []byte) error {
	host, port, kinds, tone := "", 0, []string{}, keys
	for _, s := range strings.Split(strings.ReplaceAll(string(sdp), "\r", ""), "\n") {
		if at, ok := strings.CutPrefix(s, "c=IN IP4 "); ok && (host == "" || port > 0) {
			host, _, _ = strings.Cut(at, "/")
		}
		if port > 0 && strings.HasPrefix(s, "m=") {
			break // what follows is about pictures
		}
		if n, what, ok := strings.Cut(strings.TrimPrefix(s, "a=rtpmap:"), " "); ok && strings.HasPrefix(s, "a=rtpmap:") && strings.HasPrefix(strings.ToLower(what), "telephone-event/8000") {
			if v, err := strconv.Atoi(n); err == nil && v >= 96 && v <= 127 {
				tone = v
			}
		}
		if m, ok := strings.CutPrefix(s, "m=audio "); ok {
			f := strings.Fields(m)
			if len(f) < 3 || f[1] != "RTP/AVP" {
				return errors.New("the phone company wants a kind of sound YourBook doesn't know")
			}
			port, _ = strconv.Atoi(f[0])
			kinds = f[2:]
		}
	}
	at, err := netip.ParseAddr(strings.TrimSpace(host))
	if err != nil || port <= 0 || port > 65535 {
		return errors.New("the phone company didn't say where the sound goes")
	}
	kind := byte(255)
	for _, k := range kinds {
		if k == "0" || k == "8" {
			n, _ := strconv.Atoi(k)
			kind = byte(n)
			break
		}
	}
	if kind == 255 {
		return errors.New("the phone company wants a kind of sound YourBook doesn't know")
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.tone = byte(tone)
	l.kind, l.to = kind, netip.AddrPortFrom(at, uint16(port))
	return nil
}

func (l *line) listen() {
	defer close(l.hear)
	b := make([]byte, 2048)
	for {
		n, from, err := l.conn.ReadFromUDPAddrPort(b)
		if errors.Is(err, net.ErrClosed) {
			return
		}
		if err != nil { // such as when the other side has just left
			time.Sleep(10 * time.Millisecond)
			continue
		}
		if n < 12 || b[0]>>6 != 2 {
			continue
		}
		l.mu.Lock()
		// Only who the company named is heard. Routers can change the port on
		// the way, so the sound goes back to where it really comes from.
		from = netip.AddrPortFrom(from.Addr().Unmap(), from.Port())
		ok := l.to.IsValid() && from.Addr() == l.to.Addr()
		if ok {
			l.to, l.quiet = from, time.Now()
		}
		l.mu.Unlock()
		kind, start := b[1]&0x7f, 12+4*int(b[0]&0x0f)
		if ok && start+4 <= n && b[0]&0x10 == 0 {
			l.pressedKey(kind, binary.BigEndian.Uint32(b[4:]), b[start])
		}
		if !ok || kind != ulaw && kind != alaw || start > n {
			continue
		}
		if b[0]&0x10 != 0 && start+4 <= n { // extra information in front
			start += 4 + 4*int(binary.BigEndian.Uint16(b[start+2:]))
		}
		if start >= n {
			continue
		}
		out := make([]byte, 0, 2*(n-start))
		for _, c := range b[start:n] {
			v := stretchU(c)
			if kind == alaw {
				v = stretchA(c)
			}
			out = binary.LittleEndian.AppendUint16(out, uint16(v))
		}
		select {
		case l.hear <- out:
		default: // old sound is useless
		}
	}
}

// say sends 20 milliseconds of 16-bit samples.
func (l *line) say(samples []byte) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.to.IsValid() || len(samples) != 2*Samples {
		return
	}
	b := l.head(l.kind, false)
	for i := 0; i < len(samples); i += 2 {
		v := int16(binary.LittleEndian.Uint16(samples[i:]))
		if l.kind == alaw {
			b = append(b, squeezeA(v))
		} else {
			b = append(b, squeezeU(v))
		}
	}
	l.stamp += Samples
	_, _ = l.conn.WriteToUDPAddrPort(b, l.to) // a lost piece is only heard as a tick
}

func (l *line) head(kind byte, first bool) []byte { // the caller holds mu
	l.seq++
	if first {
		kind |= 0x80
	}
	b := []byte{0x80, kind}
	b = binary.BigEndian.AppendUint16(b, l.seq)
	b = binary.BigEndian.AppendUint32(b, l.stamp)
	return binary.BigEndian.AppendUint32(b, l.id)
}

// press sends a key, for menus such as "press 1".
func (l *line) press(key byte) error {
	n := strings.IndexByte(toneKeys, key)
	if n < 0 {
		return errors.New("that is not a key of a phone")
	}
	go func() {
		for i := range 10 {
			l.mu.Lock()
			if !l.to.IsValid() {
				l.mu.Unlock()
				return
			}
			end := byte(10)
			if i > 6 {
				end |= 0x80
			}
			b := append(l.head(l.tone, i == 0), byte(n), end)
			b = binary.BigEndian.AppendUint16(b, uint16(min(i+1, 7)*Samples))
			_, _ = l.conn.WriteToUDPAddrPort(b, l.to)
			if i == 9 {
				l.stamp += 10 * Samples
			}
			l.mu.Unlock()
			time.Sleep(20 * time.Millisecond)
		}
	}()
	return nil
}

func (l *line) silent() time.Duration {
	l.mu.Lock()
	defer l.mu.Unlock()
	return time.Since(l.quiet)
}

func (l *line) close() { l.conn.Close() }

func (l *line) heard() <-chan []byte { return l.hear }

func (l *line) pressed() <-chan byte { return l.keys }

// pressedKey notes a key. Each comes in many packets with the same time, as some
// of them get lost.
func (l *line) pressedKey(kind byte, stamp uint32, key byte) {
	l.mu.Lock()
	fresh := kind == l.tone && key < 16 && stamp != l.last
	if fresh {
		l.last = stamp
	}
	l.mu.Unlock()
	if fresh {
		l.key(toneKeys[key])
	}
}

// pressedIn reads a key from a message, such as "Signal=5".
func (l *line) pressedIn(body string) {
	for _, s := range strings.Split(body, "\n") {
		k, v, ok := strings.Cut(strings.TrimSpace(s), "=")
		if v = strings.ToUpper(strings.TrimSpace(v)); ok && strings.EqualFold(k, "signal") && len(v) == 1 && strings.Contains(toneKeys, v) {
			l.key(v[0])
		}
	}
}

func (l *line) key(k byte) {
	select {
	case l.keys <- k:
	default:
	}
}

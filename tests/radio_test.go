//go:build attacktest

package tests

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bclml/yourbook/src/meshcore"
	"github.com/bclml/yourbook/src/store"
)

// The air is a few made-up radios that hear each other. Each is a small server
// that speaks as a real radio's firmware does, as no test may use a real one.
type ether struct {
	mu     sync.Mutex
	radios []*fakeRadio
	all    [][]byte
	lose   func(raw []byte) bool // packets that nobody hears
}

type fakeRadio struct {
	air          *ether
	at           string
	modem        bool
	lines        atomic.Bool // a HopCell radio, which speaks in lines of text
	telling, far atomic.Bool // it tells of packets; no tower is in range
	old          atomic.Bool // firmware that can't send what others made
	mu           sync.Mutex
	conn         net.Conn
	set          []byte
}

func (e *ether) radio(t *testing.T, modem bool) *fakeRadio {
	t.Helper()
	l := must(net.Listen("tcp", "127.0.0.1:0"))
	t.Cleanup(func() { l.Close() })
	r := &fakeRadio{air: e, at: l.Addr().String(), modem: modem}
	e.mu.Lock()
	e.radios = append(e.radios, r)
	e.mu.Unlock()
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			r.mu.Lock()
			r.conn = c
			r.mu.Unlock()
			go r.serve(c)
		}
	}()
	return r
}

func (r *fakeRadio) write(b []byte) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.conn != nil {
		r.conn.Write(b)
	}
}

func up(body ...byte) []byte {
	return append(binary.LittleEndian.AppendUint16([]byte{'>'}, uint16(len(body))), body...)
}

func kissed(body ...byte) []byte {
	body = bytes.ReplaceAll(body, []byte{0xDB}, []byte{0xDB, 0xDD})
	return slices.Concat([]byte{0xC0}, bytes.ReplaceAll(body, []byte{0xC0}, []byte{0xDB, 0xDC}), []byte{0xC0})
}

func (r *fakeRadio) serve(c net.Conn) {
	defer c.Close()
	r.write([]byte("ets Jul 29 2019 > boot\r\n")) // as such boards print
	if r.modem {
		r.serveModem(c)
		return
	}
	if r.lines.Load() {
		r.serveLines(c)
		return
	}
	for {
		head := make([]byte, 1)
		if _, err := io.ReadFull(c, head); err != nil {
			return
		}
		if head[0] != '<' {
			continue
		}
		size := make([]byte, 2)
		io.ReadFull(c, size)
		body := make([]byte, binary.LittleEndian.Uint16(size))
		if _, err := io.ReadFull(c, body); err != nil {
			return
		}
		switch body[0] {
		case 22:
			info := make([]byte, 80)
			copy(info, []byte{13, 12})
			copy(info[20:], "Heltec V3")
			r.write(up(info...))
		case 1:
			self := make([]byte, 58)
			self[0], self[1] = 5, 1
			binary.LittleEndian.PutUint32(self[48:], 910525)
			binary.LittleEndian.PutUint32(self[52:], 500000) // fast, so the test is too
			self[56], self[57] = 7, 5
			r.write(up(append(self, "Attic"...)...))
		case 65:
			if r.old.Load() {
				r.write(up(1, 1))
				continue
			}
			r.write(up(0))
			r.air.fly(r, body[2:])
		default:
			r.write(up(1, 1))
		}
	}
}

// serveLines answers as HopCell's core/src/handset.cpp does.
func (r *fakeRadio) serveLines(c net.Conn) {
	r.telling.Store(false)
	for in := bufio.NewScanner(c); in.Scan(); {
		text, isPacket := strings.CutPrefix(in.Text(), "packet ")
		raw, err := hex.DecodeString(text)
		switch {
		case in.Text() == "packets on":
			r.telling.Store(true)
			r.write([]byte("Packets are on.\n"))
		case !isPacket:
			r.write([]byte("Unknown command. Type help.\n"))
		case err != nil || len(raw) == 0 || len(raw) > 255:
			r.write([]byte("Not a packet.\n"))
		case r.far.Load():
			r.write([]byte("Packet not sent.\n"))
		default:
			r.write([]byte("Packet sent.\n"))
			r.air.fly(r, raw)
		}
	}
}

func (r *fakeRadio) serveModem(c net.Conn) {
	var have []byte
	buf := make([]byte, 600)
	for {
		n, err := c.Read(buf)
		if err != nil {
			return
		}
		for have = append(have, buf[:n]...); ; {
			a := bytes.IndexByte(have, 0xC0)
			if a < 0 {
				break
			}
			b := bytes.IndexByte(have[a+1:], 0xC0)
			if b < 0 {
				break
			}
			body := bytes.ReplaceAll(have[a+1:a+1+b], []byte{0xDB, 0xDC}, []byte{0xC0})
			body = bytes.ReplaceAll(body, []byte{0xDB, 0xDD}, []byte{0xDB})
			if have = have[a+1+b:]; len(body) < 2 {
				continue
			}
			have = have[1:]
			switch {
			case body[0] == 6 && body[1] == 0x11:
				r.write(kissed(6, 0x91, 3, 0))
			case body[0] == 6 && body[1] == 0x16:
				r.write(kissed(append([]byte{6, 0x96}, "Modem"...)...))
			case body[0] == 6 && body[1] == 0x09:
				r.mu.Lock()
				r.set = bytes.Clone(body[2:])
				r.mu.Unlock()
				r.write(kissed(6, 0xF0))
			case body[0] == 0:
				r.air.fly(r, body[1:])
				r.write(kissed(6, 0xF8, 1))
			}
		}
	}
}

func (e *ether) fly(from *fakeRadio, raw []byte) {
	e.mu.Lock()
	e.all = append(e.all, bytes.Clone(raw))
	radios, lost := slices.Clone(e.radios), e.lose != nil && e.lose(raw)
	e.mu.Unlock()
	for _, r := range radios {
		if r == from || lost {
			continue
		}
		if r.lines.Load() {
			if r.telling.Load() {
				r.write([]byte("packet " + hex.EncodeToString(raw) + "\n"))
			}
		} else if r.modem {
			r.write(kissed(append([]byte{0}, raw...)...))
			r.write(kissed(6, 0xF9, 40, 0xB0))
		} else {
			r.write(up(append([]byte{0x88, 40, 0xB0}, raw...)...))
		}
	}
}

// onAir opens a hub at a radio, with one node for each name.
func onAir(t *testing.T, r *fakeRadio, region string, names ...string) (*meshcore.Hub, []*meshcore.Node) {
	t.Helper()
	dir := t.TempDir()
	h := must(meshcore.Open(filepath.Join(dir, "hub.json"), nil))
	t.Cleanup(func() { h.Close() })
	nodes := []*meshcore.Node{}
	for _, name := range names {
		n := must(meshcore.OpenNode(filepath.Join(dir, name), store.Lock{Key: make([]byte, 32)}, false))
		h.Join(n)
		check(t, n.SetName(name))
		nodes = append(nodes, n)
	}
	if r != nil {
		check(t, h.Use(r.at, region))
		until(t, "the radio", func() bool { return h.State().On })
	}
	return h, nodes
}

func chatOf(n *meshcore.Node, name string) string {
	for _, c := range n.View().Chats {
		if c.Name == name {
			return c.ID
		}
	}
	return ""
}

func said(n *meshcore.Node, text string) (found []meshcore.Line) {
	for _, l := range n.View().Lines {
		if l.Text == text {
			found = append(found, l)
		}
	}
	return found
}

// Two boxes with different radios: people meet, write to one person and to
// everyone, and see that it arrived.
func TestRadioMessages(t *testing.T) {
	t.Parallel()
	air := &ether{}
	one, two := air.radio(t, false), air.radio(t, true)
	_, here := onAir(t, one, "", "Ana", "Ben")
	hub, there := onAir(t, two, "us", "Cleo")
	ana, ben, cleo := here[0], here[1], there[0]
	// Both radios are on now. A hello from before that may have been missed.
	check(t, ana.SetName("Ana: [1]")) // letters that MeshCore can't have
	check(t, ben.SetName("Ben"))
	until(t, "everyone to meet", func() bool {
		return chatOf(ana, "Cleo") != "" && chatOf(cleo, "Ana 1") != "" && chatOf(cleo, "Ben") != "" && chatOf(ana, "Ben") != ""
	})
	two.mu.Lock()
	if binary.LittleEndian.Uint32(two.set) != 910525000 || two.set[8] != 7 {
		t.Fatalf("the modem was set wrong: %x", two.set)
	}
	two.mu.Unlock()
	if s := hub.State(); !s.Modem || s.Name != "Modem" {
		t.Fatalf("%+v", s)
	}
	check(t, ana.Say(chatOf(ana, "Cleo"), "On the ridge, 73 \xe2\x98\x80"))
	until(t, "the answer", func() bool {
		l := said(ana, "On the ridge, 73 \xe2\x98\x80")
		return len(l) == 1 && l[0].State == meshcore.Delivered
	})
	if len(said(ben, "On the ridge, 73 \xe2\x98\x80")) != 0 || len(said(cleo, "On the ridge, 73 \xe2\x98\x80")) != 1 {
		t.Fatal("it went to the wrong people")
	}
	check(t, cleo.Say(chatOf(cleo, "Ana 1"), "See you"))
	until(t, "the way back", func() bool {
		return len(said(ana, "See you")) == 1 && said(cleo, "See you")[0].State == meshcore.Delivered
	})
	check(t, cleo.Say("Public", "Hello all"))
	until(t, "the channel", func() bool { return len(said(ana, "Hello all")) == 1 && len(said(ben, "Hello all")) == 1 })
	if l := said(ana, "Hello all")[0]; l.From != "Cleo" {
		t.Fatalf("%+v", l)
	}
	for _, n := range []*meshcore.Node{ana, cleo} {
		check(t, n.Join("#Hiking", ""))
	}
	check(t, ana.Say("#hiking", "Trail is open"))
	until(t, "the other channel", func() bool { return len(said(cleo, "Trail is open")) == 1 })
	if len(said(ben, "Trail is open")) != 0 {
		t.Fatal("Ben isn't in that channel")
	}
	// Someone who was blocked doesn't get through, and hears nothing back.
	check(t, ana.Block(chatOf(ana, "Cleo"), true))
	check(t, cleo.Say(chatOf(cleo, "Ana 1"), "Anyone there?"))
	time.Sleep(time.Second)
	if len(said(ana, "Anyone there?")) != 0 || said(cleo, "Anyone there?")[0].State == meshcore.Delivered {
		t.Fatal("a blocked person got through")
	}
	if ana.Say("Public", strings.Repeat("x", meshcore.MaxText)) == nil || ana.Say("nobody", "hi") == nil || ben.SetName("ANA 1") == nil {
		t.Fatal("something wrong was accepted")
	}
}

// At home no radio is needed, and nothing of it goes on the air.
func TestRadioAtHome(t *testing.T) {
	t.Parallel()
	air := &ether{}
	_, n := onAir(t, air.radio(t, false), "", "Ana", "Ben")
	until(t, "both to meet", func() bool { return chatOf(n[0], "Ben") != "" && chatOf(n[1], "Ana") != "" })
	until(t, "both hellos", func() bool { air.mu.Lock(); defer air.mu.Unlock(); return len(air.all) >= 2 })
	air.mu.Lock()
	before := len(air.all)
	air.mu.Unlock()
	check(t, n[0].Say(chatOf(n[0], "Ben"), "Dinner!"))
	until(t, "dinner", func() bool {
		return len(said(n[1], "Dinner!")) == 1 && said(n[0], "Dinner!")[0].State == meshcore.Delivered
	})
	air.mu.Lock()
	defer air.mu.Unlock()
	if len(air.all) != before {
		t.Fatalf("%d packets went on the air", len(air.all)-before)
	}
}

// Real packets, as real radios sent them: an introduction of a repeater, and a
// message in the public channel. Also rubbish, and a lost answer.
func TestRadioRealPackets(t *testing.T) {
	t.Parallel()
	air := &ether{}
	far := air.radio(t, false)
	hub, n := onAir(t, air.radio(t, false), "", "Ana")
	for _, s := range []string{
		"150011C3C1354D619BAE9590E4D177DB7EEAF982F5BDCF78005D75157D9535FA90178F785D",
		"11007E7662676F7F0850A8A355BAAFBFC1EB7B4174C340442D7D7161C9474A2C94006CE7CF682E58408DD8FCC51906ECA98EBF94A037886BDADE7ECD09FD92B839491DF3809C9454F5286D1D3370AC31A34593D569E9A042A3B41FD331DFFB7E18599CE1E60992A076D50238C5B8F85757375354522F50756765744D65736820436F75676172",
		"150011C3C1354D619BAE9590E4D177DB7EEAF982F5BDCF78005D75157D9535FA90178F785D", "15", "0900", "FFFFFFFF", "0941AABB", "2500AABBCCDD", "1100" + strings.Repeat("00", 110),
	} {
		air.fly(far, must(hex.DecodeString(s)))
	}
	until(t, "the message", func() bool { return len(n[0].View().Lines) > 0 })
	time.Sleep(300 * time.Millisecond)
	v := n[0].View()
	if len(v.Lines) != 1 || v.Lines[0].From != "\U0001F332 Tree" || len(v.Chats) != 1 || !hub.State().On {
		t.Fatalf("%+v", v)
	}
	// A message whose answer is lost is sent again, and shown once.
	_, m := onAir(t, far, "", "Ben")
	check(t, n[0].SetName("Ana")) // says hello again, as Ben wasn't there the first time
	late := must(meshcore.OpenNode(filepath.Join(t.TempDir(), "late"), store.Lock{Key: make([]byte, 32)}, false))
	until(t, "them to meet", func() bool { return chatOf(n[0], "Ben") != "" && chatOf(m[0], "Ana") != "" })
	hub.Join(late) // comes later than Ben's hello, and still finds Ben
	check(t, late.SetName("Dee"))
	until(t, "who was heard before", func() bool { return chatOf(late, "Ben") != "" })
	lost := 0
	air.mu.Lock()
	air.lose = func(raw []byte) bool { // the first answer
		if k := raw[0] >> 2 & 15; (k == 8 || k == 3) && lost == 0 {
			lost++
			return true
		}
		return false
	}
	air.mu.Unlock()
	check(t, n[0].Say(chatOf(n[0], "Ben"), "Twice"))
	until(t, "the second answer", func() bool { l := said(n[0], "Twice")[0]; return l.State == meshcore.Delivered && l.Tries > 1 })
	if len(said(m[0], "Twice")) != 1 {
		t.Fatal("it was shown more than once")
	}
}

// A radio with old firmware says so, and one that is gone comes back by itself.
func TestRadioTrouble(t *testing.T) {
	t.Parallel()
	air := &ether{}
	r := air.radio(t, false)
	h, n := onAir(t, r, "", "Ana")
	r.old.Store(true)
	check(t, n[0].SetName("Anna"))
	until(t, "the reason", func() bool { return strings.Contains(h.State().Problem, "too old") })
	r.old.Store(false)
	check(t, n[0].Say("Public", "Later"))
	until(t, "the message to go out", func() bool { return said(n[0], "Later")[0].State == meshcore.Sent })
	m := air.radio(t, true)
	check(t, h.Use(m.at, ""))
	until(t, "the question", func() bool { return strings.Contains(h.State().Problem, "where you live") })
	air.mu.Lock()
	before := len(air.all)
	air.mu.Unlock()
	check(t, h.Use("", ""))
	if s := h.State(); s.On || s.Port != "" || before == 0 {
		t.Fatalf("%+v", s)
	}
	if h.Use("COM250", "") == nil || h.Use(m.at, "mars") == nil {
		t.Fatal("something wrong was accepted")
	}
}

// The real add-on of mcIRC, with pretend nodes, on a real connection. It needs
// Python and the add-on's folder, in YOURBOOK_MCIRC.
func TestRadioThroughMcIRC(t *testing.T) {
	dir := os.Getenv("YOURBOOK_MCIRC")
	if dir == "" {
		t.Skip("YOURBOOK_MCIRC is not set")
	}
	t.Parallel()
	// Two add-ons share one pretend air. The second wants a key.
	cmd := exec.Command("python", "-B", "-c", `
import sys
sys.path.insert(0, sys.argv[1])
import obradio_core as core
s = []
def send(at):
    def go(raw):
        s[1-at].push(core.heard({"packet": raw.hex(), "snr": 5, "rssi": -80}))
        return True
    return go
say = lambda *a: None
s.append(core.Server("a"*32, True, lambda: ((910525, 62500, 7, 5), "mcIRC"), send(0), say, port=0))
core.is_local = lambda h: False
s.append(core.Server("b"*32, True, lambda: ((910525, 62500, 7, 5), "mcIRC"), send(1), say, port=0))
print(s[0].port, s[1].port, flush=True)
sys.stdin.read()
`, dir)
	in, out := must(cmd.StdinPipe()), must(cmd.StdoutPipe())
	check(t, cmd.Start())
	t.Cleanup(func() { in.Close(); cmd.Wait() })
	var a, b int
	must(fmt.Fscan(out, &a, &b))
	key := "#" + strings.Repeat("b", 32)
	one, two := &fakeRadio{at: fmt.Sprintf("127.0.0.1:%d", a)}, &fakeRadio{at: fmt.Sprintf("127.0.0.1:%d%s", b, key)}
	// is_local was changed for both, so the first wants its key too.
	one.at += "#" + strings.Repeat("a", 32)
	_, x := onAir(t, one, "", "Ana")
	hub, y := onAir(t, two, "", "Ben")
	check(t, x[0].SetName("Ana")) // hello again, for Ben
	until(t, "them to meet", func() bool { return chatOf(x[0], "Ben") != "" && chatOf(y[0], "Ana") != "" })
	check(t, x[0].Say(chatOf(x[0], "Ben"), "Through mcIRC"))
	until(t, "the answer", func() bool { return said(x[0], "Through mcIRC")[0].State == meshcore.Delivered })
	if s := hub.State(); strings.Contains(s.Port, "#") || s.Name != "mcIRC" {
		t.Fatalf("%+v", s)
	}
	plain, _, _ := strings.Cut(two.at, "#")
	check(t, hub.Use(plain, "us")) // keeps the key that it has
	until(t, "it to come back", func() bool { return hub.State().On })
	check(t, hub.Use(plain+"#wrong", ""))
	until(t, "the reason", func() bool { return strings.Contains(hub.State().Problem, "key") })
}

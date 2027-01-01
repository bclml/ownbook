//go:build attacktest

package tests

import (
	"bufio"
	"context"
	"crypto/md5"
	"encoding/binary"
	"fmt"
	"net"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bclml/yourbook/src/phone"
)

// company is a small phone company. It echoes what it hears.
type company struct {
	t     *testing.T
	sip   *net.UDPConn
	sound *net.UDPConn
	got   chan sipMessage
	home  *net.UDPAddr // where the customer is
	quiet atomic.Bool  // no echo: the test speaks itself, see phonefront_test.go
	ears  sync.Map     // where each call's sound goes, by port
}

type sipMessage struct {
	first string
	head  map[string]string
	via   []string
	body  string
}

func newCompany(t *testing.T) *company {
	listen := func() *net.UDPConn {
		c := must(net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)}))
		t.Cleanup(func() { c.Close() })
		return c
	}
	c := &company{t: t, sip: listen(), sound: listen(), got: make(chan sipMessage, 50)}
	go func() {
		b := make([]byte, 2000)
		for {
			n, from, err := c.sound.ReadFromUDP(b)
			if err != nil {
				return
			}
			c.ears.Store(from.Port, from)
			if !c.quiet.Load() {
				c.sound.WriteToUDP(b[:n], from)
			}
		}
	}()
	go func() {
		b := make([]byte, 65536)
		for {
			n, from, err := c.sip.ReadFromUDP(b)
			if err != nil {
				return
			}
			if text := string(b[:n]); strings.TrimSpace(text) != "" {
				c.home = from
				m := sipMessage{head: map[string]string{}}
				top, body, _ := strings.Cut(text, "\r\n\r\n")
				m.body = body
				in := bufio.NewScanner(strings.NewReader(top))
				in.Scan()
				m.first = in.Text()
				for in.Scan() {
					k, v, _ := strings.Cut(in.Text(), ":")
					k = strings.ToLower(k)
					m.head[k] = strings.TrimSpace(v)
					if k == "via" {
						m.via = append(m.via, strings.TrimSpace(v))
					}
				}
				c.got <- m
			}
		}
	}()
	return c
}

func (c *company) next(what string) sipMessage {
	c.t.Helper()
	end := time.After(20 * time.Second)
	for {
		select {
		case m := <-c.got:
			if strings.HasPrefix(m.first, what) {
				return m
			}
		case <-end:
			c.t.Fatalf("the phone never sent %s", what)
		}
	}
}

func (c *company) say(text string) {
	must(c.sip.WriteToUDP([]byte(strings.ReplaceAll(text, "\n", "\r\n")), c.home))
}

func (c *company) answer(m sipMessage, status, extra, body string) {
	to := m.head["to"]
	if !strings.Contains(to, "tag=") && !strings.HasPrefix(status, "100") {
		to += ";tag=company"
	}
	c.say(fmt.Sprintf("SIP/2.0 %s\nVia: %s\nFrom: %s\nTo: %s\nCall-ID: %s\nCSeq: %s\n%sContent-Length: %d\n\n", status, strings.Join(m.via, ", "), m.head["from"], to, m.head["call-id"], m.head["cseq"], extra, len(strings.ReplaceAll(body, "\n", "\r\n"))) + body)
}

func (c *company) sdp() string {
	return fmt.Sprintf("v=0\no=- 1 1 IN IP4 127.0.0.1\ns=-\nc=IN IP4 127.0.0.1\nt=0 0\nm=audio %d RTP/AVP 0 101\na=rtpmap:0 PCMU/8000\n", c.sound.LocalAddr().(*net.UDPAddr).Port)
}

var proofPart = regexp.MustCompile(`(\w+)="?([^",]*)"?`)

// signedIn checks the customer's proof the way a phone company does.
func (c *company) signedIn(m sipMessage, method, user, password string) bool {
	p := map[string]string{}
	for _, f := range proofPart.FindAllStringSubmatch(strings.TrimPrefix(m.head["authorization"], "Digest "), -1) {
		p[f[1]] = f[2]
	}
	h := func(s string) string { return fmt.Sprintf("%x", md5.Sum([]byte(s))) }
	want := h(h(user+":"+"test:"+password) + ":n1:" + p["nc"] + ":" + p["cnonce"] + ":auth:" + h(method+":"+p["uri"]))
	return p["response"] == want && p["username"] == user
}

const question = "WWW-Authenticate: Digest realm=\"test\", nonce=\"n1\", qop=\"auth\", algorithm=MD5\n"

func TestRealPhoneNumber(t *testing.T) {
	t.Parallel()
	b, _ := newBox(t, "Ann")
	defer b.Close()
	c := newCompany(t)
	p := b.Phone()
	check(t, p.Set(phone.Account{Server: c.sip.LocalAddr().String(), User: "ann", Password: "secret", Way: "udp", On: true, Seconds: 20}))
	c.answer(c.next("REGISTER"), "401 Unauthorized", question, "")
	m := c.next("REGISTER")
	if !c.signedIn(m, "REGISTER", "ann", "secret") {
		t.Fatalf("%+v", m.head)
	}
	c.answer(m, "200 OK", "", "")
	until(t, "the line", func() bool { return p.Now().Ready })
	if got := p.Now().Account.Password; got == "secret" {
		t.Error("the page gets the password")
	}
	if p.Dial("911") != phone.ErrEmergency || p.Dial("rm -rf") == nil {
		t.Error("dialed what it should not")
	}

	// Ann calls out. The line echoes her.
	check(t, p.Dial("+1 (604) 555-0100"))
	in := c.next("INVITE")
	if !strings.Contains(in.first, "+16045550100") {
		t.Error(in.first)
	}
	c.answer(in, "100 Trying", "", "")
	c.answer(in, "180 Ringing", "", "")
	ok := func(m sipMessage) {
		c.answer(m, "200 OK", fmt.Sprintf("Contact: <sip:far@%s>\nContent-Type: application/sdp\n", c.sip.LocalAddr()), c.sdp())
	}
	ok(in)
	c.next("ACK")
	until(t, "the talk", func() bool { l := p.Live(); return l != nil && l.State == "talking" })
	hear, _ := must2(p.Hear())
	heard := make(chan bool, 1)
	go func() {
		for piece := range hear {
			for i := 0; i+1 < len(piece); i += 2 {
				if v := int16(binary.LittleEndian.Uint16(piece[i:])); v > 9000 && v < 11000 {
					heard <- true
					return
				}
			}
		}
	}()
	loud := make([]byte, 2*phone.Samples)
	for i := 0; i < len(loud); i += 2 {
		binary.LittleEndian.PutUint16(loud[i:], 10000)
	}
	for start := time.Now(); ; time.Sleep(20 * time.Millisecond) {
		check(t, p.Say(loud))
		select {
		case <-heard:
		default:
			if time.Since(start) > 10*time.Second {
				t.Fatal("no sound came back")
			}
			continue
		}
		break
	}
	p.Hangup("")
	c.answer(c.next("BYE"), "200 OK", "", "")
	until(t, "the end", func() bool { return p.Live() == nil })

	// A call comes in, and then the caller gives up.
	ring := func(id string) string {
		via := "SIP/2.0/UDP 127.0.0.1;branch=z9hG4bK" + id
		c.say(fmt.Sprintf("INVITE sip:ann@127.0.0.1 SIP/2.0\nVia: %s\nFrom: \"Ben\" <sip:6045550111@test>;tag=f%s\nTo: <sip:ann@test>\nCall-ID: %s\nCSeq: 1 INVITE\nContact: <sip:far@%s>\nContent-Type: application/sdp\nContent-Length: %d\n\n%s", via, id, id, c.sip.LocalAddr(), len(strings.ReplaceAll(c.sdp(), "\n", "\r\n")), c.sdp()))
		return via
	}
	via := ring("one")
	c.next("SIP/2.0 180")
	until(t, "the ringing", func() bool { l := p.Live(); return l != nil && l.In && strings.Contains(l.Number, "6045550111") })
	c.say("CANCEL sip:ann@127.0.0.1 SIP/2.0\nVia: " + via + "\nFrom: \"Ben\" <sip:6045550111@test>;tag=fone\nTo: <sip:ann@test>\nCall-ID: one\nCSeq: 1 CANCEL\nContent-Length: 0\n\n")
	c.next("SIP/2.0 487")
	until(t, "the silence", func() bool { return p.Live() == nil })

	// Ann answers the next one, and they hang up.
	ring("two")
	until(t, "the ringing", func() bool { l := p.Live(); return l != nil && l.In })
	check(t, p.Answer(p.Live().ID))
	yes := c.next("SIP/2.0 200")
	c.say("ACK sip:ann@127.0.0.1 SIP/2.0\nVia: SIP/2.0/UDP 127.0.0.1;branch=z9hG4bKack\nFrom: " + yes.head["from"] + "\nTo: " + yes.head["to"] + "\nCall-ID: two\nCSeq: 1 ACK\nContent-Length: 0\n\n")
	until(t, "the talk", func() bool { l := p.Live(); return l != nil && l.State == "talking" })
	c.say("BYE sip:ann@127.0.0.1 SIP/2.0\nVia: SIP/2.0/UDP 127.0.0.1;branch=z9hG4bKbye\nFrom: " + yes.head["from"] + "\nTo: " + yes.head["to"] + "\nCall-ID: two\nCSeq: 2 BYE\nContent-Length: 0\n\n")
	c.next("SIP/2.0 200")
	until(t, "the end", func() bool { return p.Live() == nil && len(p.Now().Past) == 3 })
	past := p.Now().Past
	missed := 0
	for _, c := range past {
		if c.Missed {
			missed++
		}
	}
	if missed != 1 {
		t.Errorf("%+v", past)
	}

	// Nobody answers: they leave a message.
	a := p.Now().Account
	a.Seconds = 1
	check(t, p.Set(a))
	m = c.next("REGISTER")
	c.answer(m, "200 OK", "", "")
	until(t, "the line again", func() bool { return p.Now().Ready })
	ring("three")
	yes = c.next("SIP/2.0 200")
	c.say("ACK sip:ann@127.0.0.1 SIP/2.0\nVia: SIP/2.0/UDP 127.0.0.1;branch=z9hG4bKack3\nFrom: " + yes.head["from"] + "\nTo: " + yes.head["to"] + "\nCall-ID: three\nCSeq: 1 ACK\nContent-Length: 0\n\n")
	time.Sleep(4 * time.Second) // the echo is their message
	c.say("BYE sip:ann@127.0.0.1 SIP/2.0\nVia: SIP/2.0/UDP 127.0.0.1;branch=z9hG4bKbye3\nFrom: " + yes.head["from"] + "\nTo: " + yes.head["to"] + "\nCall-ID: three\nCSeq: 2 BYE\nContent-Length: 0\n\n")
	until(t, "the message", func() bool { l := p.Now().Past; return len(l) == 4 && (l[0].Voice || l[3].Voice) })
	last := p.Now().Past[0]
	if !last.Voice {
		last = p.Now().Past[3]
	}
	if wav := must(p.Voice(last.ID)); len(wav) < 8000 || string(wav[:4]) != "RIFF" {
		t.Error("the recording is too short")
	}
	check(t, p.ToText(t.Context(), last.ID, func(context.Context, []byte) (string, error) { return "call me back", nil }))
}

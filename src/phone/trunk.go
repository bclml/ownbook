package phone

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	expires  = 300 // seconds a registration lasts
	patience = 32 * time.Second
	again    = 500 * time.Millisecond
	keepOpen = 25 * time.Second
)

// trunk is the connection to the phone company.
type trunk struct {
	account Account
	conn    net.Conn
	stream  bool
	host    string // this computer's address at home; the company finds the real one itself
	write   sync.Mutex
	ring    func(*trunk, *message) // requests from the company

	mu      sync.Mutex
	waiting map[string]chan *message // by branch
}

func dial(ctx context.Context, a Account, ring func(*trunk, *message)) (*trunk, error) {
	host, port := a.Server, map[string]string{"tls": "5061"}[a.Way]
	if h, p, err := net.SplitHostPort(a.Server); err == nil {
		host, port = h, p
	}
	if port == "" {
		port = "5060"
	}
	d := net.Dialer{Timeout: 10 * time.Second}
	var conn net.Conn
	var err error
	switch a.Way {
	case "tls":
		conn, err = (&tls.Dialer{NetDialer: &d, Config: &tls.Config{ServerName: host}}).DialContext(ctx, "tcp4", net.JoinHostPort(host, port))
	case "tcp":
		conn, err = d.DialContext(ctx, "tcp4", net.JoinHostPort(host, port))
	default:
		conn, err = d.DialContext(ctx, "udp4", net.JoinHostPort(host, port))
	}
	if err != nil {
		return nil, errors.New("the phone company can't be reached")
	}
	own, _, err := net.SplitHostPort(conn.LocalAddr().String())
	if err != nil {
		return nil, errors.Join(err, conn.Close())
	}
	t := &trunk{account: a, conn: conn, stream: a.Way == "tls" || a.Way == "tcp", host: own, ring: ring, waiting: map[string]chan *message{}}
	return t, nil
}

// listen passes on what arrives, until the connection ends.
func (t *trunk) listen() error {
	defer t.conn.Close()
	r := bufio.NewReaderSize(t.conn, maxMessage)
	packet := make([]byte, maxMessage)
	for {
		if !t.stream {
			n, err := t.conn.Read(packet)
			if errors.Is(err, net.ErrClosed) {
				return err
			}
			if err != nil { // such as a computer on the way that said no
				time.Sleep(100 * time.Millisecond)
				continue
			}
			r = bufio.NewReader(bytes.NewReader(packet[:n]))
		}
		m, err := readMessage(r)
		if err != nil {
			if t.stream {
				return err
			}
			continue
		}
		if m.code == 0 {
			go t.ring(t, m)
			continue
		}
		branch := inside(m.get("via"), "branch")
		t.mu.Lock()
		c := t.waiting[branch]
		t.mu.Unlock()
		if c != nil {
			select {
			case c <- m:
			default:
			}
		}
	}
}

func (t *trunk) send(m *message) error {
	t.write.Lock()
	defer t.write.Unlock()
	if err := t.conn.SetWriteDeadline(time.Now().Add(10 * time.Second)); err != nil {
		return err
	}
	_, err := t.conn.Write(m.bytes())
	return err
}

func (t *trunk) alive() {
	t.write.Lock()
	defer t.write.Unlock()
	_, _ = t.conn.Write([]byte("\r\n\r\n")) // listen notices if the connection is gone
}

func (t *trunk) domain() string {
	if h, _, err := net.SplitHostPort(t.account.Server); err == nil {
		return h
	}
	return t.account.Server
}

func (t *trunk) me() string { return "sip:" + t.account.User + "@" + t.domain() }

func (t *trunk) contact() string {
	_, port, _ := net.SplitHostPort(t.conn.LocalAddr().String())
	way := ""
	if t.stream {
		way = ";transport=" + t.account.Way
	}
	return fmt.Sprintf("<sip:%s@%s:%s%s>", t.account.User, t.host, port, way)
}

func (t *trunk) via(branch string) string {
	_, port, _ := net.SplitHostPort(t.conn.LocalAddr().String())
	way := "UDP"
	if t.stream {
		way = strings.ToUpper(t.account.Way)
	}
	return fmt.Sprintf("SIP/2.0/%s %s:%s;branch=%s;rport", way, t.host, port, branch)
}

// ask sends a request and gives every answer to each, until the last one.
func (t *trunk) ask(ctx context.Context, m *message, each func(*message)) (*message, error) {
	branch := "z9hG4bK" + newTag()
	c := make(chan *message, 8)
	t.mu.Lock()
	t.waiting[branch] = c
	t.mu.Unlock()
	defer func() {
		t.mu.Lock()
		delete(t.waiting, branch)
		t.mu.Unlock()
	}()
	m.set("via", t.via(branch))
	if err := t.send(m); err != nil {
		return nil, errors.New("the phone company can't be reached")
	}
	wait, heard := again, false
	resend, end := time.NewTimer(wait), time.NewTimer(patience)
	defer resend.Stop()
	defer end.Stop()
	for {
		select {
		case a := <-c:
			if _, method, _ := strings.Cut(a.get("cseq"), " "); method != m.method {
				continue // about the cancelling
			}
			if each != nil {
				each(a)
			}
			if a.code >= 200 {
				return a, nil
			}
			heard = true
			end.Reset(3 * time.Minute) // it is ringing
		case <-resend.C:
			// Packets can get lost; a stream takes care of that itself.
			if !t.stream && !heard {
				if err := t.send(m); err != nil {
					return nil, err
				}
				wait = min(2*wait, 4*time.Second)
				resend.Reset(wait)
			}
		case <-end.C:
			return nil, errors.New("the phone company doesn't answer")
		case <-ctx.Done():
			if m.method != "INVITE" {
				return nil, ctx.Err()
			}
			// The phone must stop ringing. The company confirms that by
			// refusing the invitation, unless someone answered just now.
			stop := &message{method: "CANCEL", to: m.to}
			for _, h := range []string{"via", "max-forwards", "from", "to", "call-id"} {
				stop.add(h, m.get(h))
			}
			n, _, _ := strings.Cut(m.get("cseq"), " ")
			stop.add("cseq", n+" CANCEL")
			if err := t.send(stop); err != nil {
				return nil, err
			}
			ctx = context.Background()
			end.Reset(8 * time.Second)
		}
	}
}

// signed asks, and signs in if the company wants that.
func (t *trunk) signed(ctx context.Context, m *message, each func(*message)) (*message, error) {
	for range 2 {
		a, err := t.ask(ctx, m, each)
		if err != nil || a.code != 401 && a.code != 407 {
			return a, err
		}
		if m.method == "INVITE" {
			t.confirm(m, a)
		}
		question, name := a.get("www-authenticate"), "Authorization"
		if a.code == 407 {
			question, name = a.get("proxy-authenticate"), "Proxy-Authorization"
		}
		proof, err := sign(question, m.method, m.to, t.account.login(), t.account.Password)
		if err != nil {
			return nil, err
		}
		m.set(name, proof)
		n, _, _ := strings.Cut(m.get("cseq"), " ")
		count, _ := strconv.Atoi(n)
		m.set("cseq", fmt.Sprint(count+1, " ", m.method))
	}
	return nil, errors.New("the phone company refused the user name or password")
}

// confirm ends an invitation that was refused. It goes the same way as the
// invitation itself.
func (t *trunk) confirm(m, a *message) {
	n, _, _ := strings.Cut(m.get("cseq"), " ")
	ack := &message{method: "ACK", to: m.to}
	for _, h := range []string{"via", "max-forwards", "from", "call-id"} {
		ack.add(h, m.get(h))
	}
	ack.add("to", a.get("to"))
	ack.add("cseq", n+" ACK")
	_ = t.send(ack) // the company asks again if it got lost
}

func (t *trunk) request(method, to, from, call string, n int) *message {
	m := &message{method: method, to: to}
	m.add("via", "")
	m.add("max-forwards", "70")
	m.add("from", from)
	m.add("to", "<"+to+">")
	m.add("call-id", call)
	m.add("cseq", fmt.Sprint(n, " ", method))
	m.add("contact", t.contact())
	m.add("user-agent", "YourBook")
	return m
}

// register tells the company where to ring.
func (t *trunk) register(ctx context.Context, call string, n int, seconds int) error {
	m := t.request("REGISTER", "sip:"+t.domain(), "<"+t.me()+">;tag="+newTag(), call, n)
	m.set("to", "<"+t.me()+">")
	m.add("expires", strconv.Itoa(seconds))
	a, err := t.signed(ctx, m, nil)
	if err != nil {
		return err
	}
	if a.code != 200 {
		return fmt.Errorf("the phone company said no: %s (%d)", clip(a.reason, 80), a.code)
	}
	return nil
}

func (t *trunk) reply(m *message, code int, reason, tag string) *message {
	a := &message{code: code, reason: reason}
	for _, v := range m.all("via") {
		a.add("via", v)
	}
	for _, v := range m.all("record-route") {
		a.add("record-route", v)
	}
	a.add("from", m.get("from"))
	to := m.get("to")
	if tag != "" && inside(to, "tag") == "" {
		to += ";tag=" + tag
	}
	a.add("to", to)
	a.add("call-id", m.get("call-id"))
	a.add("cseq", m.get("cseq"))
	a.add("user-agent", "YourBook")
	return a
}

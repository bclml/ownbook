package phone

import (
	"bufio"
	"bytes"
	"crypto/md5" // the phone world still signs in this way
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"strconv"
	"strings"
)

// message is one SIP request or answer. SIP is the language phone companies
// speak; it looks much like HTTP.
type message struct {
	method, to string // of a request
	code       int    // of an answer
	reason     string
	heads      [][2]string
	body       []byte
}

const maxMessage = 64 << 10

var short = map[string]string{"v": "via", "f": "from", "t": "to", "i": "call-id", "m": "contact", "l": "content-length", "c": "content-type"}

func (m *message) get(name string) string {
	for _, h := range m.heads {
		if strings.EqualFold(h[0], name) {
			return h[1]
		}
	}
	return ""
}

func (m *message) all(name string) (out []string) {
	for _, h := range m.heads {
		if strings.EqualFold(h[0], name) {
			out = append(out, h[1])
		}
	}
	return out
}

func (m *message) set(name, value string) {
	for i, h := range m.heads {
		if strings.EqualFold(h[0], name) {
			m.heads[i][1] = value
			return
		}
	}
	m.add(name, value)
}

func (m *message) add(name, value string) { m.heads = append(m.heads, [2]string{name, value}) }

func (m *message) bytes() []byte {
	var b bytes.Buffer
	if m.code > 0 {
		fmt.Fprintf(&b, "SIP/2.0 %d %s\r\n", m.code, m.reason)
	} else {
		fmt.Fprintf(&b, "%s %s SIP/2.0\r\n", m.method, m.to)
	}
	for _, h := range m.heads {
		if !strings.EqualFold(h[0], "content-length") {
			// Nothing that came from outside may start a new line.
			fmt.Fprintf(&b, "%s: %s\r\n", h[0], strings.NewReplacer("\r", "", "\n", "").Replace(h[1]))
		}
	}
	fmt.Fprintf(&b, "Content-Length: %d\r\n\r\n", len(m.body))
	b.Write(m.body)
	return b.Bytes()
}

var errBad = errors.New("the phone company sent something strange")

// readMessage reads one from a stream, or from one packet.
func readMessage(r *bufio.Reader) (*message, error) {
	line := func() (string, error) {
		// Piece by piece, so a line without an end can't fill the memory.
		var s []byte
		for {
			part, err := r.ReadSlice('\n')
			if s = append(s, part...); len(s) > maxMessage {
				return "", errBad
			}
			if !errors.Is(err, bufio.ErrBufferFull) {
				return strings.TrimRight(string(s), "\r\n"), err
			}
		}
	}
	first := ""
	for first == "" { // empty lines only keep the connection open
		var err error
		if first, err = line(); err != nil {
			return nil, err
		}
	}
	m := &message{}
	a, rest, _ := strings.Cut(first, " ")
	b, c, _ := strings.Cut(rest, " ")
	if a == "SIP/2.0" {
		code, err := strconv.Atoi(b)
		if err != nil || code < 100 || code > 699 {
			return nil, errBad
		}
		m.code, m.reason = code, c
	} else if c != "SIP/2.0" {
		return nil, errBad
	} else {
		m.method, m.to = a, b
	}
	for size := 0; ; {
		s, err := line()
		if err != nil {
			return nil, err
		}
		if s == "" {
			break
		}
		if size += len(s); size > maxMessage {
			return nil, errBad
		}
		if (s[0] == ' ' || s[0] == '\t') && len(m.heads) > 0 {
			m.heads[len(m.heads)-1][1] += " " + strings.TrimSpace(s)
			continue
		}
		name, value, ok := strings.Cut(s, ":")
		if !ok {
			return nil, errBad
		}
		name = strings.ToLower(strings.TrimSpace(name))
		if long := short[name]; long != "" {
			name = long
		}
		m.add(name, strings.TrimSpace(value))
	}
	if n, err := strconv.Atoi(m.get("content-length")); err == nil {
		if n < 0 || n > maxMessage {
			return nil, errBad
		}
		m.body = make([]byte, n)
		if _, err := io.ReadFull(r, m.body); err != nil {
			return nil, err
		}
	}
	return m, nil
}

// inside gives a part like ;tag=abc of a line.
func inside(line, name string) string {
	if i := strings.LastIndexByte(line, '>'); i >= 0 {
		line = line[i:]
	}
	for _, p := range strings.Split(line, ";")[1:] {
		if k, v, _ := strings.Cut(strings.TrimSpace(p), "="); strings.EqualFold(k, name) {
			return strings.Trim(v, `"`)
		}
	}
	return ""
}

// address gives what is between the signs in "Name" <sip:...>.
func address(line string) string {
	if _, rest, ok := strings.Cut(line, "<"); ok {
		in, _, _ := strings.Cut(rest, ">")
		return in
	}
	in, _, _ := strings.Cut(line, ";")
	return strings.TrimSpace(in)
}

// caller gives the number and name of who is calling.
func caller(line string) (number, name string) {
	at := strings.TrimPrefix(strings.TrimPrefix(address(line), "sips:"), "sip:")
	number, _, _ = strings.Cut(at, "@")
	if before, _, ok := strings.Cut(line, "<"); ok {
		name = strings.Trim(strings.TrimSpace(before), `"`)
	}
	return clip(number, 40), clip(name, 60)
}

func clip(s string, n int) string {
	s = strings.Map(func(r rune) rune {
		if r < ' ' || r == 127 {
			return -1
		}
		return r
	}, strings.ToValidUTF8(s, ""))
	if r := []rune(s); len(r) > n {
		s = string(r[:n])
	}
	return s
}

func newTag() string { return strings.ToLower(rand.Text()[:16]) }

// sign answers the company's question for the password, without sending it.
func sign(question, method, to, user, password string) (string, error) {
	kind, rest, _ := strings.Cut(strings.TrimSpace(question), " ")
	if !strings.EqualFold(kind, "digest") {
		return "", errors.New("the phone company asks for a kind of sign-in YourBook doesn't know")
	}
	p := map[string]string{}
	for rest != "" {
		var k, v string
		k, rest, _ = strings.Cut(rest, "=")
		rest = strings.TrimSpace(rest)
		if strings.HasPrefix(rest, `"`) {
			v, rest, _ = strings.Cut(rest[1:], `"`)
			_, rest, _ = strings.Cut(rest, ",")
		} else {
			v, rest, _ = strings.Cut(rest, ",")
		}
		p[strings.ToLower(strings.TrimSpace(k))] = strings.TrimSpace(v)
	}
	var make func() hash.Hash
	switch strings.ToUpper(p["algorithm"]) {
	case "", "MD5":
		make = md5.New
	case "SHA-256":
		make = sha256.New
	default:
		return "", errors.New("the phone company asks for a kind of sign-in YourBook doesn't know")
	}
	sum := func(s string) string {
		h := make()
		h.Write([]byte(s))
		return hex.EncodeToString(h.Sum(nil))
	}
	a, b := sum(user+":"+p["realm"]+":"+password), sum(method+":"+to)
	out := fmt.Sprintf(`Digest username="%s", realm="%s", nonce="%s", uri="%s"`, user, p["realm"], p["nonce"], to)
	ways := strings.Split(strings.ReplaceAll(p["qop"], " ", ""), ",")
	if p["qop"] != "" {
		ok := false
		for _, w := range ways {
			ok = ok || w == "auth"
		}
		if !ok {
			return "", errors.New("the phone company asks for a kind of sign-in YourBook doesn't know")
		}
		own := newTag()
		out += fmt.Sprintf(`, qop=auth, nc=00000001, cnonce="%s", response="%s"`, own, sum(a+":"+p["nonce"]+":00000001:"+own+":auth:"+b))
	} else {
		out += fmt.Sprintf(`, response="%s"`, sum(a+":"+p["nonce"]+":"+b))
	}
	if p["algorithm"] != "" {
		out += ", algorithm=" + p["algorithm"]
	}
	if p["opaque"] != "" {
		out += fmt.Sprintf(`, opaque="%s"`, p["opaque"])
	}
	return out, nil
}

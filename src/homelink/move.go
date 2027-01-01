package homelink

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"time"

	"github.com/bclml/yourbook/src/codes"
)

// Someone can move their section straight to another box in the same home. The
// old box waits with the files for a day, and only for who has the code. The
// files are locked with the person's password besides.

const (
	movePrefix = "yourbook-move:"
	moveLife   = 24 * time.Hour
)

// Giving is a section that waits to be fetched.
type Giving struct {
	Code   string
	server *http.Server
	timer  *time.Timer
}

// Give lets one other box ask handler for files. Dir holds this computer's key.
func Give(dir, listen string, handler http.Handler) (*Giving, error) {
	cert, pin, err := certificate(dir)
	if err != nil {
		return nil, err
	}
	at, err := netip.ParseAddrPort(listen)
	if err != nil {
		return nil, err
	}
	l, err := net.Listen("tcp4", netip.AddrPortFrom(at.Addr(), 0).String())
	if err != nil {
		return nil, err
	}
	port := uint16(l.Addr().(*net.TCPAddr).Port)
	c := code{Pin: pin, Token: rand.Text(), Addresses: addressesOn(at.Addr(), port)}
	want := []byte("Bearer " + c.Token)
	g := &Giving{Code: movePrefix + strings.TrimPrefix(c.String(), codePrefix)}
	g.server = &http.Server{
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			from, err := netip.ParseAddrPort(r.RemoteAddr)
			if err != nil || !atHome(from.Addr()) || r.Method != http.MethodGet || subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), want) != 1 {
				http.Error(w, "not for you", http.StatusForbidden)
				return
			}
			handler.ServeHTTP(w, r)
		}),
		TLSConfig:         &tls.Config{MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{cert}},
		ReadHeaderTimeout: 10 * time.Second, IdleTimeout: time.Minute, MaxHeaderBytes: 8 << 10, ErrorLog: silent,
	}
	go g.server.ServeTLS(l, "", "")
	g.timer = time.AfterFunc(moveLife, func() { g.server.Close() })
	return g, nil
}

// Close stops waiting.
func (g *Giving) Close() error {
	g.timer.Stop()
	return g.server.Close()
}

// Take understands a code from Give. Dial reaches that box and no other.
func Take(typed string) (dial func(context.Context) (net.Conn, error), token string, err error) {
	body, ok := strings.CutPrefix(codes.Clean(typed), movePrefix)
	c, err := parseCode(codePrefix + body)
	if !ok || err != nil {
		return nil, "", errors.New("that isn't a complete code for moving")
	}
	config := &tls.Config{
		MinVersion: tls.VersionTLS13,
		// There is no company that vouches for a box at home. The code says
		// which key it has, and that is checked instead.
		InsecureSkipVerify: true,
		VerifyPeerCertificate: func(raw [][]byte, _ [][]*x509.Certificate) error {
			if len(raw) > 0 {
				if cert, err := x509.ParseCertificate(raw[0]); err == nil && pinOf(cert) == c.Pin {
					return nil
				}
			}
			return errors.New("that is another box")
		},
	}
	return func(ctx context.Context) (net.Conn, error) {
		err := errors.New("the code has no address")
		for _, at := range c.Addresses {
			try, cancel := context.WithTimeout(ctx, dialTimeout)
			var conn net.Conn
			conn, err = (&tls.Dialer{Config: config}).DialContext(try, "tcp4", at)
			cancel()
			if err == nil {
				return conn, nil
			}
		}
		return nil, err
	}, c.Token, nil
}

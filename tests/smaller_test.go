//go:build attacktest

package tests

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/bclml/yourbook/src/certs"
	"github.com/bclml/yourbook/src/talk"
)

// A paused server is left alone, and its files still show.
func TestPauseAServer(t *testing.T) {
	t.Parallel()
	b, _, _ := keptBox(t, "Ann")
	defer b.Close()
	folder := t.TempDir()
	write(t, folder, "one.txt", "1")
	check(t, b.AddServer(folder, "NAS"))
	files := func() int { return b.Status().Servers[0].Files }
	until(t, "the first look", func() bool { return files() == 1 })
	check(t, b.PauseServer(folder, true))
	write(t, folder, "two.txt", "2")
	b.LookAgain()
	time.Sleep(time.Second)
	if s := b.Status().Servers[0]; s.Files != 1 || !s.Paused {
		t.Fatalf("%+v", s)
	}
	check(t, b.PauseServer(folder, false))
	until(t, "the next look", func() bool { return files() == 2 })
}

// What the phone app asks for: who wrote, but never what.
func TestNewsForThePhone(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	c := startComputer(t, filepath.Join(dir, "main"), freePort(t))
	if c.get(t, "news", nil) == http.StatusOK {
		t.Error("news without signing in")
	}
	check(t, c.do("setup", map[string]string{"name": "Ana", "store": filepath.Join(dir, "ana"), "password": "ana's password"}, nil))
	friend, _ := newBox(t, "Fay")
	defer friend.Close()
	var code, reply struct{ Code string }
	check(t, c.do("invite", map[string]any{"switches": everything}, &code))
	reply.Code = must(friend.Join(code.Code, everything))
	check(t, c.do("accept", map[string]string{"code": reply.Code}, nil))
	must(friend.Talk().Send(talk.Chat, []talk.PersonID{talk.PersonID(must(friend.Friends())[0].ID)}, "", "a secret"))
	var news struct {
		Messages int
		From     string
		Latest   int64
	}
	until(t, "news", func() bool { c.get(t, "news?after=0", &news); return news.Messages == 1 })
	if news.From != "Fay" || news.Latest == 0 {
		t.Errorf("%+v", news)
	}
}

// A certificate is only used for its own address, and plain visitors are sent
// to HTTPS. Getting one needs Let's Encrypt, so that part isn't tested here.
func TestCertificateIsForItsAddress(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	key := must(ecdsa.GenerateKey(elliptic.P256(), rand.Reader))
	it := &x509.Certificate{SerialNumber: big.NewInt(1), DNSNames: []string{"mia.example"}, NotAfter: time.Now().AddDate(0, 3, 0)}
	der := must(x509.CreateCertificate(rand.Reader, it, it, key.Public(), key))
	check(t, os.WriteFile(filepath.Join(dir, "certificate.pem"), pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600))
	check(t, os.WriteFile(filepath.Join(dir, "certificate.key"), pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: must(x509.MarshalECPrivateKey(key))}), 0o600))
	for name, want := range map[string]bool{"mia.example": true, "MIA.example.": true, "other.example": false, "": false} {
		k := must(certs.Open("mia.example", dir, func(err error) { t.Error(err) }))
		if got, err := k.TLS().GetCertificate(&tls.ClientHelloInfo{ServerName: name}); (err == nil && got != nil) != want {
			t.Errorf("%q: %v", name, err)
		}
	}
	rec := httptest.NewRecorder()
	must(certs.Open("mia.example", dir, func(error) {})).Plain().ServeHTTP(rec, httptest.NewRequest("GET", "http://evil.example/c/abc?x=1", nil))
	if rec.Code != 301 || rec.Header().Get("Location") != "https://mia.example/c/abc?x=1" {
		t.Error(rec.Code, rec.Header())
	}
}

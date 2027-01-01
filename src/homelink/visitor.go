package homelink

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io/fs"
	"math/big"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/bclml/yourbook/src/store"
)

// This file is for devices that only have a browser, such as an iPhone, a
// tablet, a TV or an E Ink reader. They can't have a key of their own, so a
// one-time code gives the browser a secret cookie instead.
//
// Nobody outside the home vouches for the box's certificate, so the browser
// warns about it, once. That is why this works at home only, and is shut until
// someone asks for it.

const (
	browserFile   = "browser.pem"
	browserCookie = "__Host-ownbook-device"
	browserPrefix = "browser:"
	certLife      = 800 * 24 * time.Hour // Apple refuses longer ones
)

// Browser reports whether a request came from a device that only has a browser.
func Browser(ctx context.Context) bool {
	d, ok := From(ctx)
	return ok && strings.HasPrefix(d.ID, browserPrefix)
}

// browserCert makes a certificate of a kind that every browser knows.
func browserCert(dir string, addresses []netip.Addr) (tls.Certificate, error) {
	file := filepath.Join(dir, browserFile)
	if data, err := os.ReadFile(file); err == nil {
		c, err := tls.X509KeyPair(data, data)
		if err == nil && time.Until(c.Leaf.NotAfter) > 30*24*time.Hour {
			return c, nil
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return tls.Certificate{}, err
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return tls.Certificate{}, err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 120))
	if err != nil {
		return tls.Certificate{}, err
	}
	t := &x509.Certificate{
		SerialNumber: serial, Subject: pkix.Name{CommonName: "My YourBook box"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(certLife),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, BasicConstraintsValid: true,
	}
	for _, a := range addresses {
		t.IPAddresses = append(t.IPAddresses, a.AsSlice())
	}
	der, err := x509.CreateCertificate(rand.Reader, t, t, key.Public(), key)
	if err != nil {
		return tls.Certificate{}, err
	}
	private, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return tls.Certificate{}, err
	}
	data := append(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: private})...)
	if err := store.Replace(file, data); err != nil {
		return tls.Certificate{}, err
	}
	return tls.X509KeyPair(data, data)
}

func (d *Door) browserListen() (string, error) {
	at, err := netip.ParseAddrPort(d.listen)
	if err != nil {
		return "", err
	}
	port := at.Port()
	if port != 0 {
		port++ // the one next to the door for computers
	}
	return netip.AddrPortFrom(at.Addr(), port).String(), nil
}

func (d *Door) openBrowsers() error { // the caller holds changing
	d.mu.Lock()
	open := d.browsers != nil
	d.mu.Unlock()
	if open {
		return nil
	}
	listen, err := d.browserListen()
	if err != nil {
		return err
	}
	l, err := net.Listen("tcp4", listen)
	if err != nil {
		return fmt.Errorf("let browsers at home connect: %w", err)
	}
	var mine []netip.Addr
	for _, p := range homeAddresses() {
		mine = append(mine, p.Addr())
	}
	cert, err := browserCert(d.dir, mine)
	if err != nil {
		return errors.Join(err, l.Close())
	}
	server := &http.Server{
		Handler: http.HandlerFunc(d.serveBrowser), ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 2 * time.Minute, MaxHeaderBytes: 32 << 10,
		TLSConfig: &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{cert}}, ErrorLog: silent,
	}
	go server.ServeTLS(l, "", "")
	d.mu.Lock()
	defer d.mu.Unlock()
	d.browsers, d.browserAt = server, l.Addr().(*net.TCPAddr).AddrPort().Port()
	return nil
}

// SetBrowsers allows devices with only a browser, or stops that. Devices that
// were let in before have to be let in again after it was stopped.
func (d *Door) SetBrowsers(on bool) error {
	d.changing.Lock()
	defer d.changing.Unlock()
	if open, _ := d.Status(); on && !open {
		return errors.New("let computers at home connect first")
	}
	if on {
		if err := d.openBrowsers(); err != nil {
			return err
		}
	} else if err := d.shutBrowsers(); err != nil {
		return err
	}
	return d.change(func(s *doorState) error {
		s.Browsers = on
		if !on {
			s.Devices = slices.DeleteFunc(s.Devices, func(v Device) bool { return strings.HasPrefix(v.ID, browserPrefix) })
		}
		return nil
	})
}

func (d *Door) shutBrowsers() error {
	d.mu.Lock()
	server := d.browsers
	d.browsers = nil
	d.mu.Unlock()
	if server == nil {
		return nil
	}
	return server.Close()
}

// Browsers reports whether they are allowed.
func (d *Door) Browsers() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.browsers != nil
}

// BrowserCode gives an address that lets one browser in within the hour. The
// code is after the #, which browsers don't send along or keep in logs.
func (d *Door) BrowserCode() (string, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.browsers == nil {
		return "", errors.New("let browsers at home connect first")
	}
	if len(d.tokens)+len(d.state.Devices) >= maxDevices {
		return "", errors.New("too many devices are linked")
	}
	host, _ := netip.ParseAddrPort(d.listen)
	at := addressesOn(host.Addr(), d.browserAt)
	if len(at) == 0 {
		return "", errors.New("this box has no address on a home network now")
	}
	token := rand.Text()
	d.tokens[browserPrefix+token] = time.Now().Add(tokenLife)
	return "https://" + at[0] + "/let-me-in#" + token, nil
}

const letMeIn = `<!doctype html><html lang="en"><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>YourBook</title>
<link rel="stylesheet" href="/style.css"><script src="/let-me-in.js" defer></script>
<main id="start"><p class="brand">YourBook</p><h1>Use your box in this browser</h1><form id="in"><label>Name for this device<input id="name" required maxlength="60"></label><button class="go">Go on</button></form><p id="bad" role="alert" class="bad"></p></main></html>`

const letMeInScript = `"use strict";
document.querySelector("#name").value = /iPad/.test(navigator.userAgent) ? "iPad" : /iPhone/.test(navigator.userAgent) ? "iPhone" : "Browser";
document.querySelector("#in").onsubmit = async (event) => {
  event.preventDefault();
  const answer = await fetch("/let-me-in", { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ token: location.hash.slice(1), name: document.querySelector("#name").value }) });
  if (answer.ok) location.replace("/");
  else document.querySelector("#bad").textContent = (await answer.text()).trim();
};`

func (d *Door) serveBrowser(w http.ResponseWriter, r *http.Request) {
	from, err := netip.ParseAddrPort(r.RemoteAddr)
	host, _, _ := net.SplitHostPort(r.Host)
	// A website can point its own name at this box, so only plain addresses.
	if ip, ipErr := netip.ParseAddr(host); err != nil || ipErr != nil || !atHome(from.Addr()) || !atHome(ip) {
		http.Error(w, "not from here", http.StatusForbidden)
		return
	}
	switch {
	case r.URL.Path == "/let-me-in" && r.Method == http.MethodGet:
		h := w.Header()
		h.Set("Content-Type", "text/html; charset=utf-8")
		h.Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; connect-src 'self'; base-uri 'none'; frame-ancestors 'none'")
		h.Set("Cache-Control", "no-store")
		fmt.Fprint(w, letMeIn)
		return
	case r.URL.Path == "/let-me-in.js":
		w.Header().Set("Content-Type", "text/javascript")
		fmt.Fprint(w, letMeInScript)
		return
	case r.URL.Path == "/let-me-in":
		d.letIn(w, r)
		return
	}
	device, ok := d.browserDevice(r)
	if !ok {
		if r.URL.Path == "/style.css" { // for the page above
			d.handler.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), deviceKey{}, Device{ID: browserPrefix})))
			return
		}
		http.Error(w, "Open the link that your box shows under Settings, Computers at home.", http.StatusForbidden)
		return
	}
	d.handler.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), deviceKey{}, device)))
}

func (d *Door) browserDevice(r *http.Request) (Device, bool) {
	c, err := r.Cookie(browserCookie)
	if err != nil {
		return Device{}, false
	}
	id := []byte(browserPrefix + hashToken(c.Value))
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, v := range d.state.Devices {
		if subtle.ConstantTimeCompare([]byte(v.ID), id) == 1 {
			return v, true
		}
	}
	return Device{}, false
}

func (d *Door) letIn(w http.ResponseWriter, r *http.Request) {
	var in linkRequest
	if r.Method != http.MethodPost || r.Header.Get("Content-Type") != "application/json" || json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&in) != nil {
		http.Error(w, "not understood", http.StatusBadRequest)
		return
	}
	d.mu.Lock()
	until, ok := d.tokens[browserPrefix+in.Token]
	delete(d.tokens, browserPrefix+in.Token)
	d.mu.Unlock()
	if !ok || time.Now().After(until) {
		http.Error(w, "This link was used already, or is too old. Make a new one on your box.", http.StatusForbidden)
		return
	}
	secret := rand.Text() + rand.Text()
	if err := d.change(func(s *doorState) error {
		s.Devices = append(s.Devices, Device{ID: browserPrefix + hashToken(secret), Name: cleanName(in.Name), Added: time.Now().UTC()})
		return nil
	}); err != nil {
		http.Error(w, "The box could not save this device.", http.StatusInternalServerError)
		return
	}
	http.SetCookie(w, &http.Cookie{Name: browserCookie, Value: secret, Path: "/", Secure: true, HttpOnly: true, SameSite: http.SameSiteStrictMode, MaxAge: 400 * 24 * 3600})
	w.WriteHeader(http.StatusNoContent)
}

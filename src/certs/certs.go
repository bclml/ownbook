// Package certs gets and renews a free HTTPS certificate from Let's Encrypt for
// one web address.
//
// It proves that the address is ours by answering a question on port 80. The
// usual library for this (autocert) also handles addresses in other scripts
// and needs an extra dependency for it; write those in their xn-- form here.
package certs

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/bclml/yourbook/src/store"
	"golang.org/x/crypto/acme"
)

const (
	renewBefore = 30 * 24 * time.Hour
	lookAgain   = 12 * time.Hour
	tryAgain    = 30 * time.Minute // Let's Encrypt limits failed tries
)

// Keeper holds the certificate of one address.
type Keeper struct {
	domain, dir string
	// Say reports problems.
	say func(error)

	mu      sync.Mutex
	current *tls.Certificate
	answers map[string]string // by path, while proving the address
}

// Open loads the certificate kept in dir, if there is one.
func Open(domain, dir string, say func(error)) (*Keeper, error) {
	k := &Keeper{domain: domain, dir: dir, say: say, answers: map[string]string{}}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	cert, err := tls.LoadX509KeyPair(k.file("certificate.pem"), k.file("certificate.key"))
	if errors.Is(err, fs.ErrNotExist) {
		return k, nil
	}
	if err != nil { // damaged, and a new one is free
		say(fmt.Errorf("the certificate can't be read, so a new one is asked for: %w", err))
		return k, nil
	}
	if cert.Leaf != nil && cert.Leaf.VerifyHostname(domain) == nil {
		k.current = &cert
	}
	return k, nil
}

func (k *Keeper) file(name string) string { return filepath.Join(k.dir, name) }

// TLS is for the server on port 443.
func (k *Keeper) TLS() *tls.Config {
	return &tls.Config{MinVersion: tls.VersionTLS12, NextProtos: []string{"h2", "http/1.1"}, GetCertificate: func(h *tls.ClientHelloInfo) (*tls.Certificate, error) {
		k.mu.Lock()
		defer k.mu.Unlock()
		if !strings.EqualFold(strings.TrimSuffix(h.ServerName, "."), k.domain) {
			return nil, errors.New("another address")
		}
		if k.current == nil {
			return nil, errors.New("no certificate yet")
		}
		return k.current, nil
	}}
}

// Plain is for port 80. It answers the questions that prove the address is
// ours, and sends everyone else to HTTPS.
func (k *Keeper) Plain() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		k.mu.Lock()
		answer, ok := k.answers[r.URL.Path]
		k.mu.Unlock()
		if ok {
			w.Header().Set("Content-Type", "text/plain")
			fmt.Fprint(w, answer)
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "use HTTPS", http.StatusBadRequest)
			return
		}
		http.Redirect(w, r, "https://"+k.domain+r.URL.RequestURI(), http.StatusMovedPermanently)
	})
}

// Run keeps the certificate fresh until ctx ends.
func (k *Keeper) Run(ctx context.Context) {
	for {
		wait := lookAgain
		if k.due() {
			if err := k.renew(ctx); err != nil && ctx.Err() == nil {
				k.say(fmt.Errorf("could not get a certificate for %s: %w", k.domain, err))
				wait = tryAgain
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}

func (k *Keeper) due() bool {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.current == nil || k.current.Leaf == nil || time.Until(k.current.Leaf.NotAfter) < renewBefore
}

// key loads a key, or makes one.
func (k *Keeper) key(name string) (*ecdsa.PrivateKey, error) {
	data, err := os.ReadFile(k.file(name))
	if err == nil {
		block, _ := pem.Decode(data)
		if block == nil {
			return nil, errors.New(name + " is damaged")
		}
		return x509.ParseECPrivateKey(block.Bytes)
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	der, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return nil, err
	}
	return key, store.Replace(k.file(name), pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: der}))
}

// renew orders a certificate. The caller has accepted Let's Encrypt's terms.
func (k *Keeper) renew(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	account, err := k.key("account.key")
	if err != nil {
		return err
	}
	client := &acme.Client{Key: account, DirectoryURL: acme.LetsEncryptURL}
	if _, err := client.Register(ctx, &acme.Account{}, acme.AcceptTOS); err != nil && !errors.Is(err, acme.ErrAccountAlreadyExists) {
		return err
	}
	order, err := client.AuthorizeOrder(ctx, acme.DomainIDs(k.domain))
	if err != nil {
		return err
	}
	for _, address := range order.AuthzURLs {
		if err := k.prove(ctx, client, address); err != nil {
			return err
		}
	}
	if order, err = client.WaitOrder(ctx, order.URI); err != nil {
		return err
	}
	key, err := k.key("certificate.key")
	if err != nil {
		return err
	}
	request, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{DNSNames: []string{k.domain}}, key)
	if err != nil {
		return err
	}
	chain, _, err := client.CreateOrderCert(ctx, order.FinalizeURL, request, true)
	if err != nil {
		return err
	}
	var out []byte
	for _, der := range chain {
		out = append(out, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})...)
	}
	if err := store.Replace(k.file("certificate.pem"), out); err != nil {
		return err
	}
	cert, err := tls.LoadX509KeyPair(k.file("certificate.pem"), k.file("certificate.key"))
	if err != nil {
		return err
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	k.current = &cert
	return nil
}

func (k *Keeper) prove(ctx context.Context, client *acme.Client, address string) error {
	authorization, err := client.GetAuthorization(ctx, address)
	if err != nil || authorization.Status == acme.StatusValid {
		return err
	}
	for _, c := range authorization.Challenges {
		if c.Type != "http-01" {
			continue
		}
		answer, err := client.HTTP01ChallengeResponse(c.Token)
		if err != nil {
			return err
		}
		path := client.HTTP01ChallengePath(c.Token)
		k.mu.Lock()
		k.answers[path] = answer
		k.mu.Unlock()
		defer func() {
			k.mu.Lock()
			defer k.mu.Unlock()
			delete(k.answers, path)
		}()
		if _, err := client.Accept(ctx, c); err != nil {
			return err
		}
		_, err = client.WaitAuthorization(ctx, authorization.URI)
		return err
	}
	return errors.New("no way to prove the address over port 80")
}

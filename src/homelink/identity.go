// Package homelink lets other computers in the same home use a box. Each side
// has its own key. A one-time code introduces them, and from then on each
// accepts only the other's key.
package homelink

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"math/big"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/bclml/yourbook/src/codes"
	"github.com/bclml/yourbook/src/store"
)

const (
	// DefaultListen is where a box waits for computers at home. Only IPv4:
	// home routers don't pass it on from the internet.
	DefaultListen = "0.0.0.0:4751"

	keyFile      = "computer.key"
	codePrefix   = "yourbook-home:"
	maxCode      = 4096
	maxAddresses = 8
)

// certificate loads this computer's key, or makes one.
func certificate(dir string) (tls.Certificate, string, error) {
	fail := func(err error) (tls.Certificate, string, error) { return tls.Certificate{}, "", err }
	path := filepath.Join(dir, keyFile)
	seed, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		seed = make([]byte, ed25519.SeedSize)
		rand.Read(seed)
		if err = os.MkdirAll(dir, 0o700); err == nil {
			err = store.Replace(path, seed)
		}
	}
	if err != nil {
		return fail(err)
	}
	if len(seed) != ed25519.SeedSize {
		return fail(errors.New(path + " is damaged"))
	}
	key := ed25519.NewKeyFromSeed(seed)
	// Keys are compared directly, so nothing else in the certificate matters.
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "ownbook"},
		NotBefore: time.Unix(0, 0), NotAfter: time.Date(9999, 1, 1, 0, 0, 0, 0, time.UTC),
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, key.Public(), key)
	if err != nil {
		return fail(err)
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		return fail(err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key, Leaf: leaf}, pinOf(leaf), nil
}

// pinOf names a key.
func pinOf(c *x509.Certificate) string {
	sum := sha256.Sum256(c.RawSubjectPublicKeyInfo)
	return hex.EncodeToString(sum[:])
}

func peerPin(state *tls.ConnectionState) string {
	if state == nil || len(state.PeerCertificates) == 0 {
		return ""
	}
	return pinOf(state.PeerCertificates[0])
}

func validPin(s string) bool {
	raw, err := hex.DecodeString(s)
	return err == nil && len(raw) == sha256.Size
}

// code introduces a computer to a box.
type code struct {
	Addresses []string `json:"addresses"`
	Pin       string   `json:"pin"`
	Token     string   `json:"token"`
}

func (c code) String() string {
	data, _ := json.Marshal(c)
	return codePrefix + base64.RawURLEncoding.EncodeToString(data)
}

func parseCode(typed string) (code, error) {
	bad := errors.New("that isn't a complete code for connecting a computer")
	body, ok := strings.CutPrefix(codes.Clean(typed), codePrefix)
	if !ok || len(body) > maxCode {
		return code{}, bad
	}
	data, err := base64.RawURLEncoding.DecodeString(body)
	if err != nil {
		return code{}, bad
	}
	var c code
	if json.Unmarshal(data, &c) != nil || !validPin(c.Pin) || c.Token == "" || !validAddresses(c.Addresses) {
		return code{}, bad
	}
	return c, nil
}

func validAddresses(list []string) bool {
	for _, a := range list {
		if at, err := netip.ParseAddrPort(a); err != nil || !atHome(at.Addr()) {
			return false
		}
	}
	return len(list) <= maxAddresses
}

// atHome reports whether an address belongs to a home network.
func atHome(a netip.Addr) bool {
	a = a.Unmap()
	return a.Is4() && (a.IsPrivate() || a.IsLoopback() || a.IsLinkLocalUnicast())
}

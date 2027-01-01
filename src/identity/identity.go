// Package identity holds a person's YourBook identity: the signing authority
// for their own devices, and the overlay addresses derived from it.
package identity

import (
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/netip"
	"time"

	"github.com/slackhq/nebula/cert"
)

const (
	authorityLifetime = 50 * 365 * 24 * time.Hour
	deviceLifetime    = 365 * 24 * time.Hour
	maxNameLength     = 64
)

// Overlay is the private IPv6 range every YourBook device lives in.
var Overlay = netip.MustParsePrefix("fd6f:776e:626b::/48")

// Identity is a person's private identity. It signs only that person's devices.
type Identity struct {
	authority cert.Certificate
	key       ed25519.PrivateKey
	// former is the seed of the first identity, if this one replaced it. Files
	// stay locked with keys made from it, so none have to be locked again.
	former []byte
}

// Contact is the public half of an identity, safe to hand to a friend.
type Contact struct {
	authority cert.Certificate
}

// Device is the certificate and key that one device presents to its peers.
type Device struct {
	Address netip.Addr
	CertPEM string
	KeyPEM  string
}

// New creates an identity with a fresh signing key.
func New(name string) (*Identity, error) {
	if name == "" || len(name) > maxNameLength {
		return nil, fmt.Errorf("name must be 1 to %d bytes", maxNameLength)
	}
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	now := time.Now().Add(-time.Hour).Truncate(time.Second)
	authority, err := (&cert.TBSCertificate{
		Version:   cert.Version2,
		Curve:     cert.Curve_CURVE25519,
		Name:      name,
		IsCA:      true,
		NotBefore: now,
		NotAfter:  now.Add(authorityLifetime),
		PublicKey: pub,
	}).Sign(nil, cert.Curve_CURVE25519, key)
	if err != nil {
		return nil, fmt.Errorf("sign authority: %w", err)
	}
	return &Identity{authority: authority, key: key}, nil
}

// After creates an identity that replaces another one of the same person.
func After(old *Identity) (*Identity, error) {
	id, err := New(old.authority.Name())
	if err == nil {
		id.former = old.storageSeed()
	}
	return id, err
}

func (id *Identity) storageSeed() []byte {
	if id.former != nil {
		return id.former
	}
	return id.key.Seed()
}

// Contact returns the public half of the identity.
func (id *Identity) Contact() Contact { return Contact{authority: id.authority} }

// IssueDevice signs a certificate for one of this person's devices.
// Device number 0 is reserved.
func (id *Identity) IssueDevice(number uint16) (Device, error) {
	if number == 0 {
		return Device{}, errors.New("device number 0 is reserved")
	}
	return id.issue(deviceAddress(id.Contact().Range(), number))
}

func (id *Identity) issue(address netip.Addr) (Device, error) {
	key, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return Device{}, err
	}
	now := time.Now().Add(-time.Hour).Truncate(time.Second)
	if now.Before(id.authority.NotBefore()) {
		now = id.authority.NotBefore()
	}
	signed, err := (&cert.TBSCertificate{
		Version:   cert.Version2,
		Curve:     cert.Curve_CURVE25519,
		Name:      address.String(),
		Networks:  []netip.Prefix{netip.PrefixFrom(address, Overlay.Bits())},
		NotBefore: now,
		NotAfter:  now.Add(deviceLifetime),
		PublicKey: key.PublicKey().Bytes(),
	}).Sign(id.authority, cert.Curve_CURVE25519, id.key)
	if err != nil {
		return Device{}, fmt.Errorf("sign device: %w", err)
	}
	pem, err := signed.MarshalPEM()
	if err != nil {
		return Device{}, err
	}
	return Device{
		Address: address,
		CertPEM: string(pem),
		KeyPEM:  string(cert.MarshalPrivateKeyToPEM(cert.Curve_CURVE25519, key.Bytes())),
	}, nil
}

// ParseContact reads and verifies a contact received from someone else.
func ParseContact(pem string) (Contact, error) {
	c, rest, err := cert.UnmarshalCertificateFromPEM([]byte(pem))
	if err != nil {
		return Contact{}, fmt.Errorf("read contact: %w", err)
	}
	if len(rest) != 0 {
		return Contact{}, errors.New("contact has trailing data")
	}
	if !c.IsCA() || c.Curve() != cert.Curve_CURVE25519 || len(c.PublicKey()) != ed25519.PublicKeySize {
		return Contact{}, errors.New("contact is not a YourBook identity")
	}
	if !c.CheckSignature(c.PublicKey()) {
		return Contact{}, errors.New("contact signature is invalid")
	}
	if c.Expired(time.Now()) {
		return Contact{}, errors.New("contact has expired")
	}
	return Contact{authority: c}, nil
}

// Name is the display name the person chose. It is not unique or verified.
func (c Contact) Name() string { return c.authority.Name() }

// PEM returns the contact in the form ParseContact accepts.
func (c Contact) PEM() (string, error) {
	b, err := c.authority.MarshalPEM()
	return string(b), err
}

// Fingerprint identifies the signing authority.
func (c Contact) Fingerprint() (string, error) { return c.authority.Fingerprint() }

// Range is the block of addresses belonging to this person. It is derived from
// their public key, so nobody can choose to share another person's range.
func (c Contact) Range() netip.Prefix {
	sum := sha256.Sum256(append([]byte("ownbook address v1\x00"), c.authority.PublicKey()...))
	a := Overlay.Addr().As16()
	copy(a[6:14], sum[:8])
	return netip.PrefixFrom(netip.AddrFrom16(a), 112)
}

// DeviceAddress is the address of one of this person's devices.
func (c Contact) DeviceAddress(number uint16) netip.Addr {
	return deviceAddress(c.Range(), number)
}

func deviceAddress(r netip.Prefix, number uint16) netip.Addr {
	a := r.Addr().As16()
	a[14], a[15] = byte(number>>8), byte(number)
	return netip.AddrFrom16(a)
}

// Sign puts this person's name under something, such as a word about a seller.
// The label says what it is for, so that it can't be used as anything else.
func (id *Identity) Sign(label string, data []byte) []byte {
	return ed25519.Sign(id.key, statement(label, data))
}

// Signed reports whether this person signed it.
func (c Contact) Signed(label string, data, signature []byte) bool {
	return ed25519.Verify(ed25519.PublicKey(c.authority.PublicKey()), statement(label, data), signature)
}

func statement(label string, data []byte) []byte {
	return append([]byte("ownbook signed\x00"+label+"\x00"), data...)
}

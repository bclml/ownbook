package identity

import (
	"bytes"
	"crypto/ed25519"
	"crypto/hkdf"
	"crypto/sha256"
	"encoding/pem"
	"errors"
	"fmt"

	"github.com/slackhq/nebula/cert"
)

const formerBlock = "OWNBOOK FORMER KEY"

// ExportPrivate returns the whole identity, including its signing key. Whoever
// holds the result is this person, so it must only ever be stored encrypted.
func (id *Identity) ExportPrivate() ([]byte, error) {
	authority, err := id.authority.MarshalPEM()
	if err != nil {
		return nil, err
	}
	key := cert.MarshalSigningPrivateKeyToPEM(cert.Curve_CURVE25519, id.key)
	out := append(authority, key...)
	if id.former != nil {
		out = append(out, pem.EncodeToMemory(&pem.Block{Type: formerBlock, Bytes: id.former})...)
	}
	return out, nil
}

// ImportPrivate restores an identity from ExportPrivate.
func ImportPrivate(data []byte) (*Identity, error) {
	_, keyPEM, err := cert.UnmarshalCertificateFromPEM(data)
	if err != nil {
		return nil, fmt.Errorf("read identity: %w", err)
	}
	contact, err := ParseContact(string(data[:len(data)-len(keyPEM)]))
	if err != nil {
		return nil, err
	}
	raw, rest, curve, err := cert.UnmarshalSigningPrivateKeyFromPEM(keyPEM)
	if err != nil {
		return nil, fmt.Errorf("read identity key: %w", err)
	}
	var former []byte
	if block, after := pem.Decode(rest); block != nil && block.Type == formerBlock && len(block.Bytes) == ed25519.SeedSize {
		former, rest = block.Bytes, after
	}
	if len(rest) != 0 || curve != cert.Curve_CURVE25519 || len(raw) != ed25519.PrivateKeySize {
		return nil, errors.New("identity key is malformed")
	}
	// Rebuild from the seed so a mismatched public half cannot slip through.
	key := ed25519.NewKeyFromSeed(raw[:ed25519.SeedSize])
	if !bytes.Equal(key.Public().(ed25519.PublicKey), contact.authority.PublicKey()) {
		return nil, errors.New("identity key does not match its certificate")
	}
	return &Identity{authority: contact.authority, key: key, former: former}, nil
}

// BackupKey derives the key that encrypts this person's backups. Recovering the
// identity therefore also recovers the ability to read them.
func (id *Identity) BackupKey() ([]byte, error) {
	return hkdf.Key(sha256.New, id.storageSeed(), nil, "ownbook backup key v1", 32)
}

// OnionSeed derives this person's private Tor address, so it stays the same
// after they recover on another computer.
func (id *Identity) OnionSeed() ([]byte, error) {
	return hkdf.Key(sha256.New, id.key.Seed(), nil, "ownbook onion key v1", ed25519.SeedSize)
}

// SectionKey derives the key for this person's settings and history.
func (id *Identity) SectionKey() ([]byte, error) {
	return hkdf.Key(sha256.New, id.storageSeed(), nil, "ownbook section key v1", 32)
}

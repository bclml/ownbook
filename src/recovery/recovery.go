// Package recovery lets friends bring an identity back together.
//
// It also opens backups from before version 0.1.6, which were locked with a
// code printed on paper. The password does that now, see package home.
package recovery

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base32"
	"errors"
	"strings"
)

const (
	secretSize  = 20 // 160 random bits, 32 characters
	checkLength = 4
	groupLength = 4
	header      = "OWNBOOK-RECOVERY-1\n"
	saltSize    = 32
)

// The alphabet leaves out I, L, O and U, which are easily misread.
var encoding = base32.NewEncoding("0123456789ABCDEFGHJKMNPQRSTVWXYZ").WithPadding(base32.NoPadding)

var (
	// ErrMistyped means the code itself is wrong, before any backup is tried.
	ErrMistyped = errors.New("recovery code is mistyped")
	// ErrCannotOpen means the code is well formed but does not open this backup.
	ErrCannotOpen = errors.New("this code does not open this backup, or the backup is damaged")
)

// Code is the secret that opens a backup.
type Code struct{ secret [secretSize]byte }

// NewCode makes a random code.
func NewCode() (Code, error) {
	var c Code
	_, err := rand.Read(c.secret[:])
	return c, err
}

// String formats the code for printing, in groups of four characters.
func (c Code) String() string {
	s := encoding.EncodeToString(c.secret[:]) + c.check()
	var groups []string
	for ; len(s) > 0; s = s[groupLength:] {
		groups = append(groups, s[:groupLength])
	}
	return strings.Join(groups, "-")
}

func (c Code) check() string {
	sum := sha256.Sum256(append([]byte("ownbook code check\x00"), c.secret[:]...))
	return encoding.EncodeToString(sum[:])[:checkLength]
}

// ParseCode reads a typed code, forgiving case, spacing and lookalike letters.
func ParseCode(typed string) (Code, error) {
	s := strings.NewReplacer("-", "", " ", "", "\t", "", "\r", "", "\n", "",
		"O", "0", "I", "1", "L", "1").Replace(strings.ToUpper(typed))
	body := len(s) - checkLength
	if body != encoding.EncodedLen(secretSize) {
		return Code{}, ErrMistyped
	}
	raw, err := encoding.DecodeString(s[:body])
	if err != nil {
		return Code{}, ErrMistyped
	}
	c := Code{secret: [secretSize]byte(raw)}
	if c.check() != s[body:] {
		return Code{}, ErrMistyped
	}
	return c, nil
}

// Seal encrypts a backup. Each call uses a fresh salt, and so a fresh key.
func (c Code) Seal(plain []byte) ([]byte, error) {
	salt := make([]byte, saltSize)
	if _, err := rand.Read(salt); err != nil {
		return nil, err
	}
	aead, err := c.cipher(salt)
	if err != nil {
		return nil, err
	}
	return aead.Seal(append([]byte(header), salt...), nil, plain, []byte(header)), nil
}

// Coded reports whether a backup was locked with a printed code.
func Coded(sealed []byte) bool { return bytes.HasPrefix(sealed, []byte(header)) }

// Open decrypts a backup made by Seal.
func (c Code) Open(sealed []byte) ([]byte, error) {
	rest, ok := bytes.CutPrefix(sealed, []byte(header))
	if !ok || len(rest) < saltSize {
		return nil, errors.New("this is not an Ownbook recovery backup")
	}
	aead, err := c.cipher(rest[:saltSize])
	if err != nil {
		return nil, err
	}
	plain, err := aead.Open(nil, nil, rest[saltSize:], []byte(header))
	if err != nil {
		return nil, ErrCannotOpen
	}
	return plain, nil
}

func (c Code) cipher(salt []byte) (cipher.AEAD, error) {
	// The code is fully random, so it needs no deliberately slow derivation.
	key, err := hkdf.Key(sha256.New, c.secret[:], salt, "ownbook recovery backup v1", 32)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCMWithRandomNonce(block)
}

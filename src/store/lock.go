package store

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
)

// Lock encrypts what is stored.
type Lock struct {
	Key []byte // 32 bytes
	// AcceptPlain also reads files from before they were encrypted.
	AcceptPlain bool
	// Renames replaces people's old fingerprints by their new ones in all that
	// is read.
	Renames [][2]string
}

func (l Lock) cipher() (cipher.AEAD, error) {
	block, err := aes.NewCipher(l.Key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCMWithRandomNonce(block)
}

var errDamaged = errors.New("damaged, or belongs to someone else")

// seal makes one line of text. The label ties it to its place.
func (l Lock) seal(label string, plain []byte) ([]byte, error) {
	c, err := l.cipher()
	if err != nil {
		return nil, err
	}
	return base64.RawStdEncoding.AppendEncode(nil, c.Seal(nil, nil, plain, []byte(label))), nil
}

func (l Lock) open(label string, line []byte) ([]byte, error) {
	plain, err := l.unseal(label, line)
	for _, r := range l.Renames { // in order, as someone can be renamed twice
		plain = bytes.ReplaceAll(plain, []byte(r[0]), []byte(r[1]))
	}
	return plain, err
}

// Seal locks something to send away.
func (l Lock) Seal(label string, plain []byte) ([]byte, error) { return l.seal(label, plain) }

// Open opens what Seal made.
func (l Lock) Open(label string, line []byte) ([]byte, error) { return l.open(label, line) }

func (l Lock) unseal(label string, line []byte) ([]byte, error) {
	if l.AcceptPlain && len(line) > 0 && line[0] == '{' {
		return line, nil
	}
	c, err := l.cipher()
	if err != nil {
		return nil, err
	}
	raw, err := base64.RawStdEncoding.AppendDecode(nil, line)
	if err != nil {
		return nil, errDamaged
	}
	plain, err := c.Open(nil, nil, raw, []byte(label))
	if err != nil {
		return nil, errDamaged
	}
	return plain, nil
}

// Read reads a whole locked file.
func (l Lock) Read(path, label string) ([]byte, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	plain, err := l.open(label, data)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	return plain, nil
}

// Write replaces a whole locked file.
func (l Lock) Write(path, label string, plain []byte) error {
	line, err := l.seal(label, plain)
	if err != nil {
		return err
	}
	return Replace(path, line)
}

// Replace writes a file in one step, so a power cut leaves either the old
// content or the new.
func Replace(path string, data []byte) error {
	f, err := os.OpenFile(path+".new", os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if err = errors.Join(err, f.Sync(), f.Close()); err != nil {
		return err
	}
	return Again(func() error { return os.Rename(path+".new", path) })
}

// Encrypt locks a file that may still be plain.
func (l Lock) Encrypt(path, label string) error {
	plain, err := l.Read(path, label)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	return l.Write(path, label, plain)
}

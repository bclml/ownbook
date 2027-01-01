package recovery

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"strings"
)

// Recovery with trusted friends. A random key locks the identity, and is split
// so that any two friends' shares give it back while one alone says nothing at
// all (Shamir's secret sharing, over bytes).

// Share is one friend's part: their number, then one byte for each secret byte.
type Share []byte

// Split makes shares, of which any two give back the secret.
func Split(secret []byte, shares int) ([]Share, error) {
	if len(secret) == 0 || shares < 2 || shares > 255 {
		return nil, errors.New("need 2 to 255 shares")
	}
	// For each byte a random line goes through the secret at 0. Two points
	// give the line. One point fits every possible secret equally well.
	slope := make([]byte, len(secret))
	rand.Read(slope)
	out := make([]Share, shares)
	for i := range out {
		x := byte(i + 1)
		out[i] = Share{x}
		for j := range secret {
			out[i] = append(out[i], secret[j]^times(slope[j], x))
		}
	}
	return out, nil
}

// Combine gives back the secret from two different shares.
func Combine(a, b Share) ([]byte, error) {
	if len(a) < 2 || len(a) != len(b) || a[0] == b[0] || a[0] == 0 || b[0] == 0 {
		return nil, errors.New("these two parts don't fit together")
	}
	// The value at 0 of the line through both points.
	d := inverse(a[0] ^ b[0])
	wa, wb := times(b[0], d), times(a[0], d)
	out := make([]byte, len(a)-1)
	for i := range out {
		out[i] = times(a[i+1], wa) ^ times(b[i+1], wb)
	}
	return out, nil
}

// times multiplies in the field that AES uses, without branches or tables that
// could give the secret away through timing.
func times(a, b byte) byte {
	var out byte
	for range 8 {
		out ^= a & -(b & 1)
		a = a<<1 ^ 0x1b&-(a>>7)
		b >>= 1
	}
	return out
}

func inverse(a byte) byte { // a to the power 254
	out := byte(1)
	for range 7 {
		a = times(a, a)
		out = times(out, a)
	}
	return out
}

const (
	askPrefix   = "yourbook-help:"
	replyPrefix = "yourbook-share:"
	maxReply    = 16 << 20
)

// NewAsk makes a request for friends' help. Only the key can open the replies.
func NewAsk() (key []byte, text string, err error) {
	k, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return nil, "", err
	}
	return k.Bytes(), AskText(k), nil
}

// AskText is what to send to friends.
func AskText(k *ecdh.PrivateKey) string {
	return askPrefix + base64.RawURLEncoding.EncodeToString(k.PublicKey().Bytes())
}

func parseAsk(text string) (*ecdh.PublicKey, error) {
	body, ok := strings.CutPrefix(strings.Join(strings.Fields(text), ""), askPrefix)
	if !ok {
		return nil, fmt.Errorf("this is not a request for help; it starts with %s", askPrefix)
	}
	raw, err := base64.RawURLEncoding.DecodeString(body)
	if err != nil {
		return nil, errors.New("part of the request is missing")
	}
	return ecdh.X25519().NewPublicKey(raw)
}

// CheckNumber is read out on a call, so a friend knows the request was not made
// by someone else.
func CheckNumber(ask string) (string, error) {
	key, err := parseAsk(ask)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(append([]byte("ownbook help check\x00"), key.Bytes()...))
	n := binary.BigEndian.Uint64(sum[:]) % 1_000_000_000_000
	return fmt.Sprintf("%04d %04d %04d", n/100_000_000, n/10_000%10_000, n%10_000), nil
}

func replyLock(shared, from, to []byte) (cipher.AEAD, error) {
	key, err := hkdf.Key(sha256.New, shared, append(bytes.Clone(from), to...), "ownbook help reply v1", 32)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCMWithRandomNonce(block)
}

// Reply seals something for the person who asked.
func Reply(ask string, plain []byte) (string, error) {
	to, err := parseAsk(ask)
	if err != nil {
		return "", err
	}
	mine, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return "", err
	}
	shared, err := mine.ECDH(to)
	if err != nil {
		return "", err
	}
	from := mine.PublicKey().Bytes()
	lock, err := replyLock(shared, from, to.Bytes())
	if err != nil {
		return "", err
	}
	return replyPrefix + base64.RawURLEncoding.EncodeToString(append(from, lock.Seal(nil, nil, plain, nil)...)), nil
}

// OpenReply opens what a friend sent back.
func OpenReply(key []byte, text string) ([]byte, error) {
	body, ok := strings.CutPrefix(strings.Join(strings.Fields(text), ""), replyPrefix)
	if !ok || len(body) > maxReply {
		return nil, fmt.Errorf("this is not a friend's answer; it starts with %s", replyPrefix)
	}
	raw, err := base64.RawURLEncoding.DecodeString(body)
	if err != nil || len(raw) < 32 {
		return nil, errors.New("part of the answer is missing")
	}
	k, err := ecdh.X25519().NewPrivateKey(key)
	if err != nil {
		return nil, err
	}
	from, err := ecdh.X25519().NewPublicKey(raw[:32])
	if err != nil {
		return nil, err
	}
	shared, err := k.ECDH(from)
	if err != nil {
		return nil, err
	}
	lock, err := replyLock(shared, raw[:32], k.PublicKey().Bytes())
	if err != nil {
		return nil, err
	}
	plain, err := lock.Open(nil, nil, raw[32:], nil)
	if err != nil {
		return nil, errors.New("this answer is for another request; send your friend the newest one")
	}
	return plain, nil
}

// ReplacementSeed derives the key that can replace this person's identity. It
// comes from the printed code, so it is not on the box for a thief to find.
func (c Code) ReplacementSeed() ([]byte, error) {
	return hkdf.Key(sha256.New, c.secret[:], nil, "ownbook replacement key v1", 32)
}

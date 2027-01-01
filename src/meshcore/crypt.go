package meshcore

import (
	"bytes"
	"crypto/aes"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/binary"
	"errors"
	"math/big"
	"strings"
	"unicode/utf8"
)

// This is MeshCore's cryptography, and not what YourBook uses between boxes: a
// short key check and no protection of old messages if a key is ever stolen.
// It has to be exactly this, or other radios wouldn't understand.

// newSeed makes the secret a node's key is made from. MeshCore keeps keys that
// start with these two bytes for itself.
func newSeed() []byte {
	for {
		seed := make([]byte, ed25519.SeedSize)
		rand.Read(seed)
		if first := publicOf(seed)[0]; first != 0 && first != 0xFF {
			return seed
		}
	}
}

func publicOf(seed []byte) ed25519.PublicKey {
	return ed25519.NewKeyFromSeed(seed).Public().(ed25519.PublicKey)
}

var prime = new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), 255), big.NewInt(19))

// montgomery turns a key for signing into the same key for locking:
// u = (1+y) / (1-y).
func montgomery(public []byte) (*ecdh.PublicKey, error) {
	if len(public) != ed25519.PublicKeySize {
		return nil, errors.New("not a MeshCore key")
	}
	b := bytes.Clone(public)
	b[31] &= 0x7F
	flip(b)
	y, one := new(big.Int).SetBytes(b), big.NewInt(1)
	under := new(big.Int).Sub(one, y)
	if under.Mod(under, prime); under.Sign() == 0 {
		return nil, errors.New("not a MeshCore key")
	}
	u := new(big.Int).Add(one, y)
	u.Mod(u.Mul(u, under.ModInverse(under, prime)), prime)
	out := u.FillBytes(make([]byte, 32))
	flip(out)
	return ecdh.X25519().NewPublicKey(out)
}

func flip(b []byte) {
	for i, j := 0, len(b)-1; i < j; i, j = i+1, j-1 {
		b[i], b[j] = b[j], b[i]
	}
}

// sharedWith is the secret that two people get from their own key and the
// other's public one.
func sharedWith(seed, other []byte) ([]byte, error) {
	half := sha512.Sum512(seed) // the curve code sets the few bits that must be set
	mine, err := ecdh.X25519().NewPrivateKey(half[:32])
	if err != nil {
		return nil, err
	}
	theirs, err := montgomery(other)
	if err != nil {
		return nil, err
	}
	return mine.ECDH(theirs)
}

// seal locks plain: a check of two bytes, then blocks of 16 filled with zeros.
func seal(secret, plain []byte) []byte {
	block, err := aes.NewCipher(secret[:16])
	if err != nil {
		panic(err) // only for a wrong length
	}
	out := make([]byte, 2+(len(plain)+15)/16*16)
	copy(out[2:], plain)
	for at := 2; at < len(out); at += 16 {
		block.Encrypt(out[at:at+16], out[at:at+16])
	}
	copy(out, checkOf(secret, out[2:]))
	return out
}

func checkOf(secret, data []byte) []byte {
	h := hmac.New(sha256.New, secret)
	h.Write(data)
	return h.Sum(nil)[:2]
}

// unseal gives back what was locked, with zeros after it.
func unseal(secret, data []byte) ([]byte, bool) {
	if len(data) < 18 || (len(data)-2)%16 != 0 || !hmac.Equal(data[:2], checkOf(secret, data[2:])) {
		return nil, false
	}
	block, err := aes.NewCipher(secret[:16])
	if err != nil {
		return nil, false
	}
	out := make([]byte, len(data)-2)
	for at := 0; at < len(out); at += 16 {
		block.Decrypt(out[at:at+16], data[2+at:2+at+16])
	}
	return out, true
}

// The flags in an introduction, above four bits that say what it is.
const (
	chatNode   = 1
	hasPlace   = 0x10
	hasExtra1  = 0x20
	hasExtra2  = 0x40
	hasName    = 0x80
	maxAdvert  = 32
	maxName    = maxAdvert - 1
	wrongChars = `[]\:,?*`
)

type advert struct {
	key  []byte
	at   uint32
	kind byte
	name string
}

// introduce makes the payload that tells everyone who someone is.
func introduce(seed []byte, at uint32, name string) []byte {
	key := ed25519.NewKeyFromSeed(seed)
	about := append([]byte{chatNode | hasName}, name...)
	out := binary.LittleEndian.AppendUint32(bytes.Clone(key.Public().(ed25519.PublicKey)), at)
	signed := ed25519.Sign(key, append(bytes.Clone(out), about...))
	return append(append(out, signed...), about...)
}

// readAdvert also checks that whoever it is about made it.
func readAdvert(data []byte) (a advert, ok bool) {
	const start = 32 + 4 + 64
	if len(data) <= start {
		return a, false
	}
	about := data[start:min(len(data), start+maxAdvert)]
	if !ed25519.Verify(data[:32], append(bytes.Clone(data[:36]), about...), data[36:start]) {
		return a, false
	}
	a.key, a.at, a.kind = bytes.Clone(data[:32]), binary.LittleEndian.Uint32(data[32:]), about[0]&15
	skip := 1
	for flag, size := range map[byte]int{hasPlace: 8, hasExtra1: 2, hasExtra2: 2} {
		if about[0]&flag != 0 {
			skip += size
		}
	}
	if about[0]&hasName == 0 || skip >= len(about) {
		return a, false
	}
	a.name = CleanName(string(about[skip:]))
	return a, a.name != ""
}

// CleanName leaves out what MeshCore names can't have, and what doesn't fit.
func CleanName(name string) string {
	name = strings.Map(func(r rune) rune {
		if r < ' ' || r == 0x7F || r == utf8.RuneError || strings.ContainsRune(wrongChars, r) {
			return -1
		}
		return r
	}, name)
	return strings.TrimSpace(cut(strings.TrimSpace(name), maxName))
}

// cut shortens text to a number of bytes, without leaving half a letter.
func cut(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

// Channel is a chat for everyone who has its key.
type Channel struct {
	Name string `json:"name"`
	Key  []byte `json:"key"` // 16 or 32 bytes
}

// public is the channel every MeshCore radio starts with. Its key is no secret.
var public = Channel{"Public", []byte{0x8b, 0x33, 0x87, 0xe9, 0xc5, 0xcd, 0xea, 0x6a, 0xc9, 0xe5, 0xed, 0xba, 0xa1, 0x15, 0xcd, 0x72}}

// topic is a channel that anyone can join by its name, such as "#hiking".
func topic(name string) Channel {
	sum := sha256.Sum256([]byte(name))
	return Channel{name, sum[:16]}
}

func (c Channel) hash() byte { sum := sha256.Sum256(c.Key); return sum[0] }

// secret is the key as the check uses it, always 32 bytes.
func (c Channel) secret() []byte { return append(bytes.Clone(c.Key), make([]byte, 32-len(c.Key))...) }

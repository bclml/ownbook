// Package invite lets two people become friends by swapping two codes, with no
// server involved.
package invite

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/bclml/yourbook/src/codes"
	"github.com/bclml/yourbook/src/identity"
)

const (
	invitePrefix = "yourbook-invite:"
	replyPrefix  = "yourbook-reply:"
	maxCode      = 8 << 10
	// Lifetime is how long an invite can be answered.
	Lifetime = 7 * 24 * time.Hour
)

// Card introduces a box: who owns it and where to find it.
type Card struct {
	Contact   string   `json:"contact"`
	Endpoints []string `json:"endpoints"`
	Helper    bool     `json:"helper,omitempty"`
	Onion     string   `json:"onion,omitempty"` // private Tor address, if the box has one
	// Radio is the name of their HopCell radio, if they have one. Neighbours
	// reach each other through them, see package neighbour.
	Radio string `json:"radio,omitempty"`
	// Helpers are addresses of friends' boxes that keep a notice board.
	Helpers []string `json:"helpers,omitempty"`
}

// Code is an invite, or the reply to one.
type Code struct {
	Card    Card      `json:"card"`
	Token   string    `json:"token"`
	Expires time.Time `json:"expires"`
}

// New makes an invite. Keep the token until the reply arrives.
func New(card Card) Code {
	return Code{Card: card, Token: rand.Text(), Expires: time.Now().Add(Lifetime).UTC().Truncate(time.Second)}
}

// Reply answers an invite with this person's own card.
func (c Code) Reply(card Card) Code { return Code{Card: card, Token: c.Token, Expires: c.Expires} }

// Invite formats the code to send first.
func (c Code) Invite() (string, error) { return c.encode(invitePrefix) }

// ReplyText formats the code to send back.
func (c Code) ReplyText() (string, error) { return c.encode(replyPrefix) }

func (c Code) encode(prefix string) (string, error) {
	data, err := json.Marshal(c)
	return prefix + base64.RawURLEncoding.EncodeToString(data), err
}

// ParseInvite reads an invite and checks who it is from.
func ParseInvite(text string) (Code, identity.Contact, error) {
	return parse(text, invitePrefix, replyPrefix, "this is a reply code, not an invite")
}

// ParseReply reads a reply and checks who it is from.
func ParseReply(text string) (Code, identity.Contact, error) {
	return parse(text, replyPrefix, invitePrefix, "this is an invite, not a reply code")
}

func parse(text, prefix, other, mixedUp string) (Code, identity.Contact, error) {
	fail := func(err error) (Code, identity.Contact, error) { return Code{}, identity.Contact{}, err }
	text = codes.Clean(text)
	if len(text) > maxCode {
		return fail(errors.New("the code is too long"))
	}
	if strings.HasPrefix(text, other) {
		return fail(errors.New(mixedUp))
	}
	body, ok := strings.CutPrefix(text, prefix)
	if !ok {
		return fail(fmt.Errorf("the code should start with %q", prefix))
	}
	data, err := base64.RawURLEncoding.DecodeString(body)
	if err != nil {
		return fail(errors.New("the code is incomplete or damaged"))
	}
	var c Code
	if err := json.Unmarshal(data, &c); err != nil || c.Token == "" {
		return fail(errors.New("the code is incomplete or damaged"))
	}
	if time.Now().After(c.Expires) {
		return fail(errors.New("the code has expired; ask for a new one"))
	}
	contact, err := identity.ParseContact(c.Card.Contact)
	if err != nil {
		return fail(err)
	}
	return c, contact, nil
}

// SafetyNumber is the same on both friends' screens. If it differs, someone
// changed the codes on the way.
func SafetyNumber(a, b identity.Contact) (string, error) {
	fa, err := a.Fingerprint()
	if err != nil {
		return "", err
	}
	fb, err := b.Fingerprint()
	if err != nil {
		return "", err
	}
	pair := []string{fa, fb}
	slices.Sort(pair)
	sum := sha256.Sum256([]byte("ownbook safety number\x00" + strings.Join(pair, "\x00")))
	groups := make([]string, 6)
	for i := range groups {
		groups[i] = fmt.Sprintf("%05d", binary.BigEndian.Uint32(sum[i*4:])%100000)
	}
	return strings.Join(groups, " "), nil
}

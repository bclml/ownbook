package box

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/bclml/yourbook/src/identity"
	"github.com/bclml/yourbook/src/invite"
	"github.com/bclml/yourbook/src/mesh"
	"github.com/bclml/yourbook/src/netinfo"
	"github.com/bclml/yourbook/src/share"
	"github.com/bclml/yourbook/src/tor"
)

const (
	helloTimeout = 10 * time.Second
	maxHello     = 512 << 10
	maxInvites   = 50
)

// Friend is a friend as shown to the owner.
type Friend struct {
	ID           string         `json:"id"`
	Name         string         `json:"name"`
	Switches     share.Switches `json:"switches"`
	Seen         time.Time      `json:"seen"`
	Helper       bool           `json:"helper"`
	SafetyNumber string         `json:"safetyNumber"`
	Untold       bool           `json:"untold,omitempty"` // needs a new invite
	Connection   string         `json:"connection"`       // "near", "direct", "helped" or empty
}

func (b *Box) card() (invite.Card, error) {
	pem, err := b.owner.PEM()
	if err != nil {
		return invite.Card{}, err
	}
	radio := b.ownRadio()
	b.mu.Lock()
	defer b.mu.Unlock()
	return invite.Card{Radio: radio, Contact: pem, Endpoints: slices.Clone(b.endpoints), Helper: b.runningHelper, Onion: b.onion, Helpers: b.helpersForFriends()}, nil
}

// connect applies a saved friend to the running network.
func (b *Box) connect(c identity.Contact, f *friend) error {
	if err := b.node.SetFriend(c, f.Switches); err != nil {
		return err
	}
	if b.opts.Near != nil {
		b.opts.Near.Call() // perhaps they are next door
	}
	return b.node.SetReach(c, mesh.Reach{
		Endpoints: netinfo.Clean(f.Card.Endpoints, identity.Overlay), Helper: f.Card.Helper,
	})
}

// Invite makes a code to send to someone, and remembers what they will be
// allowed to see once they reply.
func (b *Box) Invite(s share.Switches) (string, error) {
	card, err := b.card()
	if err != nil {
		return "", err
	}
	card.Helpers = b.helpersForInvite()
	code := invite.New(card)
	if err := b.change(func(st *settings) error {
		for token, open := range st.Invites {
			if time.Now().After(open.Expires) {
				delete(st.Invites, token)
			}
		}
		if len(st.Invites) >= maxInvites {
			return errors.New("too many unanswered invites; wait for some to expire")
		}
		st.Invites[code.Token] = openInvite{Expires: code.Expires, Switches: s.Clone()}
		return nil
	}); err != nil {
		return "", err
	}
	return code.Invite()
}

// Join accepts someone's invite and returns the code to send back to them.
func (b *Box) Join(text string, s share.Switches) (string, error) {
	code, c, err := invite.ParseInvite(text)
	if err != nil {
		return "", err
	}
	if err := b.add(c, code, s, nil); err != nil {
		return "", err
	}
	card, err := b.card()
	if err != nil {
		return "", err
	}
	return code.Reply(card).ReplyText()
}

// Accept finishes an invite this box sent. Each invite works once.
func (b *Box) Accept(text string) error {
	code, c, err := invite.ParseReply(text)
	if err != nil {
		return err
	}
	b.mu.Lock()
	open, ok := b.settings.Invites[code.Token]
	b.mu.Unlock()
	if !ok || time.Now().After(open.Expires) {
		return errors.New("this reply does not match an open invite; it may already have been used")
	}
	return b.add(c, code, open.Switches, func(st *settings) error {
		if _, ok := st.Invites[code.Token]; !ok {
			return errors.New("this invite has already been used")
		}
		delete(st.Invites, code.Token)
		return nil
	})
}

func (b *Box) add(c identity.Contact, code invite.Code, s share.Switches, also func(*settings) error) error {
	id, err := c.Fingerprint()
	if err != nil {
		return err
	}
	if mine, err := b.owner.Fingerprint(); err != nil || mine == id {
		return errors.Join(err, errors.New("this code is your own; send it to a friend"))
	}
	card := code.Card
	card.Endpoints = netinfo.Clean(card.Endpoints, identity.Overlay)
	card.Helpers, card.Radio = cleanHelpers(card.Helpers), cleanRadio(card.Radio)
	f, asking := &friend{Card: card, Switches: s.Clone(), Secret: code.Token}, false
	if err := b.change(func(st *settings) error {
		if also != nil {
			if err := also(st); err != nil {
				return err
			}
		}
		if _, known := st.Friends[id]; b.young && !known {
			if len(st.Asking) >= maxInvites {
				return errors.New("too many friends are waiting for approval")
			}
			if st.Asking == nil {
				st.Asking = map[string]*friend{}
			}
			st.Asking[id], asking = f, true
			return nil
		}
		st.Friends[id] = f
		return nil
	}); err != nil || asking {
		return err
	}
	defer b.Wake()
	return errors.Join(b.connect(c, f), b.opts.Link.Met(card.Radio))
}

// SetSwitches changes what a friend can see, effective at once.
func (b *Box) SetSwitches(id string, s share.Switches) error {
	c, err := b.find(id)
	if err != nil {
		return err
	}
	// The network comes first: if saving fails, the friend has less access
	// until restart rather than more than the owner chose.
	if err := b.node.SetFriend(c, s); err != nil {
		return err
	}
	return b.change(func(st *settings) error {
		f, ok := st.Friends[id]
		if !ok {
			return errors.New("no such friend")
		}
		f.Switches = s.Clone()
		return nil
	})
}

// Remove ends a friendship from this side.
func (b *Box) Remove(id string) error {
	c, err := b.find(id)
	if err != nil {
		return err
	}
	if err := b.node.RemoveFriend(c); err != nil {
		return err
	}
	radio := ""
	return errors.Join(b.forgetRescue(id), b.change(func(st *settings) error {
		if f := st.Friends[id]; f != nil {
			radio = f.Card.Radio
		}
		delete(st.Friends, id)
		return nil
	}), b.opts.Link.Left(radio))
}

func (b *Box) find(id string) (identity.Contact, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	f, ok := b.settings.Friends[id]
	if !ok {
		return identity.Contact{}, errors.New("no such friend")
	}
	return identity.ParseContact(f.Card.Contact)
}

// Friends lists friends by name.
func (b *Box) Friends() ([]Friend, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := []Friend{}
	for id, f := range b.settings.Friends {
		c, err := identity.ParseContact(f.Card.Contact)
		if err != nil {
			return nil, err
		}
		number, err := invite.SafetyNumber(b.owner, c)
		if err != nil {
			return nil, err
		}
		out = append(out, Friend{
			ID: id, Name: c.Name(), Switches: f.Switches.Clone(), Seen: f.Seen,
			Helper: f.Card.Helper, Untold: f.Untold, SafetyNumber: number, Connection: b.connection(c),
		})
	}
	slices.SortFunc(out, func(x, y Friend) int {
		return strings.Compare(strings.ToLower(x.Name)+x.ID, strings.ToLower(y.Name)+y.ID)
	})
	return out, nil
}

func (b *Box) connection(c identity.Contact) string {
	switch {
	case !b.node.Connected(c):
		return ""
	case b.node.Relayed(c.DeviceAddress(boxNumber)):
		return "helped"
	}
	if id, err := c.Fingerprint(); err == nil {
		if way := b.nearAt(id, b.node.At(c)); way != "" {
			return way
		}
	}
	return "direct"
}

// serveHello tells friends where this box is now, so they can still find it
// after an internet address changes.
func (b *Box) serveHello() error {
	l, err := b.node.Listen(share.Hello)
	if err != nil {
		return err
	}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /hello", func(w http.ResponseWriter, r *http.Request) {
		address, err := netip.ParseAddrPort(r.RemoteAddr)
		if err != nil {
			http.Error(w, "who are you?", http.StatusBadRequest)
			return
		}
		c, ok := b.node.FriendAt(address.Addr(), share.Hello)
		if !ok {
			http.Error(w, "not a friend", http.StatusForbidden)
			return
		}
		id, err := c.Fingerprint()
		if err != nil {
			http.Error(w, "not ready", http.StatusInternalServerError)
			return
		}
		theirs, err := b.learn(c, http.MaxBytesReader(w, r.Body, maxHello))
		if err != nil {
			http.Error(w, "not understood", http.StatusBadRequest)
			return
		}
		card, err := b.card()
		if err != nil {
			http.Error(w, "not ready", http.StatusInternalServerError)
			return
		}
		carry := b.vouched(id, theirs.Vouch)
		json.NewEncoder(w).Encode(greeting{Card: card, Time: time.Now().UTC(), Notes: b.passOn(id, theirs), Carry: carry, Replace: b.home.ReplacementPublic()})
	})
	b.doors(mux)
	b.hello = &http.Server{
		Handler: mux, ReadTimeout: helloTimeout, WriteTimeout: helloTimeout,
		IdleTimeout: helloTimeout, MaxHeaderBytes: 8 << 10,
	}
	go b.hello.Serve(l)
	return nil
}

// learn records where a friend's box says it is. The name and key a friend was
// added with never change.
func (b *Box) learn(c identity.Contact, from io.Reader) (greeting, error) {
	var card greeting
	if err := json.NewDecoder(from).Decode(&card); err != nil {
		return card, err
	}
	id, err := c.Fingerprint()
	if err != nil {
		return card, err
	}
	endpoints := netinfo.Clean(card.Endpoints, identity.Overlay)
	b.heardFrom(id, card)
	if b.nothingNew(id, endpoints, card) {
		return card, nil
	}
	moved := false
	if err := b.change(func(st *settings) error {
		f, ok := st.Friends[id]
		if !ok {
			return errors.New("no such friend")
		}
		f.Seen, f.Untold = time.Now().UTC(), false
		// Only the first key counts. A thief could send another one.
		if raw, err := hex.DecodeString(card.Replace); f.Replace == "" && err == nil && len(raw) == ed25519.PublicKeySize {
			f.Replace = card.Replace
		}
		if tor.ValidAddress(card.Onion) {
			f.Card.Onion = card.Onion
		}
		f.Card.Helpers, f.Card.Radio = cleanHelpers(card.Helpers), cleanRadio(card.Radio)
		if len(endpoints) > 0 && !slices.Equal(endpoints, f.Card.Endpoints) {
			f.Card.Endpoints, moved = endpoints, true
		}
		if card.Helper != f.Card.Helper {
			f.Card.Helper, moved = card.Helper, true
		}
		endpoints = f.Card.Endpoints
		return nil
	}); err != nil || !moved {
		return card, err
	}
	return card, errors.Join(b.node.SetReach(c, mesh.Reach{Endpoints: endpoints, Helper: card.Helper}), b.letAskersIn())
}

// heardFrom stops older notes from undoing what a friend just said directly.
func (b *Box) heardFrom(id string, g greeting) {
	b.mu.Lock()
	defer b.mu.Unlock()
	f, ok := b.settings.Friends[id]
	if !ok {
		return
	}
	b.met[id] = time.Now()
	if g.Time.After(f.Located) && time.Until(g.Time) < maxNoteSkew {
		f.Located = g.Time
	}
}

// nothingNew avoids rewriting the settings on every hello, which would wear out
// the memory cards small boxes run from.
func (b *Box) nothingNew(id string, endpoints []string, card greeting) bool {
	const seenEvery = 10 * time.Minute
	b.mu.Lock()
	defer b.mu.Unlock()
	f, ok := b.settings.Friends[id]
	return ok && time.Since(f.Seen) < seenEvery && !f.Untold && (f.Replace != "" || card.Replace == "") && card.Helper == f.Card.Helper &&
		slices.Equal(cleanHelpers(card.Helpers), f.Card.Helpers) &&
		cleanRadio(card.Radio) == f.Card.Radio &&
		(card.Onion == "" || card.Onion == f.Card.Onion) &&
		(len(endpoints) == 0 || slices.Equal(endpoints, f.Card.Endpoints))
}

// helloLoop keeps in touch with every friend. Each is greeted separately, so
// one who cannot be reached does not hold up news from the others.
func (b *Box) helloLoop(ctx context.Context) {
	tick := time.NewTicker(b.opts.Every)
	defer tick.Stop()
	var calls sync.WaitGroup
	defer calls.Wait()
	var calling sync.Map // addresses being greeted now
	for {
		for _, c := range b.node.Friends() {
			address := c.DeviceAddress(boxNumber)
			if _, busy := calling.LoadOrStore(address, true); busy {
				continue
			}
			calls.Go(func() {
				defer calling.Delete(address)
				if err := b.greet(ctx, c); err != nil && ctx.Err() == nil {
					b.log.Debug("could not greet a friend", "error", err)
					if id, err := c.Fingerprint(); err == nil {
						if err := b.askHelpers(ctx, id); err != nil && ctx.Err() == nil {
							b.log.Debug("could not find a friend through helpers", "error", err)
						}
					}
					b.lookFor(ctx, c)
				}
			})
		}
		b.lookForAskers(ctx, &calls)
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		case <-b.greetNow:
		}
	}
}

// lookFor searches through Tor, without holding up further greetings.
func (b *Box) lookFor(ctx context.Context, c identity.Contact) {
	id, err := c.Fingerprint()
	if err != nil {
		return
	}
	onion, due := b.searchDue(id)
	if !due {
		return
	}
	b.loops.Go(func() {
		if err := b.search(ctx, id, onion); err != nil && ctx.Err() == nil {
			b.log.Debug("could not find a friend through Tor", "error", err)
		}
	})
}

func (b *Box) greet(ctx context.Context, c identity.Contact) error {
	card, err := b.card()
	if err != nil {
		return err
	}
	g := greeting{Card: card, Time: time.Now().UTC(), Replace: b.home.ReplacementPublic()}
	id, err := c.Fingerprint()
	if err != nil {
		return err
	}
	if err := b.writeNotes(&g, id); err != nil {
		return err
	}
	b.mu.Lock()
	f := b.settings.Friends[id]
	helper := f != nil && f.Card.Helper
	b.mu.Unlock()
	if helper {
		g.Vouch = b.vouching(id)
	}
	body, err := json.Marshal(g)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, helloTimeout)
	defer cancel()
	client := http.Client{Transport: &http.Transport{
		DisableKeepAlives: true,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return b.node.Dial(ctx, c.DeviceAddress(boxNumber), share.Hello)
		},
	}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://box/hello", bytes.NewReader(body))
	if err != nil {
		return err
	}
	res, err := client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("answered %s", res.Status)
	}
	answer, err := b.learn(c, io.LimitReader(res.Body, maxHello))
	if answer.Carry {
		b.mu.Lock()
		b.carriers[id] = time.Now()
		b.mu.Unlock()
	}
	return errors.Join(err, b.readNotes(answer.Notes), b.after(ctx, c, id))
}

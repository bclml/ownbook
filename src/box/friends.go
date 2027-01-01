package box

import (
	"context"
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

	"github.com/bclml/ownbook/src/identity"
	"github.com/bclml/ownbook/src/invite"
	"github.com/bclml/ownbook/src/mesh"
	"github.com/bclml/ownbook/src/netinfo"
	"github.com/bclml/ownbook/src/share"
)

const (
	helloTimeout = 10 * time.Second
	maxHello     = 16 << 10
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
}

func (b *Box) card() (invite.Card, error) {
	pem, err := b.owner.PEM()
	if err != nil {
		return invite.Card{}, err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return invite.Card{Contact: pem, Endpoints: slices.Clone(b.endpoints), Helper: b.runningHelper}, nil
}

// connect applies a saved friend to the running network.
func (b *Box) connect(c identity.Contact, f *friend) error {
	if err := b.node.SetFriend(c, f.Switches); err != nil {
		return err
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
	if err := b.add(c, code.Card, s, nil); err != nil {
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
	return b.add(c, code.Card, open.Switches, func(st *settings) error {
		if _, ok := st.Invites[code.Token]; !ok {
			return errors.New("this invite has already been used")
		}
		delete(st.Invites, code.Token)
		return nil
	})
}

func (b *Box) add(c identity.Contact, card invite.Card, s share.Switches, also func(*settings) error) error {
	id, err := c.Fingerprint()
	if err != nil {
		return err
	}
	if mine, err := b.owner.Fingerprint(); err != nil || mine == id {
		return errors.Join(err, errors.New("this code is your own; send it to a friend"))
	}
	card.Endpoints = netinfo.Clean(card.Endpoints, identity.Overlay)
	f := &friend{Card: card, Switches: s.Clone()}
	if err := b.change(func(st *settings) error {
		if also != nil {
			if err := also(st); err != nil {
				return err
			}
		}
		st.Friends[id] = f
		return nil
	}); err != nil {
		return err
	}
	defer b.Wake()
	return b.connect(c, f)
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
	return b.change(func(st *settings) error { delete(st.Friends, id); return nil })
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
			Helper: f.Card.Helper, SafetyNumber: number,
		})
	}
	slices.SortFunc(out, func(x, y Friend) int {
		return strings.Compare(strings.ToLower(x.Name)+x.ID, strings.ToLower(y.Name)+y.ID)
	})
	return out, nil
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
		if err := b.learn(c, http.MaxBytesReader(w, r.Body, maxHello)); err != nil {
			http.Error(w, "not understood", http.StatusBadRequest)
			return
		}
		card, err := b.card()
		if err != nil {
			http.Error(w, "not ready", http.StatusInternalServerError)
			return
		}
		json.NewEncoder(w).Encode(card)
	})
	b.hello = &http.Server{
		Handler: mux, ReadTimeout: helloTimeout, WriteTimeout: helloTimeout,
		IdleTimeout: helloTimeout, MaxHeaderBytes: 8 << 10,
	}
	go b.hello.Serve(l)
	return nil
}

// learn records where a friend's box says it is. The name and key a friend was
// added with never change.
func (b *Box) learn(c identity.Contact, from io.Reader) error {
	var card invite.Card
	if err := json.NewDecoder(from).Decode(&card); err != nil {
		return err
	}
	id, err := c.Fingerprint()
	if err != nil {
		return err
	}
	endpoints := netinfo.Clean(card.Endpoints, identity.Overlay)
	if b.nothingNew(id, endpoints, card.Helper) {
		return nil
	}
	moved := false
	if err := b.change(func(st *settings) error {
		f, ok := st.Friends[id]
		if !ok {
			return errors.New("no such friend")
		}
		f.Seen = time.Now().UTC()
		if len(endpoints) > 0 && !slices.Equal(endpoints, f.Card.Endpoints) {
			f.Card.Endpoints, moved = endpoints, true
		}
		if card.Helper != f.Card.Helper {
			f.Card.Helper, moved = card.Helper, true
		}
		endpoints = f.Card.Endpoints
		return nil
	}); err != nil || !moved {
		return err
	}
	return b.node.SetReach(c, mesh.Reach{Endpoints: endpoints, Helper: card.Helper})
}

// nothingNew avoids rewriting the settings on every hello, which would wear out
// the memory cards small boxes run from.
func (b *Box) nothingNew(id string, endpoints []string, helper bool) bool {
	const seenEvery = 10 * time.Minute
	b.mu.Lock()
	defer b.mu.Unlock()
	f, ok := b.settings.Friends[id]
	return ok && time.Since(f.Seen) < seenEvery && helper == f.Card.Helper &&
		(len(endpoints) == 0 || slices.Equal(endpoints, f.Card.Endpoints))
}

func (b *Box) greetFriends(ctx context.Context) error {
	card, err := b.card()
	if err != nil {
		return err
	}
	body, err := json.Marshal(card)
	if err != nil {
		return err
	}
	var wg sync.WaitGroup
	var mu sync.Mutex
	var errs []error
	for _, c := range b.node.Friends() {
		wg.Go(func() {
			if err := b.greet(ctx, c, string(body)); err != nil {
				mu.Lock()
				defer mu.Unlock()
				errs = append(errs, fmt.Errorf("%s: %w", c.Name(), err))
			}
		})
	}
	wg.Wait()
	return errors.Join(errs...)
}

func (b *Box) greet(ctx context.Context, c identity.Contact, body string) error {
	ctx, cancel := context.WithTimeout(ctx, helloTimeout)
	defer cancel()
	client := http.Client{Transport: &http.Transport{
		DisableKeepAlives: true,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return b.node.Dial(ctx, c.DeviceAddress(boxNumber), share.Hello)
		},
	}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://box/hello", strings.NewReader(body))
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
	return b.learn(c, io.LimitReader(res.Body, maxHello))
}

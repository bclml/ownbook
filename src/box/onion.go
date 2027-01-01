package box

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"time"

	"github.com/bclml/yourbook/src/identity"
	"github.com/bclml/yourbook/src/tor"
)

// Onions is the last way for boxes to find each other. It is used only to swap
// addresses, after every other way has failed.
type Onions interface {
	// Publish makes a local address reachable at the private address that
	// belongs to a seed.
	Publish(seed []byte, to string) (string, error)
	Unpublish(onion string) error
	Dial(ctx context.Context, onion string) (net.Conn, error)
}

const onionTimeout = 90 * time.Second // Tor can be slow, above all at first

// slip is one sealed note, as swapped through Tor.
type slip struct {
	Label  string `json:"label"`
	Sealed []byte `json:"sealed"`
}

// openDoor lets friends leave their address through Tor.
func (b *Box) openDoor(id *identity.Identity) error {
	if b.opts.Onions == nil {
		return nil
	}
	seed, err := id.OnionSeed()
	if err != nil {
		return err
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /whereabouts", b.answerDoor)
	b.door = &http.Server{
		Handler: mux, ReadTimeout: onionTimeout, WriteTimeout: onionTimeout, MaxHeaderBytes: 8 << 10,
	}
	go b.door.Serve(l)
	onion, err := b.opts.Onions.Publish(seed, l.Addr().String())
	if err != nil {
		return errors.Join(err, b.closeDoor())
	}
	b.mu.Lock()
	b.onion = onion
	b.mu.Unlock()
	return nil
}

func (b *Box) closeDoor() error {
	if b.door == nil {
		return nil
	}
	b.mu.Lock()
	onion := b.onion
	b.mu.Unlock()
	err := b.door.Close()
	if onion != "" {
		err = errors.Join(err, b.opts.Onions.Unpublish(onion))
	}
	return err
}

// answerDoor takes a friend's note and answers with this box's own. Anyone who
// does not hold a friendship's secret learns nothing.
func (b *Box) answerDoor(w http.ResponseWriter, r *http.Request) {
	var s slip
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 2*maxNoteSize)).Decode(&s) != nil {
		http.NotFound(w, r)
		return
	}
	id, ok := b.writerOf(s)
	if !ok {
		http.NotFound(w, r)
		return
	}
	mine, err := b.slipFor(id)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if err := b.readNotes(map[string][]byte{s.Label: s.Sealed}); err != nil {
		b.log.Debug("could not use a note", "error", err)
	}
	json.NewEncoder(w).Encode(mine)
}

// writerOf finds which friend wrote a note, and checks that it is genuine.
func (b *Box) writerOf(s slip) (string, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for id, f := range b.settings.Friends {
		label, lock, err := noteKeys(f.Secret, id)
		if err == nil && label == s.Label {
			_, err := lock.Open(nil, nil, s.Sealed, nil)
			return id, err == nil
		}
	}
	return "", false
}

func (b *Box) slipFor(id string) (slip, error) {
	me, err := b.owner.Fingerprint()
	if err != nil {
		return slip{}, err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	f, ok := b.settings.Friends[id]
	if !ok {
		return slip{}, errors.New("no such friend")
	}
	label, lock, err := noteKeys(f.Secret, me)
	if err != nil {
		return slip{}, err
	}
	plain, err := json.Marshal(whereabouts{Endpoints: b.endpoints, Time: time.Now().UTC()})
	return slip{Label: label, Sealed: lock.Seal(nil, nil, plain, nil)}, err
}

// searchDue decides when a friend has been out of reach long enough to use Tor.
func (b *Box) searchDue(id string) (onion string, due bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	f, ok := b.settings.Friends[id]
	if !ok || b.opts.Onions == nil || !tor.ValidAddress(f.Card.Onion) || f.Secret == "" {
		return "", false
	}
	now := time.Now()
	if now.Sub(b.met[id]) < 2*b.opts.Every || now.Sub(b.searched[id]) < 4*b.opts.Every {
		return "", false
	}
	b.searched[id] = now
	return f.Card.Onion, true
}

// search swaps addresses with a friend through Tor.
func (b *Box) search(ctx context.Context, id, onion string) error {
	ctx, cancel := context.WithTimeout(ctx, onionTimeout)
	defer cancel()
	mine, err := b.slipFor(id)
	if err != nil {
		return err
	}
	body, err := json.Marshal(mine)
	if err != nil {
		return err
	}
	client := http.Client{
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		Transport: &http.Transport{
			DisableKeepAlives: true,
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return b.opts.Onions.Dial(ctx, onion)
			},
		},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+onion+"/whereabouts", bytes.NewReader(body))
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
	var theirs slip
	if err := json.NewDecoder(io.LimitReader(res.Body, 2*maxNoteSize)).Decode(&theirs); err != nil {
		return err
	}
	// The friend now knows where this box is, so greet them again even if their
	// own address has not changed.
	defer b.Wake()
	return b.readNotes(map[string][]byte{theirs.Label: theirs.Sealed})
}

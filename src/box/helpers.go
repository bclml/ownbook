package box

import (
	"bytes"
	"cmp"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/netip"
	"slices"
	"time"

	"github.com/bclml/yourbook/src/board"
	"github.com/bclml/yourbook/src/identity"
	"github.com/bclml/yourbook/src/netinfo"
)

// Friends' boxes that can be reached from the internet keep a notice board
// (see package board). Their addresses go in invites and hellos, so that two
// people with no friend in common can still find each other after both move.

const (
	inviteHelpers = 2 // in an invite, which should stay short
	maxHelpers    = 4 // told to friends, and tried for each friend
	checkEvery    = 20
	trustChecks   = 3 // how many missed checks before a helper is left out
)

// helper is a friend's box that offers to help, as last checked.
type helper struct {
	address netip.AddrPort // where it answered
	tried   time.Time
	worked  time.Time
	invited time.Time // when it was last put in an invite
}

// answerBoard handles one request from someone who may be a stranger. They can
// only leave a note that a friend of this box is waiting for.
func (b *Box) answerBoard(packet []byte) []byte {
	ask, err := board.ParseAsk(packet)
	if err != nil {
		return nil
	}
	leave, want := hex.EncodeToString(ask.Leave[:]), hex.EncodeToString(ask.Want[:])
	now := time.Now()
	b.mu.Lock()
	defer b.mu.Unlock()
	asked, wanted := b.wanted[leave]
	old, taken := b.notes[leave]
	byFriend := taken && old.from != "" && now.Sub(old.left) < noteLife
	if wanted && now.Sub(asked) < noteLife && len(ask.Note) > 0 && !byFriend {
		b.notes[leave] = note{sealed: bytes.Clone(ask.Note), left: now}
	}
	if n, ok := b.notes[want]; ok && now.Sub(n.left) < noteLife {
		return ask.Answer(n.sealed)
	}
	return ask.Answer(nil)
}

// helperLoop keeps checking which friends' boxes really can be reached.
func (b *Box) helperLoop(ctx context.Context) {
	tick := time.NewTicker(b.opts.Every)
	defer tick.Stop()
	for {
		b.checkHelpers(ctx)
		b.clearHeld()
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func (b *Box) checkHelpers(ctx context.Context) {
	due := map[string][]netip.AddrPort{}
	b.mu.Lock()
	for id := range b.helpers {
		if f, ok := b.settings.Friends[id]; !ok || !f.Card.Helper {
			delete(b.helpers, id)
		}
	}
	for id, f := range b.settings.Friends {
		if !f.Card.Helper {
			continue
		}
		h := b.helpers[id]
		if h == nil {
			h = &helper{}
			b.helpers[id] = h
		}
		if time.Since(h.tried) >= checkEvery*b.opts.Every {
			h.tried = time.Now()
			due[id] = public(f.Card.Endpoints)
		}
	}
	b.mu.Unlock()
	for id, addresses := range due {
		for _, at := range addresses {
			if _, err := board.Visit(ctx, at, board.Label{}, board.Label{}, nil); err != nil {
				continue
			}
			b.mu.Lock()
			if h := b.helpers[id]; h != nil {
				h.address, h.worked = at, time.Now()
			}
			b.mu.Unlock()
			break
		}
	}
}

// public picks addresses that mean the same thing everywhere, IPv4 first since
// more homes have it. Addresses inside a home are no use to anyone else.
func public(endpoints []string) []netip.AddrPort {
	shared := netip.MustParsePrefix("100.64.0.0/10")
	var out []netip.AddrPort
	for _, e := range netinfo.Clean(endpoints, identity.Overlay) {
		a, err := netip.ParseAddrPort(e)
		if err == nil && !a.Addr().IsPrivate() && !a.Addr().IsLinkLocalUnicast() && !shared.Contains(a.Addr()) {
			out = append(out, a)
		}
	}
	slices.SortStableFunc(out, func(x, y netip.AddrPort) int {
		return cmp.Compare(x.Addr().BitLen(), y.Addr().BitLen())
	})
	return out[:min(len(out), maxHelpers)]
}

// cleanHelpers keeps usable addresses from a friend's list.
func cleanHelpers(list []string) []string {
	var out []string
	for _, a := range public(list) {
		out = append(out, a.String())
	}
	return out
}

// working lists helpers that answered lately. The caller holds mu.
func (b *Box) working() []*helper {
	var out []*helper
	for _, h := range b.helpers {
		if h.address.IsValid() && time.Since(h.worked) < trustChecks*checkEvery*b.opts.Every {
			out = append(out, h)
		}
	}
	return out
}

// helpersForFriends always gives the same order, so that nothing looks new.
// The caller holds mu.
func (b *Box) helpersForFriends() []string {
	out := []string{}
	for _, h := range b.working() {
		out = append(out, h.address.String())
	}
	slices.Sort(out)
	return out[:min(len(out), maxHelpers)]
}

// helpersForInvite takes turns: each invite gets those used longest ago.
func (b *Box) helpersForInvite() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	all := b.working()
	slices.SortFunc(all, func(x, y *helper) int { return x.invited.Compare(y.invited) })
	out := []string{}
	for _, h := range all[:min(len(all), inviteHelpers)] {
		h.invited = time.Now()
		out = append(out, h.address.String())
	}
	return out
}

// askHelpers looks for a friend on the boards of that friend's helpers, and
// leaves a note there for them.
func (b *Box) askHelpers(ctx context.Context, id string) error {
	me, err := b.owner.Fingerprint()
	if err != nil {
		return err
	}
	b.mu.Lock()
	f, ok := b.settings.Friends[id]
	if !ok {
		b.mu.Unlock()
		return errors.New("no such friend")
	}
	addresses, secret := public(f.Card.Helpers), f.Secret
	here := whereabouts{Endpoints: slices.Clone(b.endpoints), Time: time.Now().UTC()}
	b.mu.Unlock()
	if len(addresses) == 0 {
		return nil
	}
	mine, lock, err := noteKeys(secret, me)
	if err != nil {
		return err
	}
	theirs, _, err := noteKeys(secret, id)
	if err != nil {
		return err
	}
	plain, err := json.Marshal(here)
	if err != nil {
		return err
	}
	var leave, want board.Label
	hex.Decode(leave[:], []byte(mine))
	hex.Decode(want[:], []byte(theirs))
	var errs []error
	for _, at := range addresses {
		found, err := board.Visit(ctx, at, leave, want, lock.Seal(nil, nil, plain, nil))
		if err == nil && len(found) > 0 {
			err = b.readNotes(map[string][]byte{theirs: found})
		}
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

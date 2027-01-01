//go:build attacktest

package tests

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/bclml/yourbook/src/board"
	"github.com/bclml/yourbook/src/box"
	"github.com/bclml/yourbook/src/home"
	"github.com/bclml/yourbook/src/invite"
)

// helperBox can be reached from the internet, and helps.
func helperBox(t *testing.T, name string) (*box.Box, string) {
	t.Helper()
	dir := t.TempDir()
	h := must(home.At(filepath.Join(dir, "home")))
	check(t, h.Setup(name, filepath.Join(dir, "store"), "a long password"))
	address := freePort(t)
	b := startBox(t, h, address)
	check(t, b.SetHelper(true))
	check(t, b.Close()) // helping starts at the next start
	b = startBox(t, h, address)
	t.Cleanup(func() { b.Close() })
	return b, address
}

func helpersIn(t *testing.T, b *box.Box) []string {
	t.Helper()
	code, _, err := invite.ParseInvite(must(b.Invite(everything)))
	check(t, err)
	return code.Card.Helpers
}

// Alice and Bob are behind routers and share no friend. Helen is only Alice's
// friend. After both homes move at once, they find each other through her.
func TestInviterFriendReunitesHomes(t *testing.T) {
	t.Parallel()
	service := addressService(t, 0)
	alice, bob := behindRouter(t, "alice", service), behindRouter(t, "bob", service)
	helen, address := helperBox(t, "helen")
	swapCodes(t, alice.Box, helen)
	until(t, "a tested helper", func() bool {
		time.Sleep(time.Second) // a box allows 50 open invites
		return slices.Equal(helpersIn(t, alice.Box), []string{address})
	})
	swapCodes(t, alice.Box, bob.Box)
	chat(t, alice.Box, bob.Box, "before")
	check(t, alice.Close())
	check(t, bob.Close())
	alice.Box, bob.Box = nil, nil
	alice.restart(t)
	bob.restart(t)
	chat(t, alice.Box, bob.Box, "after moving")
	chat(t, bob.Box, alice.Box, "and back")
	if f := must(helen.Friends()); len(f) != 1 || f[0].Name != "alice" {
		t.Fatal("helping made someone Helen's friend:", f)
	}
}

// Invites take turns with helpers, and leave out those that can't be reached.
func TestInvitesRotateHelpers(t *testing.T) {
	t.Parallel()
	alice, _ := newBox(t, "alice")
	defer alice.Close()
	var all []string
	var boxes []*box.Box
	for _, name := range []string{"helen", "hugo", "hana"} {
		h, address := helperBox(t, name)
		swapCodes(t, alice, h)
		all, boxes = append(all, address), append(boxes, h)
	}
	ben, _ := newBox(t, "ben") // a friend who doesn't help
	defer ben.Close()
	swapCodes(t, alice, ben)
	used := map[string]int{}
	until(t, "every helper to take a turn", func() bool {
		time.Sleep(1500 * time.Millisecond) // a box allows 50 open invites
		clear(used)
		for range 3 {
			for _, h := range helpersIn(t, alice) {
				used[h]++
			}
		}
		return len(used) == 3 && used[all[0]] == 2 && used[all[1]] == 2 && used[all[2]] == 2
	})
	check(t, boxes[0].Close())
	until(t, "a helper that stopped to be left out", func() bool {
		time.Sleep(2 * time.Second)
		return !slices.Contains(append(helpersIn(t, alice), helpersIn(t, alice)...), all[0])
	})
}

func TestBoardRefusesStrangers(t *testing.T) {
	t.Parallel()
	_, address := helperBox(t, "helen")
	at := netip.MustParseAddrPort(address)
	label := board.Label{1, 2, 3}
	for range 2 { // what nobody is waiting for is not kept
		if got, err := board.Visit(t.Context(), at, label, label, []byte("free storage")); err != nil || len(got) != 0 {
			t.Fatalf("%q %v", got, err)
		}
	}
	conn := must(net.Dial("udp", address))
	defer conn.Close()
	for _, junk := range []string{"OBN1", "OBN1 too short to be a request", "OBN1" + string(make([]byte, 1400))} {
		must(conn.Write([]byte(junk)))
	}
	conn.SetReadDeadline(time.Now().Add(700 * time.Millisecond))
	if n, err := conn.Read(make([]byte, 2000)); err == nil {
		t.Error("answered junk with", n, "bytes")
	}
	// A box that doesn't help has no board.
	ben, benHome := newBox(t, "ben")
	check(t, ben.Close())
	quiet := freePort(t)
	ben = startBox(t, benHome, quiet)
	defer ben.Close()
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	if _, err := board.Visit(ctx, netip.MustParseAddrPort(quiet), label, label, nil); err == nil || errors.Is(err, net.ErrClosed) {
		t.Error("a box that doesn't help answered:", err)
	}
}

//go:build attacktest

package tests

import (
	"encoding/binary"
	"errors"
	"net"
	"net/netip"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/bclml/yourbook/src/box"
	"github.com/bclml/yourbook/src/home"
	"github.com/bclml/yourbook/src/identity"
	"github.com/bclml/yourbook/src/mesh"
	"github.com/bclml/yourbook/src/netinfo"
	"github.com/bclml/yourbook/src/talk"
)

// addressService answers like a public STUN server, ignoring the first packets
// it is sent: the first one from a new program is often lost.
func addressService(t *testing.T, lose int) string {
	t.Helper()
	server, err := net.ListenPacket("udp4", "127.0.0.1:0")
	check(t, err)
	t.Cleanup(func() { server.Close() })
	go func() {
		b := make([]byte, 100)
		for i := 0; ; i++ {
			n, from, err := server.ReadFrom(b)
			if errors.Is(err, net.ErrClosed) {
				return
			}
			if err != nil || i < lose || n < 20 {
				continue
			}
			// Success, one 8-byte attribute: XOR-MAPPED-ADDRESS.
			seen := from.(*net.UDPAddr).AddrPort()
			ip := seen.Addr().Unmap().As4()
			answer := append([]byte{1, 1, 0, 12}, b[4:n]...)
			answer = append(answer, 0, 0x20, 0, 8, 0, 1)
			answer = binary.BigEndian.AppendUint16(answer, seen.Port()^0x2112)
			answer = binary.BigEndian.AppendUint32(answer, binary.BigEndian.Uint32(ip[:])^0x2112A442)
			server.WriteTo(answer, from)
		}
	}()
	return server.LocalAddr().String()
}

func TestOutsideAddressSurvivesLostPackets(t *testing.T) {
	t.Parallel()
	listen := freePort(t)
	n, err := mesh.Start(mesh.Options{Identity: must(identity.New("alice")), DeviceNumber: 1, Listen: listen})
	check(t, err)
	defer n.Close()
	service := netip.MustParseAddrPort(addressService(t, 2))
	if got := must(n.Outside(t.Context(), service)); got.String() != listen {
		t.Fatal(got, listen)
	}
}

type starlinkHome struct {
	*box.Box
	home    home.Home
	options box.Options
	worst   bool // nobody can connect to it directly, whatever they try
}

// behindRouter starts a box as if on Starlink: strangers cannot get in.
func behindRouter(t *testing.T, name, service string) *starlinkHome {
	t.Helper()
	dir := t.TempDir()
	h := &starlinkHome{home: must(home.At(filepath.Join(dir, "home")))}
	check(t, h.home.Setup(name, filepath.Join(dir, "store"), "a long password"))
	h.options = box.Options{STUN: service, Every: 300 * time.Millisecond}
	h.restart(t)
	t.Cleanup(func() { h.Close() })
	return h
}

// restart gives the box a new address, inside and out.
func (h *starlinkHome) restart(t *testing.T) {
	t.Helper()
	if h.Box != nil {
		check(t, h.Close())
	}
	h.options.Listen = freePort(t)
	if h.worst {
		mesh.PutBehindStrictestRouter(h.options.Listen)
	} else {
		mesh.PutBehindRouter(h.options.Listen)
	}
	b, err := box.Start(h.home, h.options)
	check(t, err)
	h.Box = b
}

func swapCodes(t *testing.T, a, b *box.Box) {
	t.Helper()
	check(t, a.Accept(must(b.Join(must(a.Invite(everything)), everything))))
}

func chat(t *testing.T, from, to *box.Box, text string) {
	t.Helper()
	must(from.Talk().Send(talk.Chat, []talk.PersonID{boxID(to)}, "", text))
	until(t, text, func() bool {
		return slices.ContainsFunc(to.Talk().Messages(talk.Chat), func(m talk.Message) bool { return m.Body == text })
	})
}

// Neither home can be reached from the internet, and nobody helps.
func TestTwoStarlinkHomesConnectDirectly(t *testing.T) {
	t.Parallel()
	service := addressService(t, 0)
	alice, bob := behindRouter(t, "alice", service), behindRouter(t, "bob", service)
	swapCodes(t, alice.Box, bob.Box)
	chat(t, alice.Box, bob.Box, "through two routers")
	chat(t, bob.Box, alice.Box, "and back")
	if f := must(alice.Friends())[0]; f.Connection != "direct" {
		t.Fatalf("connection is %q", f.Connection)
	}
}

// Both homes get new addresses at once, so neither knows where the other is.
// Carol can be reached and knows both. She passes on where they are.
func TestConnectedFriendReunitesHomes(t *testing.T) {
	t.Parallel()
	service := addressService(t, 0)
	alice, bob := behindRouter(t, "alice", service), behindRouter(t, "bob", service)
	carol, _ := newBox(t, "carol")
	defer carol.Close()
	swapCodes(t, alice.Box, bob.Box)
	swapCodes(t, alice.Box, carol)
	swapCodes(t, bob.Box, carol)
	chat(t, alice.Box, bob.Box, "before")
	chat(t, alice.Box, carol, "hi carol")
	chat(t, bob.Box, carol, "hello carol")
	check(t, alice.Close())
	check(t, bob.Close())
	alice.Box, bob.Box = nil, nil
	alice.restart(t)
	bob.restart(t)
	chat(t, alice.Box, bob.Box, "after moving")
}

func TestFriendsAddressesAreCleaned(t *testing.T) {
	got := netinfo.Clean([]string{
		"203.0.113.9:4747", "203.0.113.9:4747", "router.example:80", "1.2.3.4:0", "0.0.0.0:1", "224.0.0.1:5",
		"[fe80::1%eth0]:5", "[fd6f:776e:626b::1]:5", "[2001:db8::1]:4747", "junk",
	}, identity.Overlay)
	if want := []string{"203.0.113.9:4747", "[2001:db8::1]:4747"}; !slices.Equal(got, want) {
		t.Fatal(got)
	}
}

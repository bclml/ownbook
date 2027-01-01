//go:build attacktest

package tests

import (
	"context"
	"encoding/binary"
	"net"
	"slices"
	"testing"

	"github.com/bclml/ownbook/src/identity"
	"github.com/bclml/ownbook/src/netinfo"
)

// The first packet a new program sends is often lost.
func TestPublicAddressSurvivesLostPackets(t *testing.T) {
	t.Parallel()
	server, err := net.ListenPacket("udp4", "127.0.0.1:0")
	check(t, err)
	defer server.Close()
	go func() {
		b := make([]byte, 100)
		for i := 0; ; i++ {
			n, from, err := server.ReadFrom(b)
			if err != nil {
				return
			}
			if i < 2 {
				continue
			}
			// Success, one 8-byte attribute: XOR-MAPPED-ADDRESS 203.0.113.9.
			answer := append([]byte{1, 1, 0, 12}, b[4:n]...)
			answer = append(answer, 0, 0x20, 0, 8, 0, 1, 0, 0)
			answer = binary.BigEndian.AppendUint32(answer, 0xCB007109^0x2112A442)
			server.WriteTo(answer, from)
		}
	}()
	if a := must(netinfo.PublicIPv4(context.Background(), server.LocalAddr().String())); a.String() != "203.0.113.9" {
		t.Fatal(a)
	}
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

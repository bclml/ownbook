//go:build attacktest

package tests

import (
	"net"
	"net/netip"
	"testing"
	"time"

	"github.com/bclml/yourbook/src/identity"
	"github.com/bclml/yourbook/src/mesh"
	"github.com/bclml/yourbook/src/share"
)

// slowWay passes packets on to a box, late, as radios between neighbours do.
func slowWay(t *testing.T, to string, late time.Duration) string {
	t.Helper()
	front, back := must(net.ListenPacket("udp4", "127.0.0.1:0")), must(net.Dial("udp4", to))
	t.Cleanup(func() { front.Close(); back.Close() })
	from := make(chan net.Addr, 1)
	go func() {
		buf := make([]byte, 2000)
		for known := false; ; {
			n, who, err := front.ReadFrom(buf)
			if err != nil {
				return
			}
			if !known {
				from <- who
				known = true
			}
			data := append([]byte{}, buf[:n]...)
			time.AfterFunc(late, func() { back.Write(data) })
		}
	}()
	go func() {
		who := <-from
		buf := make([]byte, 2000)
		for {
			n, err := back.Read(buf)
			if err != nil {
				return
			}
			data := append([]byte{}, buf[:n]...)
			time.AfterFunc(late, func() { front.WriteTo(data, who) })
		}
	}()
	return front.LocalAddr().String()
}

// Friends who met over a slow way move to a fast one once there is one, which
// is how neighbours leave their radios when the internet is back.
func TestFriendsMoveToTheFasterWay(t *testing.T) {
	t.Parallel()
	start := func(name string) (person, string) {
		id, listen := must(identity.New(name)), freePort(t)
		node := must(mesh.Start(mesh.Options{Identity: id, DeviceNumber: 1, Listen: listen, HideLocalAddresses: true}))
		t.Cleanup(func() { node.Close() })
		go serveEcho(must(node.Listen(share.Feed)), share.Feed)
		return person{id, node}, listen
	}
	ana, _ := start("ana")
	ben, fast := start("ben")
	befriend(t, ana, ben, everything, everything)
	slow := slowWay(t, fast, 150*time.Millisecond)
	check(t, ana.node.SetNear(ben.contact(), []string{slow}))
	expectOpen(t, ana, ben.node.Address(), share.Feed)
	at := func() netip.AddrPort {
		a := ana.node.At(ben.contact())
		return netip.AddrPortFrom(a.Addr().Unmap(), a.Port())
	}
	if at().String() != slow {
		t.Fatalf("they met at %v and not over the slow way", at())
	}
	check(t, ana.node.SetNear(ben.contact(), []string{fast, slow}))
	ana.node.Again(ben.contact())
	until(t, "the faster way", func() bool {
		if s, err := open(ana, ben.node.Address(), share.Feed, 5*time.Second); err == nil {
			s.Close()
		}
		return at().String() == fast
	})
	expectOpen(t, ben, ana.node.Address(), share.Feed) // and back
}

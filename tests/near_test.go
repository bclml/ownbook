//go:build attacktest

package tests

import (
	"bytes"
	"net"
	"net/netip"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bclml/yourbook/src/box"
	"github.com/bclml/yourbook/src/home"
	"github.com/bclml/yourbook/src/meshcore"
	"github.com/bclml/yourbook/src/near"
	"github.com/bclml/yourbook/src/talk"
)

// Neighbours whose boxes both got another address while the internet was out.
// Neither can tell the other, so without calling out they stay lost.
func TestNeighboursWithoutInternet(t *testing.T) {
	t.Parallel()
	ports := []netip.AddrPort{netip.MustParseAddrPort(freePort(t)), netip.MustParseAddrPort(freePort(t))}
	hubs := []*near.Hub{must(near.Open(ports[0], nil, ports[1])), must(near.Open(ports[1], nil, ports[0]))}
	homes := []home.Home{}
	start := func(i int, hub *near.Hub) *box.Box {
		return must(box.Start(homes[i], box.Options{Listen: freePort(t), Every: 300 * time.Millisecond, Near: hub}))
	}
	boxes := []*box.Box{nil, nil}
	for i, name := range []string{"ana", "ben"} {
		dir := t.TempDir()
		homes = append(homes, must(home.At(filepath.Join(dir, "home"))))
		check(t, homes[i].Setup(name, filepath.Join(dir, "store"), "a long password"))
		boxes[i] = start(i, nil)
	}
	t.Cleanup(func() {
		for i := range boxes {
			boxes[i].Close()
			hubs[i].Close()
		}
	})
	check(t, boxes[0].Accept(must(boxes[1].Join(must(boxes[0].Invite(everything)), everything))))
	linked := func(i int) string { return must(boxes[i].Friends())[0].Connection }
	until(t, "them to meet", func() bool { return linked(0) == "direct" && linked(1) == "direct" })
	move := func(a, b *near.Hub) {
		check(t, boxes[0].Close())
		check(t, boxes[1].Close())
		boxes[0], boxes[1] = start(0, a), start(1, b)
	}
	move(nil, nil)
	time.Sleep(3 * time.Second)
	if linked(0) != "" || linked(1) != "" {
		t.Fatal("they found each other anyway, so this test shows nothing")
	}
	move(hubs[0], hubs[1])
	until(t, "them to find each other", func() bool { return linked(0) == "near" && linked(1) == "near" })
	must(boxes[0].Talk().Send(talk.Chat, []talk.PersonID{boxID(boxes[1])}, "", "The internet is out"))
	until(t, "the message", func() bool {
		m := boxes[1].Talk().Messages(talk.Chat)
		return len(m) == 1 && m[0].Body == "The internet is out"
	})
}

// Only friends can tell who calls, and only people at home are answered.
func TestCallsForNeighboursTellStrangersNothing(t *testing.T) {
	t.Parallel()
	at := netip.MustParseAddrPort(freePort(t))
	stranger := must(net.ListenPacket("udp4", "127.0.0.1:0"))
	defer stranger.Close()
	hub := must(near.Open(at, nil, netip.MustParseAddrPort(stranger.LocalAddr().String())))
	defer hub.Close()
	var found atomic.Int32
	secret := "the fingerprint of Ana"
	leave := hub.Join(near.Who{ID: secret, Port: 4747, Friends: func() []string { return []string{"Ben", secret} }, Found: func(string, netip.AddrPort, bool) { found.Add(1) }})
	hear := func() []byte {
		buf := make([]byte, 500)
		stranger.SetReadDeadline(time.Now().Add(3 * time.Second))
		n, _, err := stranger.ReadFrom(buf)
		if err != nil {
			return nil
		}
		return buf[:n]
	}
	one := hear()
	hub.Call()
	two := hear()
	if len(one) == 0 || len(one) != len(two) || bytes.Equal(one, two) || bytes.Contains(one, []byte("Ana")) || bytes.Contains(one, []byte(secret[:8])) {
		t.Fatalf("%q %q", one, two)
	}
	// Its own call, and nonsense, get no answer.
	bad := bytes.Clone(one)
	bad[len(bad)-1]++
	for _, p := range [][]byte{one, bad, one[:10], nil, bytes.Repeat([]byte{1}, 400)} {
		must(stranger.WriteTo(p, net.UDPAddrFromAddrPort(at)))
	}
	for b := hear(); b != nil; b = hear() {
		if kind := b[len("ownbook near 1")]; kind != 1 { // its own calls may still come
			t.Fatalf("it answered %q", b)
		}
	}
	if found.Load() != 0 {
		t.Fatal("it found someone in nonsense")
	}
	leave()
}

// A HopCell radio on the box's USB cable, and an ordinary MeshCore radio.
func TestHopCellRadio(t *testing.T) {
	t.Parallel()
	air := &ether{}
	hop, other := air.radio(t, false), air.radio(t, false)
	hop.lines.Store(true)
	hub, here := onAir(t, hop, "", "Ana", "Ben")
	_, there := onAir(t, other, "", "Cleo")
	ana, ben, cleo := here[0], here[1], there[0]
	for i, n := range []*meshcore.Node{ana, ben, cleo} {
		check(t, n.SetName([]string{"Ana", "Ben", "Cleo"}[i])) // hello again, as all radios are on now
	}
	until(t, "everyone to meet", func() bool {
		return chatOf(ana, "Cleo") != "" && chatOf(ben, "Cleo") != "" && chatOf(cleo, "Ana") != "" && chatOf(cleo, "Ben") != ""
	})
	if s := hub.State(); s.Name != "HopCell" || s.Modem {
		t.Fatalf("%+v", s)
	}
	check(t, ana.Say(chatOf(ana, "Cleo"), "Over HaLow"))
	check(t, cleo.Say(chatOf(cleo, "Ben"), "And back"))
	until(t, "both to arrive", func() bool {
		a, b := said(ana, "Over HaLow"), said(cleo, "And back")
		return len(said(cleo, "Over HaLow")) == 1 && len(said(ben, "And back")) == 1 && a[0].State == meshcore.Delivered && b[0].State == meshcore.Delivered
	})
	// Out of reach of a tower nothing is called delivered, and the radio stays on.
	hop.far.Store(true)
	check(t, ana.Say(chatOf(ana, "Cleo"), "Anyone?"))
	time.Sleep(2 * time.Second)
	if said(ana, "Anyone?")[0].State == meshcore.Delivered || !hub.State().On {
		t.Fatal("it says that it arrived")
	}
}

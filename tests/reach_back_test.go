//go:build attacktest

package tests

import (
	"fmt"
	"math/rand/v2"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bclml/yourbook/src/backup"
	"github.com/bclml/yourbook/src/box"
	"github.com/bclml/yourbook/src/homelink"
	"github.com/bclml/yourbook/src/linked"
)

// pairOfPorts finds a free port with a free one after it, where a device waits.
func pairOfPorts(t *testing.T) string {
	t.Helper()
	for range 50 {
		port := 5000 + rand.IntN(4000) // not where systems take ports for themselves
		l, err := net.Listen("tcp4", fmt.Sprintf("127.0.0.1:%d", port))
		if err != nil {
			continue
		}
		l.Close()
		if c, err := net.ListenPacket("udp4", fmt.Sprintf("127.0.0.1:%d", port+1)); err == nil {
			c.Close()
			return l.Addr().String()
		}
	}
	t.Fatal("no free ports")
	return ""
}

// A phone that can't connect to the box, because of a firewall, gets connected
// by the box. That goes on after both started again.
func TestBoxConnectsToPhone(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	in := func(name string) string { return filepath.Join(dir, name) }
	door := pairOfPorts(t)
	homelink.Wall(netip.MustParseAddrPort(door).Port())
	main := startComputer(t, in("main"), door)
	check(t, main.do("setup", map[string]string{"name": "Ana", "store": in("ana"), "password": "ana's password"}, nil))
	check(t, main.do("home-open", map[string]bool{"on": true}, nil))
	var code struct{ Code string }
	check(t, main.do("home-code", struct{}{}, &code))

	phone := startComputer(t, in("phone"), freePort(t))
	check(t, phone.do("link", map[string]string{"code": code.Code}, nil))
	p, _ := phone.look(t)
	check(t, phone.do("signin", map[string]string{"id": p.People[0].ID, "password": "ana's password"}, nil))
	for i := range 30 {
		write(t, dir, fmt.Sprintf("DCIM/%d.jpg", i), strings.Repeat(fmt.Sprint(i), 5000))
	}
	check(t, phone.do("plan", box.BackupPlan{Folders: []string{in("DCIM")}}, nil))
	check(t, phone.do("backup", struct{}{}, nil))
	var here linked.Status
	until(t, "the backup", func() bool {
		phone.get(t, "here", &here)
		if d := here.Done; d.Files > d.Of && d.Of > 0 || d.Bytes > d.Total {
			t.Errorf("more than everything: %+v", d)
		}
		return !here.Busy && here.Last.Files == 30
	})

	// Many things at once, as a page full of pictures asks.
	problems := make(chan error, 20)
	for range cap(problems) {
		go func() {
			res, err := phone.http.Get(phone.base + "/api/page")
			if err == nil {
				res.Body.Close()
				if res.StatusCode != http.StatusOK {
					err = fmt.Errorf("status %d", res.StatusCode)
				}
			}
			problems <- err
		}()
	}
	for range cap(problems) {
		if err := <-problems; err != nil {
			t.Error(err)
		}
	}

	// The phone's program starts again. Only what it saved is left.
	again := must(homelink.Saved(in("phone")))
	t.Cleanup(again.Close)
	check(t, phone.page.Close())
	until(t, "the box to connect again", func() bool { return again.Call(t.Context(), "page", nil, nil, nil) == nil })
}

// Strangers at home get nothing by pretending to be a phone that waits.
func TestStrangerWaitsForBox(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	door := pairOfPorts(t)
	main := startComputer(t, filepath.Join(dir, "main"), door)
	check(t, main.do("setup", map[string]string{"name": "Ana", "store": filepath.Join(dir, "ana"), "password": "ana's password"}, nil))
	check(t, main.do("home-open", map[string]bool{"on": true}, nil))
	var code struct{ Code string }
	check(t, main.do("home-code", struct{}{}, &code))
	packets := must(net.ListenPacket("udp4", fmt.Sprintf("127.0.0.1:%d", netip.MustParseAddrPort(door).Port()+1)))
	defer packets.Close()
	check(t, packets.SetDeadline(time.Now().Add(20*time.Second)))
	conns := must(net.Listen("tcp4", "127.0.0.1:0"))
	defer conns.Close()
	buf := make([]byte, 256)
	n, from, err := packets.ReadFrom(buf)
	check(t, err)
	pin := strings.TrimPrefix(string(buf[:n]), "ownbook-box?")
	must(packets.WriteTo(fmt.Appendf(nil, "ownbook-box!%s %d", pin, conns.Addr().(*net.TCPAddr).Port), from))
	c := must(conns.Accept())
	defer c.Close()
	must(c.Write([]byte("GET /api/page HTTP/1.1\r\nHost: box\r\n\r\n")))
	check(t, c.SetDeadline(time.Now().Add(15*time.Second)))
	n, _ = c.Read(buf)
	if strings.Contains(string(buf[:n]), "200") || strings.Contains(string(buf[:n]), "Ana") {
		t.Fatalf("the box answered a stranger: %q", buf[:n])
	}
	if p, _ := main.look(t); len(p.Home.Devices) != 0 {
		t.Fatal("a stranger was linked")
	}
}

// Someone who set up the phone by itself can still link it to their computer.
func TestLinkPhoneWithAccount(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	in := func(name string) string { return filepath.Join(dir, name) }
	main := startComputer(t, in("main"), freePort(t))
	check(t, main.do("setup", map[string]string{"name": "Ana", "store": in("ana"), "password": "ana's password"}, nil))
	check(t, main.do("home-open", map[string]bool{"on": true}, nil))
	var code struct{ Code string }
	check(t, main.do("home-code", struct{}{}, &code))
	link := map[string]string{"code": code.Code}

	phone := startComputer(t, in("phone"), freePort(t))
	check(t, phone.do("setup", map[string]string{"name": "Solo", "store": in("solo"), "password": "solo's password"}, nil))
	write(t, dir, "DCIM/a.jpg", "a picture")
	check(t, phone.do("plan", box.BackupPlan{Store: in("solo"), Folders: []string{in("DCIM")}}, nil))
	stranger := browser{t, phone.base, &http.Client{}}
	if stranger.do("link", link, nil) == nil {
		t.Fatal("linked by someone who isn't signed in")
	}
	check(t, phone.do("link", link, nil))
	p, _ := phone.look(t)
	if !p.Remote || p.Ready || len(p.People) != 1 || p.People[0].Name != "Ana" {
		t.Fatalf("%+v", p)
	}
	check(t, phone.do("unlink", struct{}{}, nil)) // and back
	if p, _ = phone.look(t); p.Remote || len(p.People) != 1 || p.People[0].Name != "Solo" {
		t.Fatalf("%+v", p)
	}
	check(t, main.do("home-code", struct{}{}, &code))
	if main.do("link", map[string]string{"code": code.Code}, nil) == nil {
		t.Fatal("a box that others use was linked to a box")
	}
}

// Someone's own device is signed in by the box, once. Others need a password.
func TestOwnDeviceSignsIn(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	in := func(name string) string { return filepath.Join(dir, name) }
	main := startComputer(t, in("main"), freePort(t))
	check(t, main.do("setup", map[string]string{"name": "Ana", "store": in("ana"), "password": "ana's password"}, nil))
	link := func(name string, mine bool) *computer {
		var code struct{ Code string } // this also opens the door
		check(t, main.do("home-code", map[string]bool{"mine": mine}, &code))
		c := startComputer(t, in(name), freePort(t))
		check(t, c.do("link", map[string]string{"code": code.Code}, nil))
		return c
	}
	phone := link("phone", true)
	check(t, phone.do("greet", struct{}{}, nil))
	if p, _ := phone.look(t); !p.Ready || p.People[0].Name != "Ana" {
		t.Fatalf("%+v", p)
	}
	if phone.do("greet", struct{}{}, nil) == nil {
		t.Fatal("it worked twice")
	}
	other := link("other", false)
	if other.do("greet", struct{}{}, nil) == nil {
		t.Fatal("someone else's device got in without a password")
	}
	if main.do("greet", struct{}{}, nil) == nil {
		t.Fatal("a browser that isn't a linked device was let in")
	}
}

// What was backed up before doesn't count for the time that is left.
func TestBackupIsMeasured(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	write(t, dir, "photos/old.jpg", "0123456789")
	write(t, dir, "photos/deep/new.jpg", "01234")
	write(t, dir, "photos/.thumbnails/small.jpg", "not backed up")
	photos := filepath.Join(dir, "photos")
	info := must(os.Stat(filepath.Join(photos, "old.jpg")))
	var m backup.Meter
	m.Expect(t.Context(), photos, []backup.File{{Path: "old.jpg", Size: 10, Modified: info.ModTime().UTC()}})
	if p := m.Progress(); p.Of != 2 || p.Total != 5 || p.Left != 0 {
		t.Fatalf("%+v", p)
	}
	if p := (*backup.Meter)(nil).Progress(); p.Of != 0 {
		t.Fatalf("%+v", p)
	}
}

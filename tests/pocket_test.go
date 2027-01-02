//go:build attacktest

package tests

import (
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bclml/yourbook/src/linked"
	"github.com/bclml/yourbook/src/meshcore"
)

type pocketSeen struct {
	Radio meshcore.State
	meshcore.View
}

func slicesHave(chats []meshcore.Chat, name string) bool {
	return slices.ContainsFunc(chats, func(c meshcore.Chat) bool { return c.Name == name })
}

// A linked phone with a radio of its own chats while its box is gone. A young
// person can't get around the rules with one.
func TestPhoneHasItsOwnRadio(t *testing.T) { // not in parallel, for Setenv
	air := &ether{}
	mine := air.radio(t, false)
	_, far := onAir(t, air.radio(t, false), "", "Zed")

	// This is the app's part: it says when it has the radio, and passes all on.
	dir, err := os.MkdirTemp("", "yb") // such a path can't be long
	check(t, err)
	t.Cleanup(func() { os.RemoveAll(dir) })
	socket := filepath.Join(dir, "r")
	l := must(net.Listen("unix", socket))
	t.Cleanup(func() { l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				r, err := net.Dial("tcp", mine.at)
				if err != nil {
					return
				}
				defer r.Close()
				c.Write([]byte("\n"))
				go func() { io.Copy(r, c); r.Close() }()
				io.Copy(c, r)
			}()
		}
	}()

	root, address := t.TempDir(), freePort(t)
	in := func(name string) string { return filepath.Join(root, name) }
	main := startComputer(t, in("main"), address)
	check(t, main.do("setup", map[string]string{"name": "Ana", "store": in("ana"), "password": "ana's password"}, nil))
	t.Setenv(meshcore.PhoneSocket, socket)
	t.Setenv("YOURBOOK_NAME", "Trial phone") // as the app does
	link := func(name string) *computer {
		var code struct{ Code string }
		check(t, main.do("home-code", struct{}{}, &code))
		c := startComputer(t, in(name), freePort(t))
		check(t, c.do("link", map[string]string{"code": code.Code}, nil))
		return c
	}
	on := map[string]bool{"on": true}

	kid := link("kid")
	if kid.do("pocket-use", on, nil) == nil {
		t.Fatal("nobody is signed in, and the radio works")
	}
	var join struct{ Code string }
	check(t, main.do("join-code", map[string]bool{"young": true}, &join))
	check(t, kid.do("setup", map[string]string{"name": "Kim", "password": "kim's password", "join": join.Code}, nil))
	if err := kid.do("pocket-use", on, nil); err == nil || !strings.Contains(err.Error(), "adult") {
		t.Fatal(err)
	}
	if kid.do("pocket-name", map[string]string{"name": "Kim"}, nil) == nil {
		t.Fatal("a young person is on the air")
	}

	phone := link("phone")
	check(t, main.do("join-code", struct{}{}, &join))
	check(t, phone.do("setup", map[string]string{"name": "Ben", "password": "ben's password", "join": join.Code}, nil))
	var at pocketSeen
	if check(t, phone.do("pocket", struct{}{}, &at)); at.Radio.Port != "" || at.Chats == nil {
		t.Fatalf("%+v", at)
	}
	check(t, phone.do("pocket-use", on, nil))
	look := func() pocketSeen {
		at = pocketSeen{}
		check(t, phone.do("pocket", struct{}{}, &at))
		return at
	}
	until(t, "the phone's radio", func() bool { return look().Radio.On })

	// The app can use the box from anywhere without being asked, until the
	// person says no.
	var here struct {
		Elsewhere linked.AwayStatus `json:"elsewhere"`
	}
	until(t, "the way from elsewhere", func() bool { phone.get(t, "here", &here); return here.Elsewhere.On && here.Elsewhere.Mine })
	check(t, phone.do("away-set", map[string]bool{"on": false}, nil))
	for range 3 {
		time.Sleep(200 * time.Millisecond)
		if phone.get(t, "here", &here); here.Elsewhere.On {
			t.Fatal("it came back on by itself")
		}
	}

	// The box has a radio too, here a HopCell one. A message goes out through
	// one of them, and never through both.
	home := &ether{}
	box := home.radio(t, false)
	box.lines.Store(true)
	check(t, main.do("radio-use", map[string]string{"port": box.at}, nil))
	until(t, "the box's radio", func() bool { return box.telling.Load() })
	check(t, phone.do("pocket-name", map[string]string{"name": "Ben"}, nil))
	check(t, phone.do("pocket-say", map[string]string{"chat": "Public", "body": "Only once"}, nil))
	until(t, "the message on the phone's radio", func() bool { return len(said(far[0], "Only once")) == 1 })
	home.mu.Lock()
	both := len(home.all)
	home.mu.Unlock()
	if both != 0 {
		t.Fatal("it went out through the box's radio too")
	}

	check(t, main.page.Close()) // the box is gone
	until(t, "Zed to hear Ben", func() bool { return chatOf(far[0], "Ben") != "" })
	check(t, far[0].SetName("Zed")) // says hello again, for Ben
	until(t, "Ben to hear Zed", func() bool { look(); return slicesHave(at.Chats, "Zed") })
	check(t, far[0].Say(chatOf(far[0], "Ben"), "No internet here"))
	until(t, "the message", func() bool {
		for _, l := range look().Lines {
			if l.Text == "No internet here" {
				return at.New == 1
			}
		}
		return false
	})
	check(t, phone.do("pocket-say", map[string]string{"chat": at.Lines[len(at.Lines)-1].Chat, "body": "Nor here"}, nil))
	until(t, "the answer", func() bool { return len(said(far[0], "Nor here")) == 1 })
	check(t, phone.do("pocket-use", map[string]bool{"on": false}, nil))
	if look().Radio.Port != "" || len(at.Lines) < 2 {
		t.Fatalf("%+v", at)
	}
}

//go:build attacktest

package tests

import (
	"encoding/json"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bclml/yourbook/src/homelink"
	"github.com/bclml/yourbook/src/house"
	"github.com/bclml/yourbook/src/machine"
	"github.com/bclml/yourbook/src/web"
)

type computer struct {
	browser
	page *web.Server
}

// startComputer runs YourBook's page with a browser signed in to it.
func startComputer(t *testing.T, root, homeListen string) *computer {
	t.Helper()
	return startMachine(t, root, homeListen, nil)
}

// startMachine does the same for the YourBook system, which has no screen.
func startMachine(t *testing.T, root, homeListen string, m *machine.Machine) *computer {
	t.Helper()
	l := must(net.Listen("tcp", "127.0.0.1:0"))
	h := openHouse(t, root)
	s := must(web.New(h, l.Addr(), web.Options{
		HomeListen: homeListen, StoreFor: func(name string) string { return filepath.Join(root, "stores", name) },
		Machine: m, CopyIn: filepath.Join(root, "copy"),
	}))
	check(t, s.DoorProblem())
	server := httptest.NewUnstartedServer(s)
	server.Listener.Close()
	server.Listener = l
	server.Start()
	t.Cleanup(func() { server.Close(); s.Close() })
	c := &computer{browser{t, server.URL, &http.Client{Jar: must(cookiejar.New(nil))}}, s}
	must(c.http.Get(s.URL())).Body.Close()
	return c
}

type seen struct {
	Ready, Remote bool
	People        []house.Person
	Me            string
	Feed          []struct{ Body string }
	Home          *struct {
		On      bool
		Devices []struct{ ID, Name string }
	}
	Error string
}

func (c *computer) look(t *testing.T) (p seen, status int) {
	t.Helper()
	res := must(c.http.Get(c.base + "/api/page"))
	defer res.Body.Close()
	check(t, json.NewDecoder(res.Body).Decode(&p))
	return p, res.StatusCode
}

// A family's second computer uses the box, and can do no more than it should.
func TestAnotherComputerUsesTheBox(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	in := func(name string) string { return filepath.Join(dir, name) }
	homeListen := must(net.Listen("tcp4", "127.0.0.1:0"))
	address := homeListen.Addr().String()
	homeListen.Close()
	main := startComputer(t, in("main"), address)
	check(t, main.do("setup", map[string]string{"name": "Ana", "store": in("ana"), "password": "ana's password"}, nil))

	var code struct{ Code string }
	if c, err := net.DialTimeout("tcp4", address, time.Second); err == nil {
		c.Close()
		t.Fatal("computers could connect before Ana allowed it")
	}
	check(t, main.do("home-open", map[string]bool{"on": true}, nil))
	check(t, main.do("home-code", struct{}{}, &code))

	laptop, thief := startComputer(t, in("laptop"), freePort(t)), startComputer(t, in("thief"), freePort(t))
	check(t, laptop.do("link", map[string]string{"code": code.Code}, nil))
	if thief.do("link", map[string]string{"code": code.Code}, nil) == nil {
		t.Fatal("a code worked twice")
	}

	// Ben joins from the laptop and uses his section there.
	p, _ := laptop.look(t)
	if p.Ready || !p.Remote || len(p.People) != 1 || p.People[0].Name != "Ana" {
		t.Fatalf("%+v", p)
	}
	ben := map[string]string{"name": "Ben", "password": "ben's password", "store": in("elsewhere")}
	if laptop.do("setup", ben, nil) == nil {
		t.Fatal("joined without being asked")
	}
	var join, made struct{ Code, Warning string }
	check(t, main.do("join-code", struct{}{}, &join))
	ben["join"] = join.Code
	check(t, laptop.do("setup", ben, &made))
	if made.Warning != "" {
		t.Fatalf("%+v", made)
	}
	if _, err := os.Stat(in("elsewhere")); err == nil {
		t.Fatal("another computer chose a folder on the box")
	}
	check(t, laptop.do("post", map[string]string{"body": "from the laptop"}, nil))
	if p, _ = laptop.look(t); !p.Ready || len(p.Feed) != 1 || p.Home != nil {
		t.Fatalf("%+v", p)
	}
	if p, _ = main.look(t); len(p.Feed) != 0 {
		t.Fatal("Ana sees Ben's posts without being his friend")
	}

	// A browser sends cookies of other programs too. Ana's own sign-in, used on
	// the laptop's page, must not count there.
	stray := must(http.NewRequest("GET", laptop.base+"/api/page", nil))
	for _, jar := range []*computer{main, laptop} {
		for _, c := range jar.http.Jar.Cookies(stray.URL) {
			if jar == main || !strings.HasSuffix(c.Name, "-person") {
				stray.AddCookie(c)
			}
		}
	}
	res := must(http.DefaultClient.Do(stray))
	p = seen{}
	check(t, json.NewDecoder(res.Body).Decode(&p))
	if res.Body.Close(); p.Ready {
		t.Fatal("another program's cookie reached the box")
	}

	// Nothing that reaches into the box computer's folders works from there, even
	// if the laptop's own program is changed to ask for it.
	link := must(homelink.Saved(in("laptop")))
	session := homelink.WithSession(&http.Request{Header: cookieHeader(laptop)}, sessionName(laptop))
	write(t, dir, "private/diary.txt", "Ana's")
	for path, body := range map[string]any{
		"plan":      map[string]any{"store": in("ben"), "folders": []string{in("private")}},
		"restore":   map[string]string{"id": "x", "into": in("out")},
		"move-out":  map[string]string{"into": in("out"), "password": "ben's password"},
		"recover":   map[string]string{"store": in("ana"), "code": "x", "password": "x"},
		"home-code": struct{}{},
		"import":    map[string]any{"paths": []string{in("private")}},
		"delete":    map[string]string{"id": "x", "password": "x"},
	} {
		if err := link.Call(t.Context(), path, session, body, nil); err == nil || !strings.Contains(err.Error(), "only works on the computer") {
			t.Errorf("%s from another computer: %v", path, err)
		}
	}
	// The radios are set up from a linked phone too, by whoever runs the box.
	for _, path := range []string{"radio-setup", "radio-use", "radio-pair", "radio-link"} {
		if err := link.Call(t.Context(), path, session, struct{}{}, nil); err == nil || !strings.Contains(err.Error(), "only the person who runs this box") {
			t.Errorf("%s from another computer, by someone else: %v", path, err)
		}
	}
	if link.Call(t.Context(), "places?name=x", session, nil, nil) == nil {
		t.Error("another computer can list the box's folders")
	}
	// Websites can't act through the laptop's page either.
	req := must(http.NewRequest("POST", laptop.base+"/api/post", strings.NewReader(`{"body":"x"}`)))
	req.Header.Set("Origin", "https://evil.example")
	for _, c := range laptop.http.Jar.Cookies(req.URL) {
		req.AddCookie(c)
	}
	res = must(http.DefaultClient.Do(req))
	if res.Body.Close(); res.StatusCode != http.StatusForbidden {
		t.Error("a website posted through the laptop:", res.Status)
	}

	// Removing the laptop works at once, signed in or not.
	p, _ = main.look(t)
	if p.Home == nil || len(p.Home.Devices) != 1 {
		t.Fatalf("%+v", p.Home)
	}
	check(t, main.do("home-remove", map[string]string{"id": p.Home.Devices[0].ID}, nil))
	if p, status := laptop.look(t); status != http.StatusBadGateway || !strings.Contains(p.Error, "removed") {
		t.Fatal(status, p)
	}
	// It can then become a box of its own.
	check(t, laptop.do("unlink", struct{}{}, nil))
	check(t, laptop.do("setup", map[string]string{"name": "Ben", "store": in("own"), "password": "ben's password"}, nil))
	if p, _ := laptop.look(t); !p.Ready || p.Remote {
		t.Fatalf("%+v", p)
	}
}

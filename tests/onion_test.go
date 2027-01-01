//go:build attacktest

package tests

import (
	"context"
	"encoding/base32"
	"errors"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bclml/yourbook/src/talk"
	"github.com/bclml/yourbook/src/tor"
)

// onions imitates Tor inside one test.
type onions struct {
	mu sync.Mutex
	at map[string]string
}

func (o *onions) Publish(seed []byte, to string) (string, error) {
	name := strings.ToLower(base32.StdEncoding.EncodeToString(append(seed, "xyz"...))) + ".onion"
	o.mu.Lock()
	defer o.mu.Unlock()
	o.at[name] = to
	return name, nil
}

func (o *onions) Unpublish(name string) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	delete(o.at, name)
	return nil
}

func (o *onions) Dial(ctx context.Context, name string) (net.Conn, error) {
	o.mu.Lock()
	to := o.at[name]
	o.mu.Unlock()
	if to == "" {
		return nil, errors.New("not reachable")
	}
	return (&net.Dialer{}).DialContext(ctx, "tcp", to)
}

// Everyone is behind strict routers, all addresses change at once, and no
// friend is left who knows where anyone went.
func TestTorReunitesHomes(t *testing.T) {
	t.Parallel()
	service, network := addressService(t, 0), &onions{at: map[string]string{}}
	alice, bob := behindRouter(t, "alice", service), behindRouter(t, "bob", service)
	alice.options.Onions, bob.options.Onions = network, network
	alice.restart(t)
	bob.restart(t)
	swapCodes(t, alice.Box, bob.Box)
	chat(t, alice.Box, bob.Box, "before")
	check(t, alice.Close())
	check(t, bob.Close())
	alice.Box, bob.Box = nil, nil
	alice.restart(t)
	bob.restart(t)
	chat(t, alice.Box, bob.Box, "after moving")

	// Someone who learns the address but holds no friendship gets nothing.
	network.mu.Lock()
	defer network.mu.Unlock()
	for _, door := range network.at {
		res := must(http.Post("http://"+door+"/whereabouts", "application/json", strings.NewReader(`{"label":"","sealed":""}`)))
		res.Body.Close()
		if res.StatusCode != http.StatusNotFound {
			t.Fatal(res.Status)
		}
	}
}

// This one uses the real Tor network, so it runs only when asked:
// YOURBOOK_TOR=path/to/tor
func TestRealTor(t *testing.T) {
	program := os.Getenv("YOURBOOK_TOR")
	if program == "" {
		t.Skip("YOURBOOK_TOR is not set")
	}
	n := must(tor.Start(t.Context(), program, t.TempDir()))
	defer n.Close()
	l := must(net.Listen("tcp", "127.0.0.1:0"))
	defer l.Close()
	go http.Serve(l, http.NotFoundHandler())
	began := time.Now()
	onion := must(n.Publish(make([]byte, 32), l.Addr().String()))
	t.Log("address after", time.Since(began))
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Minute)
	defer cancel()
	for {
		try, stop := context.WithTimeout(ctx, 30*time.Second)
		c, err := n.Dial(try, onion)
		stop()
		if err == nil {
			c.Close()
			t.Log("reached after", time.Since(began))
			return
		}
		if ctx.Err() != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Second)
	}
}

// The whole path over the real Tor network: two homes lose each other, and find
// each other again with nobody's help.
func TestRealTorReunitesHomes(t *testing.T) {
	program := os.Getenv("YOURBOOK_TOR")
	if program == "" {
		t.Skip("YOURBOOK_TOR is not set")
	}
	service := addressService(t, 0)
	alice, bob := behindRouter(t, "alice", service), behindRouter(t, "bob", service)
	for _, h := range []*starlinkHome{alice, bob} {
		n := must(tor.Start(t.Context(), program, t.TempDir()))
		defer n.Close()
		h.options.Onions, h.options.Every = n, 2*time.Second
		h.restart(t)
	}
	swapCodes(t, alice.Box, bob.Box)
	chat(t, alice.Box, bob.Box, "before")
	check(t, alice.Close())
	check(t, bob.Close())
	alice.Box, bob.Box = nil, nil
	alice.restart(t)
	bob.restart(t)
	began := time.Now()
	must(alice.Talk().Send(talk.Chat, []talk.PersonID{boxID(bob.Box)}, "", "after moving"))
	for len(bob.Talk().Messages(talk.Chat)) < 2 {
		if time.Since(began) > 4*time.Minute {
			t.Fatal("they did not find each other")
		}
		time.Sleep(200 * time.Millisecond)
	}
	t.Log("together again after", time.Since(began))
}

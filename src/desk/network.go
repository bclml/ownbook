package desk

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"sync"
	"time"

	"github.com/bclml/ownbook/src/identity"
	"github.com/bclml/ownbook/src/share"
)

// A shared document stays on its owner's box. Friends open it there and save it
// there, so there is always one newest version.

const (
	boxNumber = 1
	patience  = 15 * time.Second
	maxAnswer = 2 << 20
)

func (s *Service) serve() error {
	l, err := s.node.Listen(share.Papers)
	if err != nil {
		return err
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /papers", func(w http.ResponseWriter, r *http.Request) {
		who, ok := s.who(w, r)
		if !ok {
			return
		}
		out := []Paper{}
		for _, p := range s.List() {
			if slices.Contains(p.With, who) {
				out = append(out, forFriend(p, who))
			}
		}
		json.NewEncoder(w).Encode(out)
	})
	mux.HandleFunc("GET /paper", func(w http.ResponseWriter, r *http.Request) {
		who, ok := s.who(w, r)
		if !ok {
			return
		}
		p, err := s.Get(r.URL.Query().Get("id"))
		if err != nil || !slices.Contains(p.With, who) {
			http.Error(w, "no such document", http.StatusNotFound)
			return
		}
		json.NewEncoder(w).Encode(forFriend(p, who))
	})
	mux.HandleFunc("POST /paper", func(w http.ResponseWriter, r *http.Request) {
		who, ok := s.who(w, r)
		if !ok {
			return
		}
		var in Paper
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBody+4096)).Decode(&in) != nil {
			http.Error(w, "not understood", http.StatusBadRequest)
			return
		}
		old, err := s.Get(in.ID)
		if err != nil || !slices.Contains(old.With, who) {
			http.Error(w, "no such document", http.StatusNotFound)
			return
		}
		p, newer, err := s.save(who, in)
		if err != nil {
			http.Error(w, "not accepted", http.StatusBadRequest)
			return
		}
		if newer {
			w.WriteHeader(http.StatusConflict)
		}
		json.NewEncoder(w).Encode(forFriend(p, who))
	})
	s.server = &http.Server{Handler: mux, ReadTimeout: patience, WriteTimeout: patience, IdleTimeout: time.Minute, MaxHeaderBytes: 8 << 10}
	go s.server.Serve(l)
	return nil
}

// forFriend leaves out who else it is shared with.
func forFriend(p Paper, who string) Paper {
	p.With = []string{who}
	return p
}

// who comes from the network, never from what someone says.
func (s *Service) who(w http.ResponseWriter, r *http.Request) (string, bool) {
	at, err := netip.ParseAddrPort(r.RemoteAddr)
	if err == nil {
		if c, ok := s.node.FriendAt(at.Addr(), share.Papers); ok {
			if fp, err := c.Fingerprint(); err == nil {
				return fp, true
			}
		}
	}
	http.Error(w, "not shared with you", http.StatusForbidden)
	return "", false
}

// Theirs is a document on a friend's box.
type Theirs struct {
	Owner string `json:"owner"`
	Name  string `json:"name"`
	Paper
}

// Shared asks friends' boxes what they share with this person. Boxes that are
// off are left out.
func (s *Service) Shared(ctx context.Context) []Theirs {
	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	var mu sync.Mutex
	var all sync.WaitGroup
	out := []Theirs{}
	for _, c := range s.node.Friends() {
		if !s.node.Connected(c) {
			continue
		}
		all.Go(func() {
			fp, err := c.Fingerprint()
			if err != nil {
				return
			}
			var papers []Paper
			if _, err := s.ask(ctx, c, http.MethodGet, "/papers", nil, &papers); err != nil {
				return
			}
			mu.Lock()
			defer mu.Unlock()
			for _, p := range papers[:min(len(papers), 500)] {
				if slices.Contains(kinds, p.Kind) {
					out = append(out, Theirs{fp, c.Name(), p.without()})
				}
			}
		})
	}
	all.Wait()
	slices.SortFunc(out, func(a, b Theirs) int { return b.Changed.Compare(a.Changed) })
	return out
}

// Look opens a friend's document.
func (s *Service) Look(ctx context.Context, owner, id string) (Paper, error) {
	c, err := s.friend(owner)
	if err != nil {
		return Paper{}, err
	}
	var p Paper
	if _, err := s.ask(ctx, c, http.MethodGet, "/paper?id="+url.QueryEscape(id), nil, &p); err != nil {
		return Paper{}, err
	}
	return p, p.validate()
}

// Write saves a change to a friend's document, like Save.
func (s *Service) Write(ctx context.Context, owner string, in Paper) (Paper, bool, error) {
	c, err := s.friend(owner)
	if err != nil {
		return Paper{}, false, err
	}
	var p Paper
	status, err := s.ask(ctx, c, http.MethodPost, "/paper", in, &p)
	if err != nil {
		return Paper{}, false, err
	}
	return p, status == http.StatusConflict, p.validate()
}

func (s *Service) friend(id string) (identity.Contact, error) {
	for _, c := range s.node.Friends() {
		if fp, err := c.Fingerprint(); err == nil && fp == id {
			return c, nil
		}
	}
	return identity.Contact{}, errors.New("you are not friends")
}

func (s *Service) ask(ctx context.Context, c identity.Contact, method, path string, in, out any) (int, error) {
	ctx, cancel := context.WithTimeout(ctx, patience)
	defer cancel()
	body, err := json.Marshal(in)
	if err != nil {
		return 0, err
	}
	r, err := http.NewRequestWithContext(ctx, method, "http://friend"+path, bytes.NewReader(body))
	if err != nil {
		return 0, err
	}
	client := http.Client{Transport: &http.Transport{DisableKeepAlives: true, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return s.node.Dial(ctx, c.DeviceAddress(boxNumber), share.Papers)
	}}}
	res, err := client.Do(r)
	if err != nil {
		return 0, errors.New(c.Name() + "'s box can't be reached now")
	}
	defer res.Body.Close()
	switch res.StatusCode {
	case http.StatusOK, http.StatusConflict:
		return res.StatusCode, json.NewDecoder(io.LimitReader(res.Body, maxAnswer)).Decode(out)
	case http.StatusForbidden, http.StatusNotFound:
		return 0, errors.New("that is no longer shared with you")
	}
	return 0, errors.New("their box did not accept it")
}

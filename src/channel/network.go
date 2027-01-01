package channel

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"syscall"
	"time"
)

// A network is a channel whose page shows the videos of several creators, with
// one subscription for all of them. Each creator keeps their own channel, on
// the same server or on another, with their own prices, numbers and files, and
// can leave at any time.
//
// When a network's subscriber opens a member's video, the network signs a pass
// that is good for one day. The member's channel knows the network's key, so it
// accepts the pass without asking anyone. The member counts how long the
// network's subscribers watched, and signs that number for the network, which
// uses it to divide the income. The network pays its members itself: nothing
// here moves money.

// Member is a channel in this network.
type Member struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	URL     string `json:"url"`
	Problem string `json:"problem,omitempty"`
	// Agreed is the split this member accepted last.
	Agreed  string           `json:"agreed,omitempty"`
	Seconds map[string]int64 `json:"seconds,omitempty"` // watched, by month
	Videos  []Shown          `json:"videos,omitempty"`
}

// Joined is a network this channel is in.
type Joined struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	URL    string `json:"url"`
	Agreed string `json:"agreed"`
}

// Split is how income is divided: the percentage that goes by time watched. The
// rest is divided equally.
type Split struct {
	ByTime int `json:"byTime"`
}

func (s Split) text() string { return fmt.Sprintf("%d%% by time watched, the rest equally", s.ByTime) }

// Pass lets a network's subscriber watch at a member's channel.
type Pass struct {
	For    string    `json:"for"`    // the member's ID
	Viewer string    `json:"viewer"` // differs per member, so they can't compare
	Until  time.Time `json:"until"`
}

func isNetwork(what string) (string, bool) { return strings.CutPrefix(what, "network:") }

func newSalt() []byte {
	salt := make([]byte, 32)
	rand.Read(salt)
	return salt
}

// mark is how a viewer is counted once. Without a secret, each view counts.
func (c *Channel) mark(viewer, view string) uint64 {
	if !viewerOK(viewer) {
		viewer = view
	}
	h := hmac.New(sha256.New, c.stats.Salt)
	io.WriteString(h, viewer)
	return binary.BigEndian.Uint64(h.Sum(nil))
}

// outward only connects to public addresses. Channel addresses come from other
// people, and must not be a way to reach devices at home.
var outward = &http.Client{
	Timeout: 20 * time.Second,
	Transport: &http.Transport{
		DialContext: (&net.Dialer{Timeout: 10 * time.Second, Control: func(_, address string, _ syscall.RawConn) error {
			at, err := netip.ParseAddrPort(address)
			if err != nil || !Public(at.Addr()) {
				return errors.New("that address is not on the internet")
			}
			return nil
		}}).DialContext,
		TLSHandshakeTimeout: 10 * time.Second, IdleConnTimeout: time.Minute, MaxIdleConnsPerHost: 8,
	},
	CheckRedirect: func(r *http.Request, via []*http.Request) error {
		if len(via) > 3 || r.URL.Scheme != "https" {
			return errors.New("too many detours")
		}
		return nil
	},
}

// Outward is for asking other channels.
func Outward() *http.Client { return outward }

// Internet is for bigger things, such as podcasts. It takes as long as it needs,
// and also only connects to public addresses.
func Internet() *http.Client {
	return &http.Client{Transport: outward.Transport, CheckRedirect: func(r *http.Request, via []*http.Request) error {
		if len(via) > 10 {
			return errors.New("too many detours")
		}
		return nil
	}}
}

// Public reports whether an address is on the open internet.
func Public(a netip.Addr) bool {
	a = a.Unmap()
	shared := netip.MustParsePrefix("100.64.0.0/10") // behind a provider's router
	return a.IsGlobalUnicast() && !a.IsPrivate() && !shared.Contains(a)
}

// CleanURL checks a channel's address.
func CleanURL(s string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(s))
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || len(s) > 500 {
		return "", errors.New("a channel's address starts with https://")
	}
	return "https://" + u.Host + strings.TrimSuffix(u.Path, "/"), nil
}

// Ask fetches something a channel signed.
func Ask(ctx context.Context, client *http.Client, address, purpose, id string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return err
	}
	res, err := client.Do(req)
	if err != nil {
		return errors.New("that channel can't be reached right now")
	}
	defer res.Body.Close()
	var s Signed
	if res.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(res.Body, 32<<20)).Decode(&s) != nil {
		return errors.New("that is not an Ownbook channel")
	}
	if id == "" { // the first time: the listing says who it is
		var l Listing
		if err := json.Unmarshal(s.Data, &l); err != nil {
			return errors.New("that is not an Ownbook channel")
		}
		id = l.ID
	}
	return Check(id, purpose, s, out)
}

// AddMember puts a channel in this network. Its creator must also join, in
// their own studio.
func (c *Channel) AddMember(ctx context.Context, address string) error {
	address, err := CleanURL(address)
	if err != nil {
		return err
	}
	var l Listing
	if err := Ask(ctx, outward, address+"/api/channel", "listing", "", &l); err != nil {
		return err
	}
	if l.ID == c.ID() {
		return errors.New("that is this channel")
	}
	return c.change(func(s *state) error {
		if slices.ContainsFunc(s.Members, func(m Member) bool { return m.ID == l.ID }) {
			return errors.New("that channel is already in the network")
		}
		if len(s.Members) >= 200 {
			return errors.New("a network can have up to 200 channels")
		}
		s.Members = append(s.Members, Member{ID: l.ID, Name: l.Name, URL: address, Seconds: map[string]int64{}})
		return nil
	})
}

// RemoveMember takes a channel out. Time already counted stays on record.
func (c *Channel) RemoveMember(id string) error {
	return c.change(func(s *state) error {
		s.Members = slices.DeleteFunc(s.Members, func(m Member) bool { return m.ID == id })
		return nil
	})
}

// JoinNetwork accepts a network's subscribers for the videos marked for it.
func (c *Channel) JoinNetwork(ctx context.Context, address string) error {
	address, err := CleanURL(address)
	if err != nil {
		return err
	}
	var l Listing
	if err := Ask(ctx, outward, address+"/api/channel", "listing", "", &l); err != nil {
		return err
	}
	return c.change(func(s *state) error {
		s.Networks = slices.DeleteFunc(s.Networks, func(n Joined) bool { return n.ID == l.ID })
		s.Networks = append(s.Networks, Joined{ID: l.ID, Name: l.Name, URL: address})
		return nil
	})
}

// LeaveNetwork stops accepting new passes at once. Passes already given run out
// within a day.
func (c *Channel) LeaveNetwork(id string) error {
	return c.change(func(s *state) error {
		s.Networks = slices.DeleteFunc(s.Networks, func(n Joined) bool { return n.ID == id })
		return nil
	})
}

// Terms is how a network says it divides its income.
type Terms struct {
	Split    string `json:"split"`
	Proposed string `json:"proposed"`
}

// Terms tells members what they can agree to.
func (c *Channel) Terms() Terms {
	c.mu.Lock()
	defer c.mu.Unlock()
	t := Terms{Split: c.s.Split.text()}
	if c.s.Proposed != nil {
		t.Proposed = c.s.Proposed.text()
	}
	return t
}

// Propose suggests another split. It only counts once every member agreed.
func (c *Channel) Propose(split Split) error {
	if split.ByTime < 0 || split.ByTime > 100 {
		return errors.New("choose a percentage from 0 to 100")
	}
	return c.change(func(s *state) error {
		s.Proposed = &split
		s.settle()
		return nil
	})
}

func (s *state) settle() {
	if s.Proposed == nil || slices.ContainsFunc(s.Members, func(m Member) bool { return m.Agreed != s.Proposed.text() }) {
		return
	}
	s.Split, s.Proposed = *s.Proposed, nil
}

// Agree accepts a network's split.
func (c *Channel) Agree(ctx context.Context, id string) error {
	c.mu.Lock()
	i := slices.IndexFunc(c.s.Networks, func(n Joined) bool { return n.ID == id })
	if i < 0 {
		c.mu.Unlock()
		return errors.New("you are not in that network")
	}
	network := c.s.Networks[i]
	c.mu.Unlock()
	var t Terms
	if err := Ask(ctx, outward, network.URL+"/api/terms", "terms", network.ID, &t); err != nil {
		return err
	}
	return c.change(func(s *state) error {
		for i := range s.Networks {
			if s.Networks[i].ID == id {
				s.Networks[i].Agreed = t.Split
				if t.Proposed != "" {
					s.Networks[i].Agreed = t.Proposed
				}
			}
		}
		return nil
	})
}

// Tally is what a member tells a network.
type Tally struct {
	For     string           `json:"for"`
	Agreed  string           `json:"agreed"`
	Seconds map[string]int64 `json:"seconds"`
}

// Tally answers a network this channel is in.
func (c *Channel) Tally(network string) (Signed, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	i := slices.IndexFunc(c.s.Networks, func(n Joined) bool { return n.ID == network })
	if i < 0 {
		return Signed{}, errors.New("not in that network")
	}
	t := Tally{For: network, Agreed: c.s.Networks[i].Agreed, Seconds: map[string]int64{}}
	for name, m := range c.stats.Months {
		if n := m.Networks[network]; n > 0 {
			t.Seconds[name] = n
		}
	}
	return c.sign("tally", t)
}

// askMembers fetches every member's videos and numbers.
func (c *Channel) askMembers(ctx context.Context) {
	c.mu.Lock()
	members := slices.Clone(c.s.Members)
	c.mu.Unlock()
	for _, m := range members {
		if ctx.Err() != nil {
			return
		}
		c.AskMember(ctx, m)
	}
}

// AskMember looks at one member's channel again.
func (c *Channel) AskMember(ctx context.Context, m Member) error {
	var l Listing
	var t Tally
	err := Ask(ctx, outward, m.URL+"/api/channel", "listing", m.ID, &l)
	if err == nil {
		if err = Ask(ctx, outward, m.URL+"/api/tally?network="+c.ID(), "tally", m.ID, &t); err != nil || t.For != c.ID() {
			err = errors.New("its creator has not joined this network yet")
		}
	}
	return errors.Join(err, c.change(func(s *state) error {
		i := slices.IndexFunc(s.Members, func(o Member) bool { return o.ID == m.ID })
		if i < 0 {
			return nil
		}
		o := &s.Members[i]
		if err != nil {
			o.Problem = err.Error()
			return nil
		}
		o.Problem, o.Name, o.Agreed, o.Seconds, o.Videos = "", l.Name, t.Agreed, t.Seconds, []Shown{}
		for _, v := range l.Videos[:min(len(l.Videos), 500)] {
			if v.Networks || v.Access == Free {
				o.Videos = append(o.Videos, v)
			}
		}
		s.settle()
		return nil
	}))
}

// PassFor gives a subscriber of this network a pass for a member's channel.
func (c *Channel) PassFor(viewer, member string) (Signed, string, error) {
	if !viewerOK(viewer) {
		return Signed{}, "", errors.New("subscribe first")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	i := slices.IndexFunc(c.s.Members, func(m Member) bool { return m.ID == member })
	if i < 0 {
		return Signed{}, "", errors.New("that channel is not in this network")
	}
	if !slices.ContainsFunc(c.s.Grants[hash(viewer)], func(g Grant) bool { return g.good() && strings.HasPrefix(g.What, "tier:") }) {
		return Signed{}, "", errors.New("subscribe first")
	}
	h := hmac.New(sha256.New, c.s.Key)
	io.WriteString(h, "viewer\n"+member+"\n"+viewer)
	signed, err := c.sign("pass", Pass{For: member, Viewer: fmt.Sprintf("%x", h.Sum(nil)), Until: time.Now().UTC().Add(24 * time.Hour)})
	return signed, c.s.Members[i].URL, err
}

// UsePass lets a network's subscriber in. The pass names them, so passing it on
// gives others the same one identity, for a day.
func (c *Channel) UsePass(viewer, network string, pass Signed) error {
	if !viewerOK(viewer) {
		return errors.New("reload the page and try again")
	}
	var p Pass
	if err := Check(network, "pass", pass, &p); err != nil {
		return err
	}
	if p.For != c.ID() || time.Now().After(p.Until) || time.Until(p.Until) > 25*time.Hour {
		return errors.New("that pass has run out; open the video from the network again")
	}
	return c.change(func(s *state) error {
		if !slices.ContainsFunc(s.Networks, func(n Joined) bool { return n.ID == network }) {
			return errors.New("this channel is not in that network")
		}
		s.grant(viewer, Grant{What: "network:" + network, Until: p.Until})
		return nil
	})
}

// Share is what one member is owed for one month.
type Share struct {
	Member  string `json:"member"`
	Name    string `json:"name"`
	Seconds int64  `json:"seconds"`
	Amount  int64  `json:"amount"`
}

// Shares divides each month's subscription income, and shows the figures behind it.
func (c *Channel) Shares() map[string][]Share {
	c.mu.Lock()
	defer c.mu.Unlock()
	income := map[string]int64{}
	for _, s := range c.s.Sales {
		if strings.HasPrefix(s.What, "tier:") {
			income[s.At.Format("2006-01")] += s.Amount
		}
	}
	out := map[string][]Share{}
	for month, total := range income {
		var all int64
		for _, m := range c.s.Members {
			all += m.Seconds[month]
		}
		if len(c.s.Members) == 0 {
			continue
		}
		byTime := total * int64(c.s.Split.ByTime) / 100
		if all == 0 {
			byTime = 0
		}
		for _, m := range c.s.Members {
			share := Share{Member: m.ID, Name: m.Name, Seconds: m.Seconds[month], Amount: (total - byTime) / int64(len(c.s.Members))}
			if all > 0 {
				share.Amount += int64(float64(byTime) * float64(m.Seconds[month]) / float64(all))
			}
			out[month] = append(out[month], share)
		}
	}
	return out
}

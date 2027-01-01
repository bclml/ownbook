//go:build attacktest

package tests

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bclml/yourbook/src/box"
	"github.com/bclml/yourbook/src/channel"
	"github.com/bclml/yourbook/src/media"
	"github.com/bclml/yourbook/src/store"
	"github.com/bclml/yourbook/src/watch"
)

// film is a video of about n bytes, as it is after the place was taken out.
func film(n int) []byte {
	sound := make([]byte, 0, n)
	for i := 0; len(sound) < n; i++ {
		sound = append(sound, byte(i), byte(i>>8), byte(i>>16), 7)
	}
	v := atom("ftyp", "isom") + atom("moov", atom("mvhd", strings.Repeat("\x00", 100)), track("vide", "avc1"), track("soun", "mp4a")) + atom("mdat", string(sound))
	return must(io.ReadAll(must(media.MovieForFriends(strings.NewReader(v), int64(len(v))))))
}

// shop imitates Stripe.
type shop struct {
	mu       sync.Mutex
	sessions map[string]url.Values
	paid     map[string]bool
	status   string // of every subscription
}

func (s *shop) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if r.Header.Get("Authorization") != "Bearer sk_test_right" {
		w.WriteHeader(http.StatusUnauthorized)
		io.WriteString(w, `{"error":{"message":"wrong key"}}`)
		return
	}
	r.ParseForm()
	path := strings.TrimPrefix(r.URL.Path, "/")
	switch {
	case r.Method == "POST" && path == "checkout/sessions":
		id := "cs_" + string(rune('a'+len(s.sessions)))
		s.sessions[id] = r.Form
		json.NewEncoder(w).Encode(map[string]string{"id": id, "url": "https://pay.example/" + id})
	case path == "checkout/sessions":
		io.WriteString(w, `{}`)
	case strings.HasPrefix(path, "checkout/sessions/"):
		id := strings.TrimPrefix(path, "checkout/sessions/")
		out := map[string]any{"status": "open", "payment_status": "unpaid"}
		if s.paid[id] {
			out = map[string]any{"status": "complete", "payment_status": "paid", "amount_total": 500}
			if s.sessions[id].Get("mode") == "subscription" {
				out["subscription"] = "sub_" + id
			}
		}
		json.NewEncoder(w).Encode(out)
	case strings.HasPrefix(path, "subscriptions/"):
		if r.Method == "POST" {
			s.status = "canceling"
		}
		json.NewEncoder(w).Encode(map[string]any{"status": "active", "cancel_at_period_end": s.status == "canceling"})
	case path == "invoices":
		json.NewEncoder(w).Encode(map[string]any{"data": []any{map[string]any{"id": "in_" + r.Form.Get("subscription"), "status": "paid", "amount_paid": 900, "created": time.Now().Unix(), "billing_reason": "subscription_create"}}})
	default:
		http.NotFound(w, r)
	}
}

// publicChannel is a creator's channel on a web server.
func publicChannel(t *testing.T, name string) (*channel.Channel, string) {
	t.Helper()
	var c *channel.Channel
	s := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { c.Viewers().ServeHTTP(w, r) }))
	s.StartTLS()
	c = must(channel.Open(t.TempDir(), store.Lock{Key: bytes.Repeat([]byte{7}, 32)}, name, s.URL))
	t.Cleanup(func() { s.Close(); c.Close() })
	return c, s.URL
}

var payments = &shop{sessions: map[string]url.Values{}, paid: map[string]bool{}}

func init() {
	trial := httptest.NewTLSServer(http.NotFoundHandler()) // all test servers share its certificate
	client := trial.Client()
	client.Transport.(*http.Transport).DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, address)
	}
	channel.TryWith(client, httptest.NewServer(payments).URL+"/")
}

func add(t *testing.T, c *channel.Channel, d channel.Details, content []byte) string {
	t.Helper()
	v, err := c.SaveVideo("", d)
	check(t, err)
	check(t, c.Import(v.ID, bytes.NewReader(content), int64(len(content))))
	return v.ID
}

type viewer struct {
	*http.Client
	base string
}

func newViewer(base string) viewer {
	c := *channel.Outward()
	c.Jar = must(cookiejar.New(nil))
	v := viewer{&c, base}
	must(v.Get(base + "/api/me")).Body.Close()
	return v
}

func (v viewer) watch(id string) (int, []byte) {
	res := must(v.Get(v.base + "/api/watch?id=" + id))
	defer res.Body.Close()
	return res.StatusCode, must(io.ReadAll(res.Body))
}

func (v viewer) tell(path string, in any) (map[string]string, int) {
	res := must(v.Post(v.base+path, "application/json", bytes.NewReader(must(json.Marshal(in)))))
	defer res.Body.Close()
	out := map[string]string{}
	json.NewDecoder(res.Body).Decode(&out)
	return out, res.StatusCode
}

// Free, bought, subscribed and given videos, with the numbers a creator sees.
func TestCreatorsChannel(t *testing.T) {
	t.Parallel()
	c, base := publicChannel(t, "Mia")
	content := film(5 << 20)
	check(t, c.SetSettings(channel.Settings{Name: "Mia", Currency: "cad", Grace: 3, Tiers: []channel.Tier{{Name: "Fan", Price: 900, NoAds: true}}}))
	tier := c.Overview().Tiers[0].ID
	free := add(t, c, channel.Details{Title: "Free", Access: channel.Free, Ads: true, Spread: channel.SpreadFree}, content)
	bought := add(t, c, channel.Details{Title: "Film", Access: channel.Buy, Price: 500, Spread: channel.SpreadLocked}, content)
	fans := add(t, c, channel.Details{Title: "Fans", Access: channel.Members, Spread: channel.SpreadNever}, content)
	hidden := add(t, c, channel.Details{Title: "Draft", Access: channel.Free, Spread: channel.SpreadNever, Hidden: true}, content)
	add(t, c, channel.Details{Title: "Spot", Access: channel.Free, Spread: channel.SpreadNever, Sponsor: "Bikes Inc", Link: "https://bikes.example"}, content)

	v := newViewer(base)
	if code, got := v.watch(free); code != 200 || !bytes.Equal(got, content) {
		t.Fatal("the free video is not the one that was added:", code, len(got))
	}
	for _, id := range []string{bought, fans, hidden} {
		if code, _ := v.watch(id); code != http.StatusForbidden {
			t.Error("watched without paying:", id, code)
		}
	}
	if _, code := v.tell("/api/buy", map[string]string{"what": "video:" + bought}); code == 200 {
		t.Error("sold something without a payment account")
	}
	if c.SetStripe(t.Context(), "sk_test_wrong") == nil {
		t.Error("took a wrong key")
	}
	check(t, c.SetStripe(t.Context(), "sk_test_right"))

	// Going to the "paid" page doesn't help until the provider says so.
	buy := func(what string) string {
		t.Helper()
		out, code := v.tell("/api/buy", map[string]string{"what": what})
		if code != 200 {
			t.Fatal(out)
		}
		return strings.TrimPrefix(out["url"], "https://pay.example/")
	}
	session := buy("video:" + bought)
	back := func(session string) {
		v.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		must(v.Get(base + "/paid?session=" + session)).Body.Close()
	}
	pay := func(session string) { payments.mu.Lock(); payments.paid[session] = true; payments.mu.Unlock() }
	back(session)
	if code, _ := v.watch(bought); code != http.StatusForbidden {
		t.Fatal("watched without paying")
	}
	pay(session)
	back(session)
	back(session) // counts once
	if code, got := v.watch(bought); code != 200 || !bytes.Equal(got, content) {
		t.Fatal("can't watch what was paid for:", code)
	}
	if code, _ := v.watch(fans); code != http.StatusForbidden {
		t.Error("one purchase opened the subscribers' videos")
	}
	if code, _ := newViewer(base).watch(bought); code != http.StatusForbidden {
		t.Error("someone else can watch what this viewer bought")
	}
	session = buy("tier:" + tier)
	pay(session)
	back(session)
	if code, _ := v.watch(fans); code != 200 {
		t.Error("a subscriber can't watch:", code)
	}
	if out, code := v.tell("/api/cancel", map[string]string{"tier": tier}); code != 200 {
		t.Error(out)
	}
	if code, _ := v.watch(fans); code != 200 {
		t.Error("cancelling took away what was already paid for")
	}

	// A gift code works once.
	ticket := must(c.NewTicket("video:"+bought, 30, "for Sam"))
	sam, kim := newViewer(base), newViewer(base)
	if out, code := sam.tell("/api/ticket", map[string]string{"code": strings.ToLower(ticket.Code)}); code != 200 {
		t.Error(out)
	}
	if _, code := kim.tell("/api/ticket", map[string]string{"code": ticket.Code}); code == 200 {
		t.Error("a gift code worked twice")
	}
	if code, _ := sam.watch(bought); code != 200 {
		t.Error("the gift doesn't open")
	}

	// Ads only for those who didn't pay for none.
	ad := func(v viewer) (a *channel.Ad) {
		res := must(v.Get(base + "/api/ad?video=" + free))
		defer res.Body.Close()
		json.NewDecoder(res.Body).Decode(&a)
		return a
	}
	if a := ad(kim); a == nil || a.Sponsor != "Bikes Inc" {
		t.Error("no ad:", a)
	}
	if a := ad(v); a != nil {
		t.Error("a subscriber without ads got one")
	}

	kim.tell("/api/seen", channel.Seen{View: channel.NewViewer(), Video: free, Seconds: 8, Reached: 10})
	n := must(c.Numbers())
	month := n.Months[time.Now().UTC().Format("2006-01")]
	if month == nil || month.Videos[free] == nil || month.Videos[free].Views != 1 || month.Videos[free].Bytes < int64(len(content)) {
		t.Errorf("%+v", month)
	}
	if i := slices.IndexFunc(n.Sales, func(s channel.Sale) bool { return s.Kind == "once" && s.Amount == 500 }); i < 0 || len(n.Sales) < 2 {
		t.Errorf("%+v", n.Sales)
	}
	for _, which := range []string{"videos", "ads", "money"} {
		var out bytes.Buffer
		if err := c.CSV(&out, which); err != nil || !strings.Contains(out.String(), ",") {
			t.Error(which, err, out.String())
		}
	}

	if data := must(json.Marshal(c.Overview())); bytes.Contains(data, []byte("sk_test")) {
		t.Error("the studio shows the payment key")
	}
}

// Many people can use one code, until it is full or over.
func TestChannelCodesAndStudioKey(t *testing.T) {
	t.Parallel()
	c, base := publicChannel(t, "Hall")
	code := must(c.SaveCode(channel.Code{Label: "Posters", Discount: 20, Trial: 14}))
	if where := must(c.CodeURL(code.ID)); where != base+"/c/"+code.ID {
		t.Error(where)
	}
	v := newViewer(base)
	v.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	for range 3 {
		must(v.Get(base + "/c/" + code.ID)).Body.Close()
	}
	if got := c.Overview().Codes[0]; got.Scans != 3 {
		t.Errorf("%+v", got)
	}
	code.Off = true
	must(c.SaveCode(code))
	res := must(v.Get(base + "/api/code?id=" + code.ID))
	if res.Body.Close(); res.StatusCode == 200 {
		t.Error("an ended offer still works")
	}

	studio := httptest.NewServer(c.PublicStudio())
	defer studio.Close()
	status := func(path, key string) int {
		req := must(http.NewRequest("GET", studio.URL+path, nil))
		req.AddCookie(&http.Cookie{Name: "ownbook-studio", Value: key})
		res := must(http.DefaultClient.Do(req))
		res.Body.Close()
		return res.StatusCode
	}
	key := must(c.NewStudioKey())
	if status("/overview", channel.NewViewer()) != 401 || status("/overview", "") != 401 || status("/overview", key) != 200 {
		t.Error("the studio's key is not checked")
	}
	must(c.NewStudioKey())
	if status("/overview", key) != 401 {
		t.Error("the old key still opens the studio")
	}
}

// Two creators share a network: one subscription, counted at both.
func TestCreatorNetwork(t *testing.T) {
	t.Parallel()
	hub, hubURL := publicChannel(t, "Network")
	mia, miaURL := publicChannel(t, "Mia")
	check(t, hub.SetSettings(channel.Settings{Name: "Network", Currency: "cad", Tiers: []channel.Tier{{Name: "All", Price: 900}}}))
	inside := add(t, mia, channel.Details{Title: "In the network", Access: channel.Members, Networks: true, Spread: channel.SpreadNever}, film(1<<20))
	own := add(t, mia, channel.Details{Title: "Only mine", Access: channel.Members, Spread: channel.SpreadNever}, film(1<<20))
	check(t, hub.AddMember(t.Context(), miaURL))
	check(t, mia.JoinNetwork(t.Context(), hubURL))

	v := newViewer(hubURL)
	if _, code := v.tell("/api/pass-for", map[string]string{"member": mia.ID()}); code == 200 {
		t.Error("a pass without a subscription")
	}
	ticket := must(hub.NewTicket("tier:"+hub.Overview().Tiers[0].ID, 30, ""))
	if out, code := v.tell("/api/ticket", map[string]string{"code": ticket.Code}); code != 200 {
		t.Fatal(out)
	}
	pass, code := v.tell("/api/pass-for", map[string]string{"member": mia.ID()})
	if code != 200 || pass["url"] != miaURL {
		t.Fatal(pass)
	}
	there := newViewer(miaURL)
	if out, code := there.tell("/api/pass", map[string]string{"network": hub.ID(), "pass": pass["pass"]}); code != 200 {
		t.Fatal(out)
	}
	if code, _ := there.watch(inside); code != 200 {
		t.Error("the pass doesn't open the network's video")
	}
	if code, _ := there.watch(own); code == 200 {
		t.Error("the pass opens more than the network's videos")
	}
	forged := "A" + pass["pass"][1:len(pass["pass"])-4] + "AAAA"
	if _, code := newViewer(miaURL).tell("/api/pass", map[string]string{"network": hub.ID(), "pass": forged}); code == 200 {
		t.Error("a forged pass was accepted")
	}
}

// Ann shares a creator's video. Her friend watches it from her box, even when
// the creator's server is gone. Videos that are locked still need their key.
func TestVideosSpreadOverFriends(t *testing.T) {
	t.Parallel()
	c, base := publicChannel(t, "Mia")
	content := film(5 << 20)
	id := add(t, c, channel.Details{Title: "Everywhere", Access: channel.Free, Spread: channel.SpreadFree}, content)
	paid := add(t, c, channel.Details{Title: "Paid", Access: channel.Buy, Price: 500, Spread: channel.SpreadLocked}, content)
	ann, annHome := newBox(t, "Ann")
	bob, _ := newBox(t, "Bob")
	defer ann.Close()
	defer bob.Close()
	makeFriends(t, ann, bob)

	followed := must(ann.Watch().Follow(t.Context(), base, false))
	check(t, ann.Watch().Refresh(t.Context(), followed))
	post := must(ann.ShareVideo(followed, id, "watch this"))
	until(t, "Ann's copy", func() bool {
		v := ann.Watch().View().Copies
		return len(v) == 1 && v[0].Bytes >= int64(len(content))
	})
	// What is on her drive can't be played without the key.
	check(t, filepath.Walk(annHome.Path("."), func(path string, info os.FileInfo, err error) error {
		if err == nil && info.Mode().IsRegular() && bytes.Contains(must(os.ReadFile(path)), content[3<<20:3<<20+64]) {
			t.Error("the video is readable in", path)
		}
		return err
	}))
	until(t, "the post", func() bool { return len(bob.Talk().Feed()) == 1 })
	check(t, bob.OpenShared(t.Context(), *post.Watch))

	before := must(c.Numbers()).Months[time.Now().UTC().Format("2006-01")]
	sent := int64(0)
	if before != nil && before.Videos[id] != nil {
		sent = before.Videos[id].Bytes
	}
	got := play(t, bob, followed, id, "")
	if !bytes.Equal(got.Body.Bytes(), content) {
		t.Fatal("not the same video:", got.Code, got.Body.Len())
	}
	if after := must(c.Numbers()).Months[time.Now().UTC().Format("2006-01")].Videos[id].Bytes; after-sent > int64(len(content))/2 {
		t.Error("the creator's server sent most of it again:", after-sent)
	}
	if part := play(t, bob, followed, id, "bytes=4194300-4194309"); part.Code != 206 || !bytes.Equal(part.Body.Bytes(), content[4194300:4194310]) {
		t.Error("a part across two pieces is wrong:", part.Code)
	}
	rec := httptest.NewRecorder()
	if err := bob.Watch().Play(rec, httptest.NewRequest("GET", "/", nil), followed, paid); err == nil && rec.Code == 200 {
		t.Error("watched a paid video for free")
	}
	check(t, bob.Watch().Keep(bob.Watch().View().Copies[0].List, watch.KeepNot))
	if len(bob.Watch().View().Copies) != 0 {
		t.Error("the copy stays although Bob doesn't want it")
	}
	check(t, c.RemoveVideo(id))
	check(t, ann.Watch().Refresh(t.Context(), followed))
	if len(ann.Watch().View().Copies) != 0 {
		t.Error("a video the creator took away is still on a viewer's box")
	}
}

func play(t *testing.T, b *box.Box, channelID, id, part string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest("GET", "/", nil)
	if part != "" {
		req.Header.Set("Range", part)
	}
	rec := httptest.NewRecorder()
	check(t, b.Watch().Play(rec, req, channelID, id))
	return rec
}

// A channel at home is only for friends.
func TestHomeChannel(t *testing.T) {
	t.Parallel()
	ann, _ := newBox(t, "Ann")
	bob, _ := newBox(t, "Bob")
	defer ann.Close()
	defer bob.Close()
	check(t, ann.StartChannel())
	content := film(1 << 20)
	id := add(t, ann.Channel(), channel.Details{Title: "Home video", Access: channel.Free, Spread: channel.SpreadLocked}, content)
	address := "friend:" + string(boxID(ann))
	if _, err := bob.Watch().Follow(t.Context(), address, false); err == nil {
		t.Error("a stranger follows a home channel")
	}
	makeFriends(t, ann, bob)
	followed := ""
	eventually(t, "the channel", func(ctx ctx) (err error) { followed, err = bob.Watch().Follow(ctx, address, false); return err })
	check(t, bob.Watch().Refresh(t.Context(), followed))
	if got := play(t, bob, followed, id, ""); !bytes.Equal(got.Body.Bytes(), content) {
		t.Error("not the same video:", got.Code, got.Body.Len())
	}
	if _, err := bob.ShareVideo(followed, id, "look"); err == nil {
		t.Error("shared a friend's private channel")
	}
}

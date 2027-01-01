//go:build attacktest

package tests

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bclml/yourbook/src/ask"
	"github.com/bclml/yourbook/src/box"
	"github.com/bclml/yourbook/src/desk"
	"github.com/bclml/yourbook/src/flash"
	"github.com/bclml/yourbook/src/hardware"
	"github.com/bclml/yourbook/src/music"
	"github.com/bclml/yourbook/src/pages"
	"github.com/bclml/yourbook/src/pdf"
	"github.com/bclml/yourbook/src/podcast"
	sales "github.com/bclml/yourbook/src/shop"
	"github.com/bclml/yourbook/src/smart"
	"github.com/bclml/yourbook/src/store"
	"github.com/bclml/yourbook/src/update"
)

// friendsWithFiles are two friends, and a stranger to one of them. The first
// has some files in her library.
func friendsWithFiles(t *testing.T) (ann, ben *box.Box, item func(name string) string) {
	t.Helper()
	dir := t.TempDir()
	ann, _ = newBox(t, "Ann")
	ben, _ = newBox(t, "Ben")
	t.Cleanup(func() { ann.Close(); ben.Close() })
	write(t, filepath.Join(dir, "in"), "song.mp3", "ID3 not really music")
	write(t, filepath.Join(dir, "in"), "lamp.jpg", photoWith("2024:05:01 10:00:00", 1, 40, 30))
	write(t, filepath.Join(dir, "in"), "pattern.pdf", "%PDF-1.4 a pattern")
	check(t, ann.SetPlan(box.BackupPlan{Store: filepath.Join(dir, "store"), Folders: []string{filepath.Join(dir, "in")}}))
	check(t, ann.BackUp(t.Context()))
	makeFriends(t, ann, ben)
	return ann, ben, func(name string) string { return itemNamed(t, must(ann.Library()), name).ID }
}

func TestPapersTogether(t *testing.T) {
	t.Parallel()
	ann, ben, _ := friendsWithFiles(t)
	p, _ := must2(ann.Desk().Save(desk.Paper{Kind: "text", Title: "Plan", Body: json.RawMessage(`{"info":{},"rows":[{"id":"r1","text":"1"}]}`)}))
	secret, _ := must2(ann.Desk().Save(desk.Paper{Kind: "text", Title: "Secret", Body: json.RawMessage(`{"info":{},"rows":[]}`)}))
	check(t, ann.Desk().Share(p.ID, []string{string(boxID(ben))}))
	var got []desk.Theirs
	until(t, "the shared paper", func() bool { got = ben.Desk().Shared(t.Context()); return len(got) == 1 && got[0].Title == "Plan" })
	owner := got[0].Owner
	if _, err := ben.Desk().Look(t.Context(), owner, secret.ID); err == nil {
		t.Fatal("read a paper that isn't shared")
	}
	theirs := must(ben.Desk().Look(t.Context(), owner, p.ID))
	theirs.Body = json.RawMessage(`{"info":{},"rows":[{"id":"r1","text":"2"}]}`)
	saved, newer, err := ben.Desk().Write(t.Context(), owner, theirs)
	check(t, err)
	if newer || saved.Version <= p.Version {
		t.Fatalf("%+v %v", saved, newer)
	}
	// Ann still has the old one open: hers must not silently replace Ben's.
	p.Body = json.RawMessage(`{"info":{},"rows":[{"id":"r1","text":"3"}]}`)
	if _, newer, err := ann.Desk().Save(p); err == nil && !newer {
		t.Error("an old version replaced a newer one")
	}
	if old := must(ann.Desk().Earlier(p.ID)); len(old) == 0 {
		t.Error("no earlier versions")
	}
	check(t, ann.Desk().Share(p.ID, nil))
	if _, err := ben.Desk().Look(t.Context(), owner, p.ID); err == nil {
		t.Error("still readable after sharing ended")
	}
}

func TestShopBetweenFriends(t *testing.T) {
	t.Parallel()
	ann, ben, item := friendsWithFiles(t)
	check(t, ann.Shop().SetFront(sales.Front{Open: true, Pay: "cash"}))
	l := must(ann.PutListing(sales.Listing{Title: "Pattern", Cents: 500, Currency: "CAD", Left: 1, File: item("pattern.pdf"), Items: []string{item("lamp.jpg")}}))
	var w []sales.Window
	until(t, "the shop", func() bool { w = ben.Shop().Visit(t.Context()); return len(w) == 1 && len(w[0].Listings) == 1 })
	if w[0].Listings[0].File == item("pattern.pdf") {
		t.Error("the window gives away the seller's file")
	}
	if _, err := ben.Shop().Buy(t.Context(), w[0].Seller, l.ID, 1, 1, "", "cheap"); err == nil {
		t.Error("bought for another price")
	}
	o := must(ben.Shop().Buy(t.Context(), w[0].Seller, l.ID, 1, 500, "please", "order-1"))
	again := must(ben.Shop().Buy(t.Context(), w[0].Seller, l.ID, 1, 500, "please", "order-1"))
	if again.ID != o.ID || len(ann.Shop().Look().Sold) != 1 {
		t.Error("asking twice made two orders")
	}
	if _, err := ben.Shop().Buy(t.Context(), w[0].Seller, l.ID, 1, 500, "", "order-2"); err == nil {
		t.Error("sold more than there is")
	}
	download := func() (int, string) {
		r := httptest.NewRecorder()
		if err := ben.Shop().ServeFile(r, httptest.NewRequest("GET", "/", nil), o.ID, func(http.Header, string) {}); err != nil {
			return 0, err.Error()
		}
		return r.Code, r.Body.String()
	}
	if code, body := download(); code == 200 && strings.Contains(body, "a pattern") {
		t.Error("downloaded before paying")
	}
	check(t, ann.Shop().Move(o.ID, sales.Accepted, "ok"))
	if ann.Shop().Move(o.ID, sales.Done, "") == nil {
		t.Error("skipped the payment")
	}
	check(t, ann.Shop().Move(o.ID, sales.Paid, ""))
	ben.Shop().News(t.Context())
	if code, body := download(); code != 200 || body != "%PDF-1.4 a pattern" {
		t.Error(code, body)
	}
	check(t, ann.Shop().Move(o.ID, sales.Done, ""))
	ben.Shop().News(t.Context())
	check(t, ben.Shop().Rate(t.Context(), o.ID, true, "lovely"))
	if s := ann.Shop().Look().Sold[0].Stamp; s == nil || s.Words != "lovely" {
		t.Errorf("%+v", s)
	}
}

func TestMusicForFriends(t *testing.T) {
	t.Parallel()
	ann, ben, item := friendsWithFiles(t)
	l := must(ann.Music().Put(music.List{Name: "Road", Items: []string{item("song.mp3")}}))
	if got := ben.Music().Friends(t.Context()); len(got) != 0 {
		t.Errorf("a private list is shown: %+v", got)
	}
	l.Shared = true
	must(ann.Music().Put(l))
	var got []music.Offer
	until(t, "the list", func() bool { got = ben.Music().Friends(t.Context()); return len(got) == 1 })
	r := httptest.NewRecorder()
	check(t, ben.Music().Play(r, httptest.NewRequest("GET", "/", nil), got[0].Owner, l.ID, l.Items[0]))
	if r.Body.String() != "ID3 not really music" {
		t.Errorf("%d %q", r.Code, r.Body)
	}
	r = httptest.NewRecorder()
	if err := ben.Music().Play(r, httptest.NewRequest("GET", "/", nil), got[0].Owner, l.ID, item("pattern.pdf")); err == nil && r.Code == 200 {
		t.Error("the list opens the rest of the library")
	}
}

func TestPagesAreRemembered(t *testing.T) {
	t.Parallel()
	ann, ben, _ := friendsWithFiles(t)
	p := ann.Pages()
	id, _ := must2(p.Seen(pages.Visit{URL: "https://example.com/bread?utm_source=x&id=7", Title: "Sourdough bread", Text: "Flour, water and salt. Wait a day."}))
	if id == "" {
		t.Fatal("not remembered")
	}
	for _, address := range []string{"https://bank.example.com/account", "https://example.com/login", "https://mail.google.com/mail/u/0", "http://192.168.1.1/", "file:///etc/passwd", "https://shop.example.com/checkout/pay"} {
		if id, _, err := p.Seen(pages.Visit{URL: address, Title: "x", Text: "secret secret"}); err == nil && id != "" {
			t.Errorf("remembered %s", address)
		}
	}
	got := p.Find("sourdough salt")
	if len(got) != 1 || strings.Contains(got[0].URL, "utm") || !strings.Contains(got[0].URL, "id=7") {
		t.Fatalf("%+v", got)
	}
	if len(p.Find("sourdough engine")) != 0 {
		t.Error("found a page without one of the words")
	}
	if got := ben.Pages().Friends(t.Context(), "sourdough"); len(got) != 0 {
		t.Errorf("friends see what was only read: %+v", got)
	}
	check(t, p.Set(id, true, true))
	until(t, "the page at a friend's", func() bool { return len(ben.Pages().Friends(t.Context(), "sourdough")) == 1 })
	check(t, p.Forget(id, time.Time{}))
	if len(p.Find("sourdough")) != 0 {
		t.Error("not forgotten")
	}
}

func TestPodcasts(t *testing.T) {
	t.Parallel()
	var base string
	mux := http.NewServeMux()
	mux.HandleFunc("/feed", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `<?xml version="1.0"?><rss xmlns:itunes="http://www.itunes.com/dtds/podcast-1.0.dtd"><channel><title>Boats</title><description>About &lt;b&gt;boats&lt;/b&gt;</description>`)
		for i := range 3 {
			fmt.Fprintf(w, `<item><title>Part %d</title><guid>g%d</guid><pubDate>Mon, 0%d Jun 2026 10:00:00 GMT</pubDate><enclosure url="%s/%d.mp3" type="audio/mpeg" length="9"/></item>`, i+1, i+1, i+1, base, i+1)
		}
		fmt.Fprint(w, `</channel></rss>`)
	})
	mux.HandleFunc("/{file}", func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, "sound of ", r.PathValue("file")) })
	server := httptest.NewTLSServer(mux)
	defer server.Close()
	base = server.URL
	dir := t.TempDir()
	lock := store.Lock{Key: bytes.Repeat([]byte{7}, 32)}
	s := must(podcast.Open(filepath.Join(dir, "p.json"), filepath.Join(dir, "files"), lock, server.Client()))
	check(t, s.Follow(t.Context(), base+"/feed"))
	shows, _ := s.Shows()
	if len(shows) != 1 || shows[0].Title != "Boats" || len(shows[0].Episodes) != 3 || shows[0].Episodes[0].Title != "Part 3" || strings.Contains(shows[0].About, "<") {
		t.Fatalf("%+v", shows)
	}
	show, e := shows[0].ID, shows[0].Episodes[0].ID
	check(t, s.Fetch(t.Context(), show, e))
	r := httptest.NewRecorder()
	check(t, s.Serve(r, httptest.NewRequest("GET", "/", nil), show, e))
	if r.Body.String() != "sound of 3.mp3" {
		t.Errorf("%q", r.Body)
	}
	check(t, s.Mark(show, e, 42, false, false))
	check(t, s.Close())
	s = must(podcast.Open(filepath.Join(dir, "p.json"), filepath.Join(dir, "files"), lock, server.Client()))
	defer s.Close()
	shows, _ = s.Shows()
	if got := shows[0].Episodes[0]; got.At != 42 || !got.Here {
		t.Errorf("%+v", got)
	}
}

// A PDF made from parts opens again, and holds what was put on it.
func TestPDF(t *testing.T) {
	t.Parallel()
	one := "%PDF-1.4\n1 0 obj\n<</Type/Catalog/Pages 2 0 R/AcroForm<</Fields[5 0 R]/DA(/Helv 0 Tf)>>>>\nendobj\n2 0 obj\n<</Type/Pages/Kids[3 0 R 4 0 R]/Count 2/MediaBox[0 0 200 300]>>\nendobj\n" +
		"3 0 obj\n<</Type/Page/Parent 2 0 R/Annots[5 0 R]/Contents 6 0 R>>\nendobj\n4 0 obj\n<</Type/Page/Parent 2 0 R>>\nendobj\n5 0 obj\n<</Type/Annot/Subtype/Widget/FT/Tx/T(name)/Rect[10 10 100 30]/P 3 0 R>>\nendobj\n6 0 obj\n<</Length 9>>stream\n0 0 m S q\nendstream\nendobj\n"
	// The table of contents at the end is missing on purpose: such files exist.
	d := must(pdf.Open([]byte(one + "trailer\n<</Root 1 0 R>>\n%%EOF")))
	if d.Pages() != 2 || len(d.Fields()) != 1 {
		t.Fatal(d.Pages(), d.Fields())
	}
	check(t, d.Fill(map[string]string{"name": "Ann (& Ben)"}))
	check(t, d.Put([]pdf.Mark{{Page: 0, Kind: "text", X: 0.1, Y: 0.1, Text: "Signed here", Size: 12}, {Page: 1, Kind: "highlight", X: 0.1, Y: 0.1, Width: 0.5, Height: 0.1}}, nil))
	out := must(d.Save())
	back := must(pdf.Open(out))
	if f := back.Fields(); len(f) != 1 || f[0].Value != "Ann (& Ben)" {
		t.Fatalf("%+v", f)
	}
	joined := must(pdf.Open(must(pdf.Build([]pdf.Pick{{Doc: back, Page: 1}, {Doc: back, Page: 0, Turn: 90}, {Doc: back, Page: 1}}))))
	if joined.Pages() != 3 {
		t.Error(joined.Pages())
	}
	for _, bad := range []string{"", "%PDF-1.4", "not a pdf", "%PDF-1.4\n1 0 obj\n<</Type/Catalog/Pages 1 0 R>>\nendobj\ntrailer<</Root 1 0 R>>", strings.Repeat("%PDF-1.4 [[[[<<", 5000)} {
		if d, err := pdf.Open([]byte(bad)); err == nil && d.Pages() > 0 {
			t.Errorf("opened %.30q", bad)
		}
	}
}

func TestAsking(t *testing.T) {
	t.Parallel()
	w := ask.World{
		Things:  []smart.Thing{{ID: "1", Name: "Kitchen light", Kind: "light", Dims: true}, {ID: "2", Name: "Heater", Kind: "plug"}},
		Friends: []ask.Friend{{ID: "ben", Name: "Ben"}},
	}
	if a := ask.Understand("Please turn off the kitchen light", w); len(a.Do) != 1 || a.Do[0].ID != "1" || a.Do[0].On {
		t.Errorf("%+v", a)
	}
	if a := ask.Understand("set kitchen light to 40 percent", w); len(a.Do) != 1 || a.Do[0].Bright != 40 {
		t.Errorf("%+v", a)
	}
	if a := ask.Understand("call Ben", w); a.Call != "ben" {
		t.Errorf("%+v", a)
	}
	if a := ask.Understand("find the furnace receipt", w); !strings.Contains(a.Find, "furnace") {
		t.Errorf("%+v", a)
	}
	if a := ask.Understand("turn on the lawnmower", w); len(a.Do) != 0 {
		t.Errorf("switched something else: %+v", a)
	}
}

func TestReleaseListAndSeed(t *testing.T) {
	t.Parallel()
	_, private := must2(update.NewKey())
	key := must(update.Key(private))
	must(update.Seal(key, update.Release{Version: "1.2.3", Files: []update.File{{For: "x", Name: "x.gz", Size: 1, SHA256: strings.Repeat("a", 64)}}}))
	for _, c := range [][2]string{{"1.2.10", "1.2.9"}, {"2.0.0", "1.9.9"}, {"0.0.1", "0.0.0"}} {
		if !update.Newer(c[0], c[1]) || update.Newer(c[1], c[0]) || update.Newer(c[0], c[0]) {
			t.Error(c)
		}
	}
	file := filepath.Join(t.TempDir(), "ownbook-seed")
	write(t, filepath.Dir(file), "ownbook-seed", "ownbook-seed: empty until a drive is made\n"+strings.Repeat("\x00", 65536-42))
	seed := flash.Seed{Files: map[string][]byte{"computers.json": []byte("{}")}, WiFi: &flash.WiFi{Name: "Home", Password: "secret words"}}
	check(t, seed.Write(file))
	got := must(flash.Take(file))
	if got.WiFi == nil || got.WiFi.Password != "secret words" || string(got.Files["computers.json"]) != "{}" {
		t.Errorf("%+v", got)
	}
	check(t, flash.Used(file))
	if got, err := flash.Take(file); err == nil && (got.WiFi != nil || len(got.Files) > 0) {
		t.Error("the seed is still there after it was used")
	}
	for _, name := range []string{"../evil", "/etc/passwd", `..\evil`} {
		if (flash.Seed{Files: map[string][]byte{name: []byte("x")}}).Unpack(t.TempDir()) == nil {
			t.Errorf("unpacked %q", name)
		}
	}
}

func TestWhatComputersCanDo(t *testing.T) {
	t.Parallel()
	for _, words := range []string{"DXP2800", "F4-424 Pro", "Pi 5", "GTX 1060"} {
		if len(hardware.Find(words)) == 0 {
			t.Errorf("doesn't know %s", words)
		}
	}
	if a, b := hardware.Judge(32, 1, 0), hardware.Judge(64, 16, 4); a.Name == b.Name && a.Use == b.Use {
		t.Error("an old and a new computer are the same")
	}
}

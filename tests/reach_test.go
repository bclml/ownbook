//go:build attacktest

package tests

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/bclml/yourbook/src/backup"
	"github.com/bclml/yourbook/src/books"
	window "github.com/bclml/yourbook/src/browser"
	"github.com/bclml/yourbook/src/convert"
	"github.com/bclml/yourbook/src/dos"
	"github.com/bclml/yourbook/src/guest"
	"github.com/bclml/yourbook/src/maps"
	"github.com/bclml/yourbook/src/webpage"
)

type closer struct{ *bytes.Reader }

func (closer) Close() error { return nil }

func TestGuestLinks(t *testing.T) {
	t.Parallel()
	file := filepath.Join(t.TempDir(), "guests")
	open := func(id string) (io.ReadSeekCloser, error) {
		if id != "party" {
			return nil, errors.New("no")
		}
		return closer{bytes.NewReader([]byte("party <picture>"))}, nil
	}
	s := must(guest.Open(file, "127.0.0.1", testLock, nil, open))
	l := must(s.Make("The <b>party</b>", []guest.File{{ID: "party", Name: "party.jpg", Kind: "image/jpeg"}, {ID: "page", Name: "x.html", Kind: "text/html"}}, 2))
	get := func(address string) (int, string, http.Header) {
		res := must(http.Get(address))
		defer res.Body.Close()
		return res.StatusCode, string(must(io.ReadAll(res.Body))), res.Header
	}
	code, text, _ := get(l.Home)
	if code != 200 || strings.Contains(text, "<b>party") || !strings.Contains(text, "party.jpg") {
		t.Fatal(code, text)
	}
	if code, text, h := get(l.Home + "0"); code != 200 || text != "party <picture>" || h.Get("X-Content-Type-Options") != "nosniff" {
		t.Error(code, text, h)
	}
	for _, more := range []string{"2", "-1", "../", "party", "1"} {
		if code, _, _ := get(l.Home + more); code == 200 && more != "../" {
			t.Errorf("%s opened something", more)
		}
	}
	if code, _, _ := get(strings.TrimSuffix(l.Home, l.ID+"/")); code != http.StatusNotFound {
		t.Error("the links can be listed")
	}
	// It works the same after a restart, and not after it is stopped.
	check(t, s.Close())
	s = must(guest.Open(file, "127.0.0.1", testLock, nil, open))
	defer s.Close()
	if code, _, _ := get(l.Home); code != 200 {
		t.Error("gone after a restart")
	}
	check(t, s.Stop(l.ID))
	if res, err := http.Get(l.Home); err == nil && res.StatusCode == 200 {
		t.Error("still there after stopping")
	}
}

// dosComputer speaks like the program on a DOS computer.
type dosComputer struct {
	t    *testing.T
	conn net.Conn
	code string
}

func (d dosComputer) ask(what byte, body ...[]byte) []byte {
	d.t.Helper()
	p := append([]byte("OB\x01"), what)
	p = append(p, d.code...)
	p = append(p, bytes.Join(body, nil)...)
	in := make([]byte, 2000)
	for range 5 {
		must(d.conn.Write(p))
		d.conn.SetReadDeadline(time.Now().Add(2 * time.Second))
		if n, err := d.conn.Read(in); err == nil && n > 3 {
			return in[3:n]
		}
	}
	return nil
}

func TestDOSComputer(t *testing.T) {
	t.Parallel()
	to := newStore(t, "dos")
	s := must(dos.Open(filepath.Join(t.TempDir(), "dos"), "127.0.0.1", testLock, dos.Keeper{Owner: "Ann", Store: func() (*backup.Store, error) { return to, nil },
		Open: func(string) (io.ReadSeekCloser, error) { return closer{bytes.NewReader([]byte("HELLO DOS"))}, nil }}))
	defer s.Close()
	c := must(s.Add("The 486"))
	var disk bytes.Buffer
	check(t, s.Disk(&disk, c.ID, []byte("MZ")))
	z := must(zip.NewReader(bytes.NewReader(disk.Bytes()), int64(disk.Len())))
	setup := map[string]string{}
	for _, f := range z.File {
		if f.Name == "YOURBOOK.CFG" {
			for _, line := range strings.Split(string(must(io.ReadAll(must(f.Open())))), "\r\n") {
				k, v, _ := strings.Cut(line, "=")
				setup[k] = v
			}
		}
	}
	d := dosComputer{t, must(net.Dial("udp4", net.JoinHostPort(setup["BOX"], setup["PORT"]))), setup["CODE"]}
	if got := d.ask('H'); string(got) != "hAnn" {
		t.Fatalf("%q", got)
	}
	u16, u32 := func(v uint16) []byte { return binary.LittleEndian.AppendUint16(nil, v) }, func(v uint32) []byte { return binary.LittleEndian.AppendUint32(nil, v) }
	send := func(seq uint16, name, text string) byte {
		t.Helper()
		got := d.ask('F', u16(seq), u32(uint32(len(text))), u16(0x6000), u16(0x1e21), []byte{byte(len(name))}, []byte(name))
		if got[3] != 'G' {
			return got[3]
		}
		for at := 0; at < len(text); at += 1024 {
			part := text[at:min(len(text), at+1024)]
			for range 2 { // every packet comes twice
				if got := d.ask('D', u16(seq), u32(uint32(at)), []byte(part)); got[0] != 'd' {
					t.Fatalf("%q", got)
				}
			}
		}
		if got := d.ask('E', u16(seq), u32(crc32.ChecksumIEEE([]byte(text))+1), u32(uint32(len(text)))); got[3] != 'R' {
			t.Errorf("kept a damaged file: %q", got)
		}
		d.ask('F', u16(seq+1), u32(uint32(len(text))), u16(0x6000), u16(0x1e21), []byte{byte(len(name))}, []byte(name))
		for at := 0; at < len(text); at += 1024 {
			d.ask('D', u16(seq+1), u32(uint32(at)), []byte(text[at:min(len(text), at+1024)]))
		}
		return d.ask('E', u16(seq+1), u32(crc32.ChecksumIEEE([]byte(text))), u32(uint32(len(text))))[3]
	}
	long := strings.Repeat("long letter ", 300)
	if send(10, `C:\DOCS\LETTER.TXT`, long) != 'K' || send(20, "C:\\DOCS\\\x82T\x82.TXT", "summer") != 'K' {
		t.Fatal("not kept")
	}
	if got := d.ask('F', u16(40), u32(0), u16(0x6000), u16(0x1e21), []byte{8}, []byte(`C:\EMPTY`)); got[3] != 'G' {
		t.Errorf("%q", got)
	}
	if got := d.ask('E', u16(40), u32(0), u32(0)); got[3] != 'K' {
		t.Errorf("an empty file was not kept: %q", got)
	}
	for i, name := range []string{`C:\..\EVIL`, `\\HOST\X`, `C:\A/B`, `C:\A:B`, ``} {
		if got := send(uint16(100+10*i), name, "x"); got != 'N' {
			t.Errorf("%q: %c", name, got)
		}
	}
	if got := d.ask('B'); got[0] != 'b' {
		t.Fatal("not finished")
	}
	all, _ := must2(to.Heads())
	got := restoreAll(t, to, must(to.Snapshot(all[len(all)-1].ID)))
	if got["C/DOCS/LETTER.TXT"] != long || got["C/DOCS/éTé.TXT"] != "summer" || len(got) != 3 {
		t.Errorf("%d files", len(got))
	}
	if send(30, `C:\DOCS\LETTER.TXT`, long) != 'S' {
		t.Error("sends the same file again")
	}

	check(t, s.Give(c.ID, "item", "My new letter.txt", 9))
	l := d.ask('L')
	if l[1] != 'Y' || string(bytes.TrimRight(l[6:], "\x00")) != "MYNEWLET.TXT" {
		t.Fatalf("%q", l)
	}
	if g := d.ask('G', u32(0)); string(g[5:]) != "HELLO DOS" {
		t.Errorf("%q", g)
	}
	if x := d.ask('X', u32(crc32.ChecksumIEEE([]byte("HELLO DOS"))), u32(9)); x[1] != 'K' || len(s.Computers()[0].Waiting) != 0 {
		t.Errorf("%q", x)
	}
	d.code = "AAAAAAAA"
	must(d.conn.Write(append([]byte("OB\x01H"), d.code...)))
	d.conn.SetReadDeadline(time.Now().Add(time.Second))
	if n, err := d.conn.Read(make([]byte, 99)); err == nil {
		t.Error("answered a wrong code", n)
	}
}

// pmtiles makes a map of a few tiles, as the description of the format says.
func pmtiles(tiles map[uint64]string, order []uint64) []byte {
	var ids, runs, sizes, places, data []byte
	last := uint64(0)
	for _, id := range order {
		ids, runs = binary.AppendUvarint(ids, id-last), binary.AppendUvarint(runs, 1)
		sizes, places = binary.AppendUvarint(sizes, uint64(len(tiles[id]))), binary.AppendUvarint(places, uint64(len(data)+1))
		data, last = append(data, tiles[id]...), id
	}
	list := binary.AppendUvarint(nil, uint64(len(order)))
	list = append(append(append(append(list, ids...), runs...), sizes...), places...)
	b := make([]byte, 127)
	copy(b, "PMTiles\x03")
	for i, v := range []int{127, len(list), 127 + len(list), 2, 127 + len(list) + 2, 0, 127 + len(list) + 2, len(data), len(order), len(order), len(order)} {
		binary.LittleEndian.PutUint64(b[8+8*i:], uint64(v))
	}
	copy(b[96:], []byte{0, 1, 1, 1, 0, 12})
	for i, v := range []float64{-180, -85, 180, 85} {
		binary.LittleEndian.PutUint32(b[102+4*i:], uint32(int32(v*1e7)))
	}
	return append(append(append(b, list...), "{}"...), data...)
}

func TestMapFile(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	// The numbers are examples from the format's own description.
	check(t, os.WriteFile(filepath.Join(dir, "here.pmtiles"), pmtiles(map[uint64]string{0: "world", 1: "north west", 2: "south west", 3: "south east", 4: "north east", 19078479: "deep"}, []uint64{0, 1, 2, 3, 4, 19078479}), 0o600))
	check(t, os.WriteFile(filepath.Join(dir, "bad.pmtiles"), []byte("PMTiles\x03 nothing else"), 0o600))
	s := maps.Open(dir)
	defer s.Drop("here")
	if l, _ := s.List(); len(l) != 1 || l[0].Detail != 12 {
		t.Fatalf("%+v", l)
	}
	for _, c := range []struct {
		z, x, y uint32
		want    string
	}{{0, 0, 0, "world"}, {1, 0, 0, "north west"}, {1, 0, 1, "south west"}, {1, 1, 1, "south east"}, {1, 1, 0, "north east"}, {12, 3423, 1763, "deep"}} {
		if got, err := s.Tile(c.z, c.x, c.y); err != nil || string(got) != c.want {
			t.Errorf("%+v: %q %v", c, got, err)
		}
	}
	if got, err := s.Tile(5, 99, 99); err == nil && len(got) > 0 {
		t.Error("a tile that can't exist")
	}
}

// zimBook packs pages the way Kiwix does, without squeezing them.
func zimBook(pages [][3]string) []byte { // space and address, title, content
	le := binary.LittleEndian
	kinds := []byte("text/html\x00\x00")
	head := make([]byte, 80)
	var entries [][]byte
	var table, content []byte
	at := uint32(4 * (len(pages) + 1))
	for i, p := range pages {
		e := make([]byte, 16)
		e[3] = p[0][0]
		le.PutUint32(e[12:], uint32(i))
		entries = append(entries, append(append(append(append(e, p[0][1:]...), 0), p[1]...), 0))
		table = le.AppendUint32(table, at)
		content, at = append(content, p[2]...), at+uint32(len(p[2]))
	}
	table = le.AppendUint32(table, at)
	cluster := append(append([]byte{1}, table...), content...)
	n := uint64(len(pages))
	urls := uint64(80 + len(kinds))
	titles := urls + 8*n
	parts := titles + 4*n
	place := parts + 8
	var urlList, titleList, body []byte
	for i, e := range entries {
		urlList, titleList = le.AppendUint64(urlList, place+uint64(len(body))), le.AppendUint32(titleList, uint32(i))
		body = append(body, e...)
	}
	le.PutUint32(head, 72173914)
	le.PutUint16(head[4:], 6)
	le.PutUint16(head[6:], 1)
	le.PutUint32(head[24:], uint32(n))
	le.PutUint32(head[28:], 1)
	for i, v := range []uint64{urls, titles, parts, 80} {
		le.PutUint64(head[32+8*i:], v)
	}
	out := append(append(append(append(head, kinds...), urlList...), titleList...), le.AppendUint64(nil, place+uint64(len(body)))...)
	return append(append(out, body...), cluster...)
}

func TestBook(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	file := filepath.Join(dir, "aid.zim")
	check(t, os.WriteFile(file, zimBook([][3]string{{"CBurns", "Burns", "<p>Cool water</p>"}, {"CCuts", "Cuts and wounds", "<p>Press</p>"}, {"MTitle", "Title", "First aid"}}), 0o600))
	s := books.Open(filepath.Join(dir, "shelf"))
	check(t, s.Add(file))
	l := s.List()
	if len(l) != 1 || l[0].Title != "First aid" {
		t.Fatalf("%+v", l)
	}
	kind, in, err := s.Page(l[0].ID, "Burns")
	check(t, err)
	if text := string(must(io.ReadAll(in))); text != "<p>Cool water</p>" || kind != "text/html" {
		t.Errorf("%s %q", kind, text)
	}
	if got := s.Find("cuts"); len(got) != 1 || got[0].Title != "Cuts and wounds" {
		t.Errorf("%+v", got)
	}
	data := must(os.ReadFile(file))
	for i := 0; i < len(data); i += 3 { // damaged books must not stop the box
		bad := bytes.Clone(data)
		bad[i] ^= 0xff
		p := filepath.Join(dir, "bad.zim")
		check(t, os.WriteFile(p, bad, 0o600))
		b := books.Open(filepath.Join(dir, "other"))
		if b.Add(p) == nil {
			for _, k := range b.List() {
				b.Find("c")
				b.Page(k.ID, "Cuts")
			}
			for _, k := range b.List() {
				b.Remove(k.ID)
			}
		}
	}
	check(t, s.Remove(l[0].ID))
}

func TestCopyOfAPage(t *testing.T) {
	t.Parallel()
	p := must(webpage.Build([]byte(`<html><head><title>Hi</title><meta http-equiv="refresh" content="0;url=https://evil"><base href="https://evil/"><script>steal()</script><style>p{background:url(/bg.png)}</style></head><body onload="steal()"><p onclick=steal()>Words here</p><a href="javascript:steal()">x</a><a href="/next">next</a><img src="/a.png"><iframe src="https://evil"></iframe><form action="https://evil"><input></form><svg><script>steal()</script></svg></body></html>`), "https://example.com/page", func(a string) (webpage.Part, bool) { return webpage.Part{}, false }))
	text := string(p.HTML)
	for _, bad := range []string{"steal", "<script", "<iframe", "onload", "onclick", "javascript:", "http-equiv=\"refresh", `src="https://`, `action="https://evil`} {
		if strings.Contains(strings.ToLower(text), bad) {
			t.Errorf("%s is still in:\n%s", bad, text)
		}
	}
	if p.Title != "Hi" || !strings.Contains(p.Text, "Words here") || !strings.Contains(text, "https://example.com/next") {
		t.Errorf("%+v", p)
	}
}

func TestChangeVideo(t *testing.T) {
	t.Parallel()
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("no ffmpeg here")
	}
	file := filepath.Join(t.TempDir(), "a.avi")
	if out, err := exec.Command("ffmpeg", "-v", "error", "-f", "lavfi", "-i", "testsrc=size=320x240:rate=10:duration=2", "-f", "lavfi", "-i", "sine=duration=2", "-c:v", "mpeg4", file).CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	f, done, err := convert.Change(ctx, func() (io.ReadSeekCloser, error) { return os.Open(file) }, "mp4")
	check(t, err)
	defer done()
	b := make([]byte, 12)
	must(io.ReadFull(f, b))
	if string(b[4:8]) != "ftyp" {
		t.Errorf("%q", b)
	}
}

func TestAddressBar(t *testing.T) {
	t.Parallel()
	const search = "https://duckduckgo.com/?q="
	for typed, want := range map[string]string{
		"":                            "",
		" example.com/a?b=c ":         "https://example.com/a?b=c",
		"http://example.com":          "http://example.com",
		"HTTPS://Example.com":         "HTTPS://Example.com",
		"example.com:8080":            "https://example.com:8080",
		"localhost:3000":              "http://localhost:3000",
		"192.168.1.20":                "http://192.168.1.20",
		"nas.local":                   "http://nas.local",
		"cats":                        search + "cats",
		"what is 3.5":                 search + "what+is+3.5",
		"3.5":                         search + "3.5",
		"javascript:alert(1)":         search + "javascript%3Aalert%281%29",
		"file:///C:/secret.txt":       search + "file%3A%2F%2F%2FC%3A%2Fsecret.txt",
		"someone@example.com":         search + "someone%40example.com",
		"https://":                    search + "https%3A%2F%2F",
		"example.com and other sites": search + "example.com+and+other+sites",
	} {
		if got := window.Address(typed); got != want {
			t.Errorf("%q: %q, not %q", typed, got, want)
		}
	}
}

// YourBook's own browser window remembers what was read there.
func TestOwnWindow(t *testing.T) {
	t.Parallel()
	if !window.Found() {
		t.Skip("no browser here")
	}
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		if r.URL.Path == "/secret" {
			w.Header().Set("Cache-Control", "no-store")
		}
		io.WriteString(w, "<title>Page "+r.URL.Path+"</title><p>"+strings.Repeat("Some words to read. ", 30))
	}))
	defer site.Close()
	type visit struct{ address, title, text string }
	seen, copies := make(chan visit, 20), make(chan []byte, 20)
	window.Hide()
	w := must(window.Open(filepath.Join(t.TempDir(), "profile"), "about:blank", window.Sink{
		Seen: func(_ context.Context, address, title, text string) (string, bool, error) {
			seen <- visit{address, title, text}
			return "id", true, nil
		},
		Copy: func(_ context.Context, _, _ string, data []byte) error { copies <- data; return nil },
	}))
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		w.Close(ctx)
		for range 50 {
			if !w.Running() {
				break
			}
			time.Sleep(100 * time.Millisecond)
		}
		time.Sleep(time.Second) // for its last files
	})
	if runtime.GOOS == "windows" && !w.Own() && os.Getenv("CI") == "" {
		t.Error("another browser opened the window")
	}
	check(t, w.Go(t.Context(), site.URL+"/secret"))
	check(t, w.Go(t.Context(), site.URL+"/story"))
	select {
	case v := <-seen:
		if v.title != "Page /story" || !strings.Contains(v.text, "Some words") {
			t.Errorf("%+v", v)
		}
	case <-time.After(60 * time.Second):
		t.Fatal("never noticed the page")
	}
	select {
	case data := <-copies:
		if p, err := webpage.Snapshot(data, site.URL+"/story"); err != nil || !strings.Contains(p.Text, "Some words") {
			t.Error(err, p.Text)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("no copy came")
	}
}

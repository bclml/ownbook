package tests

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/binary"
	"image"
	"image/color"
	"image/jpeg"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bclml/yourbook/src/archive"
	"github.com/bclml/yourbook/src/backup"
	"github.com/bclml/yourbook/src/library"
	"github.com/bclml/yourbook/src/media"
)

func zipOf(t *testing.T, path string, files map[string]string) string {
	t.Helper()
	f, err := os.Create(path)
	ok(t, err)
	z := zip.NewWriter(f)
	for name, text := range files {
		w, err := z.Create(name)
		ok(t, err)
		_, err = w.Write([]byte(text))
		ok(t, err)
	}
	ok(t, z.Close())
	ok(t, f.Close())
	return path
}

// photoWith makes a real JPEG with a camera's date and the way it was held.
func photoWith(taken string, turn uint16, w, h int) string {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			c := color.RGBA{255, 0, 0, 255} // left half red, right half blue
			if x >= w/2 {
				c = color.RGBA{0, 0, 255, 255}
			}
			img.Set(x, y, c)
		}
	}
	var plain bytes.Buffer
	if err := jpeg.Encode(&plain, img, nil); err != nil {
		panic(err)
	}
	le := binary.LittleEndian
	var x bytes.Buffer
	put := func(v ...any) {
		for _, each := range v {
			binary.Write(&x, le, each)
		}
	}
	x.WriteString("II*\x00")
	put(uint32(8), uint16(2))
	put(uint16(0x0112), uint16(3), uint32(1), turn, uint16(0))
	put(uint16(0x8769), uint16(4), uint32(1), uint32(38), uint32(0))
	put(uint16(1), uint16(0x9003), uint16(2), uint32(20), uint32(56), uint32(0))
	x.WriteString(taken + "\x00")
	note := "Exif\x00\x00" + x.String()
	var out bytes.Buffer
	out.Write(plain.Bytes()[:2])
	out.Write([]byte{0xff, 0xe1})
	binary.Write(&out, binary.BigEndian, uint16(len(note)+2))
	out.WriteString(note)
	out.Write(plain.Bytes()[2:])
	return out.String()
}

func read(t *testing.T, s *backup.Store, paths ...string) (backup.Snapshot, archive.Report) {
	t.Helper()
	snap, report, err := archive.Read(bg, paths, s)
	ok(t, err)
	snap, err = s.Save(snap)
	ok(t, err)
	return snap, report
}

func itemNamed(t *testing.T, l *library.Library, name string) *library.Item {
	t.Helper()
	for _, i := range l.Find(library.Query{Limit: 300}).Items {
		if i.Name == name {
			return i
		}
	}
	t.Fatalf("%s is not in the library", name)
	return nil
}

func TestGoogleArchive(t *testing.T) {
	t.Parallel()
	dir, s := t.TempDir(), newStore(t, "k")
	note := func(title, seconds, more string) string {
		return `{"title":"` + title + `","photoTakenTime":{"timestamp":"` + seconds + `"}` + more + `}`
	}
	long := "a-very-long-name-for-a-photo-that-google-will-cut-short"
	one := zipOf(t, filepath.Join(dir, "takeout-20261231T000000Z-001.zip"), map[string]string{
		"Takeout/Google Photos/Photos from 2019/beach.jpg":                           "beach",
		"Takeout/Google Photos/Photos from 2019/beach-edited.jpg":                    "beach, brighter",
		"Takeout/Google Photos/Photos from 2019/beach(1).jpg":                        "another beach",
		"Takeout/Google Photos/Photos from 2019/" + long + ".jpg":                    "long",
		"Takeout/Google Photos/Photos from 2019/" + long[:46] + ".json":              note(long+".jpg", "1262304000", ""),
		"Takeout/Google Photos/Photos from 2019/beach.jpg.supplemental-meta(1).json": note("beach.jpg", "1564000000", ""),
		"Takeout/Drive/taxes.pdf":                                                    "numbers",
		"Takeout/archive_browser.html":                                               "<script>alert(1)</script>",
	})
	// The note for a photo is often in a different part than the photo.
	two := zipOf(t, filepath.Join(dir, "takeout-20261231T000000Z-002.zip"), map[string]string{
		"Takeout/Google Photos/Photos from 2019/beach.jpg.supplemental-metadata.json": note("beach.jpg", "1563000000", `,"description":"First swim","geoData":{"latitude":49.5,"longitude":-123.1}`),
		"Takeout/Google Photos/Summer/metadata.json":                                  `{"title":"Summer 2019"}`,
		"Takeout/Google Photos/Summer/beach.jpg":                                      "beach",
		"Takeout/archive_browser.html":                                                "<p>part two</p>",
	})
	snap, report := read(t, s, one, two)
	if report.Site != "Google" || report.Files != 6 || report.New != 5 || len(report.Problems) != 0 {
		t.Fatalf("%+v", report)
	}
	if len(snap.Files) != 12 {
		t.Fatalf("%d files kept, want all 12", len(snap.Files))
	}
	l := library.Build([]backup.Snapshot{snap}, nil, nil)
	if got := l.Find(library.Query{Limit: 300}); got.Total != 5 || !slices.Equal(got.Albums, []string{"Summer 2019"}) {
		t.Fatalf("%+v", got)
	}
	beach := l.Find(library.Query{Words: "swim", From: "Google", Album: "Summer 2019", Limit: 1}).Items[0]
	if beach.Description != "First swim" || beach.Latitude != 49.5 || beach.Date.Unix() != 1563000000 || len(beach.Albums) != 1 {
		t.Fatalf("%+v", beach)
	}
	for _, i := range l.Find(library.Query{Limit: 300}).Items {
		want := map[string]int64{"another beach": 1564000000, "beach, brighter": 1563000000, "long": 1262304000}
		if f := i.File(); want[content(t, s, f)] != 0 && i.Date.Unix() != want[content(t, s, f)] {
			t.Errorf("%s has the date %v", f.Path, i.Date)
		}
	}
	if got := l.Find(library.Query{Words: "swim 2019-07", Limit: 9}); got.Total != 2 { // with its edited copy
		t.Fatal("search found", got.Total)
	}
	// Bringing it in again adds nothing.
	if _, again := read(t, s, one, two); again.New != 0 {
		t.Fatalf("%+v", again)
	}
}

func content(t *testing.T, s *backup.Store, f backup.File) string {
	t.Helper()
	var b bytes.Buffer
	_, err := b.ReadFrom(s.Open(f))
	ok(t, err)
	return b.String()
}

func TestFacebookInstagramAndXArchives(t *testing.T) {
	t.Parallel()
	dir, s := t.TempDir(), newStore(t, "k")
	fb := zipOf(t, filepath.Join(dir, "facebook-me.zip"), map[string]string{
		"your_facebook_activity/posts/media/Trip_1/1.jpg": "one",
		"your_facebook_activity/posts/album/0.json":       `{"name":"Trip","photos":[{"uri":"posts/media/Trip_1/1.jpg","creation_timestamp":1500000000,"description":"Caf\u00c3\u00a9 \u00f0\u009f\u0098\u0080"}]}`,
	})
	snap, r := read(t, s, fb)
	l := library.Build([]backup.Snapshot{snap}, nil, nil)
	i := itemNamed(t, l, "1.jpg")
	if r.Site != "Facebook" || i.Description != "Café 😀" || i.Date.Unix() != 1500000000 || !slices.Equal(i.Albums, []string{"Trip"}) {
		t.Fatalf("%+v %+v", r, i)
	}
	ig := zipOf(t, filepath.Join(dir, "instagram-me.zip"), map[string]string{
		"media/posts/201801/2.jpg":                   "two",
		"your_instagram_activity/media/posts_1.json": `[{"media":[{"uri":"media/posts/201801/2.jpg","creation_timestamp":1515000000,"title":"Snow"}]}]`,
	})
	snap, r = read(t, s, ig)
	if i = itemNamed(t, library.Build([]backup.Snapshot{snap}, nil, nil), "2.jpg"); r.Site != "Instagram" || i.Description != "Snow" || i.Date.Unix() != 1515000000 {
		t.Fatalf("%+v %+v", r, i)
	}
	x := zipOf(t, filepath.Join(dir, "twitter-me.zip"), map[string]string{"data/tweets.js": "x", "data/tweets_media/1212092628029698048-a.jpg": "three"})
	snap, r = read(t, s, x)
	if i = itemNamed(t, library.Build([]backup.Snapshot{snap}, nil, nil), "1212092628029698048-a.jpg"); r.Site != "X" || i.Date.Format("2006-01") != "2019-12" {
		t.Fatalf("%+v %+v", r, i)
	}
}

// Zips come from the internet, so their names and contents can't be trusted.
func TestRedditArchive(t *testing.T) {
	t.Parallel()
	s := newStore(t, "k")
	zip := zipOf(t, filepath.Join(t.TempDir(), "export_someone_20261231.zip"), map[string]string{
		"posts.csv": "id,title,body\n1,My garden,Tomatoes\n", "saved_posts.csv": "id,permalink\n2,https://www.reddit.com/r/x/2\n",
	})
	snap, report := read(t, s, zip)
	if report.Site != "Reddit" || snap.Import != "Reddit" || report.Files != 2 {
		t.Fatalf("%+v", report)
	}
}

func TestHostileArchive(t *testing.T) {
	t.Parallel()
	dir, s := t.TempDir(), newStore(t, "k")
	deep := strings.Repeat("[", 5000) + strings.Repeat("]", 5000)
	snap, r := read(t, s, zipOf(t, filepath.Join(dir, "x.zip"), map[string]string{
		"../../escape.txt": "a", "/abs.txt": "b", `..\windows.txt`: "c", "ok/a:b?.txt": "d", "deep.json": deep,
	}))
	for _, f := range snap.Files {
		if strings.Contains(f.Path, "..") || strings.HasPrefix(f.Path, "/") || strings.ContainsAny(f.Path, `:?\`) {
			t.Errorf("kept the name %q", f.Path)
		}
	}
	if len(r.Problems) == 0 {
		t.Fatalf("%+v", r)
	}
	into := filepath.Join(dir, "in", "side")
	_, _, err := s.Restore(bg, snap, "", into)
	ok(t, err)
	for _, name := range []string{"escape.txt", "windows.txt"} {
		if _, err := os.Stat(filepath.Join(dir, name)); err == nil {
			t.Error("escaped:", name)
		}
	}
	broken := filepath.Join(dir, "takeout-half.zip")
	ok(t, os.WriteFile(broken, []byte("PK\x03\x04 half a download"), 0o600))
	if _, _, err := archive.Read(context.Background(), []string{broken}, s); err == nil {
		t.Error("accepted half a download")
	}
}

func TestPhotoDatesAndPreviews(t *testing.T) {
	t.Parallel()
	photo := photoWith("2018:07:04 12:30:00", 6, 800, 400)
	if got := media.Taken("a.JPG", []byte(photo)); got.Local().Format("2006-01-02 15:04") != "2018-07-04 12:30" {
		t.Fatal(got)
	}
	movie := "....mvhd\x00\x00\x00\x00" + string(binary.BigEndian.AppendUint32(nil, uint32(1_500_000_000+2082844800))) + "\x00\x00\x00\x00\x00\x00\x00\x00"
	if got := media.Taken("a.mp4", []byte(movie)); got.Unix() != 1_500_000_000 {
		t.Fatal(got)
	}
	small, err := media.Small(strings.NewReader(photo))
	ok(t, err)
	img, err := jpeg.Decode(bytes.NewReader(small))
	ok(t, err)
	// Held sideways: what was left is now on top.
	if b := img.Bounds(); b.Dx() != 180 || b.Dy() != 360 {
		t.Fatal(b)
	}
	r, _, b, _ := img.At(90, 40).RGBA()
	if r < 0xc000 || b > 0x4000 {
		t.Error("the top should be red")
	}
	// Damaged files must never crash the box.
	for n := range len(photo) / 7 {
		cut := []byte(photo)[:n*7]
		media.Taken("a.jpg", cut)
		if n%50 == 0 {
			media.Small(bytes.NewReader(cut))
		}
		bent := []byte(photo)[:200]
		bent[n%200] ^= 0xff
		media.Taken("a.jpg", bent)
	}
	for _, name := range []string{"a.html", "a.svg", "a.pdf", "a.exe", "a"} {
		if media.ShownAs(name) != "" {
			t.Error(name, "would be shown inside the page")
		}
	}
	if media.Taken("a.jpg", []byte(photoWith("1970:01:01 00:00:00", 1, 8, 8))) != (time.Time{}) {
		t.Error("believed a clock that was never set")
	}
}

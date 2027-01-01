//go:build attacktest

package tests

import (
	"bytes"
	"context"
	"encoding/binary"
	"image/jpeg"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bclml/yourbook/src/box"
	"github.com/bclml/yourbook/src/library"
	"github.com/bclml/yourbook/src/media"
	"github.com/bclml/yourbook/src/share"
)

func atom(name string, parts ...string) string {
	body := strings.Join(parts, "")
	return string(binary.BigEndian.AppendUint32(nil, uint32(len(body)+8))) + name + body
}

func track(kind, format string) string {
	zero := strings.Repeat("\x00", 8)
	return atom("trak", atom("tkhd", zero), atom("mdia", atom("hdlr", zero, kind, zero),
		atom("minf", atom("stbl", atom("stsd", zero, "\x00\x00\x00\x10", format, zero)))), atom("udta", "track note +49.1"))
}

const place = "+49.2827-123.1207/"

// movieWith is laid out like a phone's video, with the place in several notes.
func movieWith(extra ...string) string {
	return atom("ftyp", "isom") + atom("uuid", "XMP "+place) + atom("mdat", strings.Repeat("frames", 2000)) +
		atom("moov", append([]string{atom("mvhd", strings.Repeat("\x00", 100)), track("vide", "avc1"), track("soun", "mp4a"),
			atom("udta", atom("\xa9xyz", place)), atom("meta", "com.apple.quicktime.location.ISO6709"+place)}, extra...)...)
}

func TestSharedVideosLeaveOutThePlace(t *testing.T) {
	t.Parallel()
	original := movieWith(track("meta", "mett"))
	r := must(media.MovieForFriends(strings.NewReader(original), int64(len(original))))
	clean := must(io.ReadAll(r))
	if len(clean) != len(original) || bytes.Contains(clean, []byte("49.")) || bytes.Contains(clean, []byte("mett")) {
		t.Fatalf("%q", clean)
	}
	if !bytes.Contains(clean, []byte("avc1")) || !bytes.Contains(clean, []byte("framesframes")) || bytes.Count(clean, []byte("trak")) != 2 {
		t.Fatal("removed part of the video itself")
	}
	// Any part, asked for on its own, is just as clean.
	for at := 0; at < len(original); at += 97 {
		must(r.Seek(int64(at), io.SeekStart))
		part := make([]byte, 50)
		n, _ := r.Read(part)
		if !bytes.Equal(part[:n], clean[at:at+n]) {
			t.Fatal("differs at", at)
		}
	}
	for name, video := range map[string]string{
		"an action camera's position track": movieWith(track("meta", "gpmd")), "not a video": "hello, this is text",
		"cut short": original[:len(original)-9], "empty": "",
		"endless":    strings.Repeat(atom("moov"), 3) + "\x00\x00\x00\x01moov\xff\xff\xff\xff\xff\xff\xff\xff",
		"no picture": atom("ftyp") + atom("moov"),
	} {
		if _, err := media.MovieForFriends(strings.NewReader(video), int64(len(video))); err == nil {
			t.Error("accepted", name)
		}
	}
}

// Friends can look at photos and videos, and that is all.
func TestPostedMediaIsReadOnly(t *testing.T) {
	t.Parallel()
	alice, _ := newBox(t, "alice")
	defer alice.Close()
	bob, bobHome := newBox(t, "bob")
	defer bob.Close()
	dir := t.TempDir()
	photo := photoWith("2018:07:04 12:30:00", 1, 2400, 1200)
	write(t, dir, "in/party.jpg", photo)
	write(t, dir, "in/party.mp4", movieWith())
	write(t, dir, "in/secret.jpg", photoWith("2019:07:04 12:30:00", 1, 50, 50))
	check(t, alice.SetPlan(box.BackupPlan{Store: filepath.Join(dir, "store"), Folders: []string{filepath.Join(dir, "in")}}))
	check(t, alice.BackUp(t.Context()))
	ids := map[string]string{}
	for _, i := range must(alice.Library()).Find(library.Query{Limit: 9}).Items {
		ids[i.Name] = i.ID
	}
	swapCodes(t, alice, bob)
	post := must(alice.Publish("", []string{ids["party.jpg"], ids["party.mp4"]}))
	until(t, "the post", func() bool { bob.Wake(); return len(bob.Talk().Feed()) == 1 })
	got := bob.Talk().Feed()[0]
	if len(got.Media) != 2 || len(got.Items) != 0 {
		t.Fatalf("%+v", got)
	}
	look := func(n int, part string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", "/", nil).WithContext(context.Background())
		if part != "" {
			r.Header.Set("Range", part)
		}
		w := httptest.NewRecorder()
		if err := bob.Talk().ServeMedia(w, r, boxID(alice), post.ID, n); err != nil {
			w.Code = http.StatusNotFound
		}
		return w
	}
	until(t, "the photo", func() bool { return look(0, "").Code == http.StatusOK })
	seen := look(0, "").Body.Bytes()
	picture := must(jpeg.Decode(bytes.NewReader(seen)))
	if picture.Bounds().Dx() != 1600 || bytes.Contains(seen, []byte("Exif")) || bytes.Contains(seen, []byte("2018:07")) {
		t.Error("the friend got the original, or the camera's notes:", picture.Bounds())
	}
	if v := look(1, "bytes=100-199"); v.Code != http.StatusPartialContent || v.Body.Len() != 100 || v.Header().Get("Content-Type") != "video/mp4" {
		t.Error("part of the video:", v.Code, v.Body.Len(), v.Header())
	}
	if bytes.Contains(look(1, "").Body.Bytes(), []byte("49.")) {
		t.Error("the friend can see where the video was made")
	}
	if look(2, "").Code == http.StatusOK || look(-1, "").Code == http.StatusOK {
		t.Error("something that was never posted can be seen")
	}
	// Bob can't post Alice's pictures, and his box kept none of them.
	if _, err := bob.Publish("look at this", []string{ids["party.jpg"]}); err == nil {
		t.Error("a friend could share it again")
	}
	check(t, filepath.WalkDir(filepath.Dir(bobHome.Path("x")), func(path string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			if data, _ := os.ReadFile(path); bytes.Contains(data, seen[len(seen)/2:len(seen)/2+64]) {
				t.Error("a copy stayed in", path)
			}
		}
		return err
	}))
	// Turning off photos for Bob works at once, and so does taking it back.
	friend := must(alice.Friends())[0]
	check(t, alice.SetSwitches(friend.ID, share.Switches{share.Feed: true}))
	if look(0, "").Code == http.StatusOK {
		t.Error("still visible after photos were switched off")
	}
	check(t, alice.SetSwitches(friend.ID, share.Switches{share.Feed: true, share.Photos: true}))
	until(t, "photos back on", func() bool { return look(0, "").Code == http.StatusOK })
	check(t, alice.Talk().Retract(post.ID))
	if look(0, "").Code == http.StatusOK {
		t.Error("still visible after it was taken back")
	}
	until(t, "the post to go", func() bool { bob.Wake(); return len(bob.Talk().Feed()) == 0 })
	if bob.Talk().Retract(post.ID) == nil || len(alice.Talk().Feed()) != 0 {
		t.Error("taking back went wrong")
	}
}

//go:build attacktest

package tests

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image"
	"image/png"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/bclml/yourbook/src/visitors"
)

func aPicture(t *testing.T) []byte {
	t.Helper()
	var out bytes.Buffer
	check(t, png.Encode(&out, image.NewRGBA(image.Rect(0, 0, 40, 30))))
	return out.Bytes()
}

// get reads a page the way a guest's browser does.
func get(t *testing.T, address, host string) (int, string) {
	t.Helper()
	r := must(http.NewRequest("GET", address, nil))
	if host != "" {
		r.Host = host
	}
	res := must(http.DefaultClient.Do(r))
	defer res.Body.Close()
	return res.StatusCode, string(must(io.ReadAll(res.Body)))
}

func leave(t *testing.T, address, origin string, files map[string][]byte) (int, string) {
	t.Helper()
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	for name, data := range files {
		must(must(form.CreateFormFile("files", name)).Write(data))
	}
	check(t, form.Close())
	r := must(http.NewRequest("POST", address+"leave", &body))
	r.Header.Set("Content-Type", form.FormDataContentType())
	if origin != "" {
		r.Header.Set("Origin", origin)
	}
	res := must(http.DefaultClient.Do(r))
	defer res.Body.Close()
	return res.StatusCode, string(must(io.ReadAll(res.Body)))
}

// Guests at home use what Ana chose, without an account, and nothing else.
func TestGuestsAtHome(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	c := startComputer(t, filepath.Join(dir, "box"), freePort(t))
	check(t, c.do("setup", map[string]string{"name": "Ana", "store": filepath.Join(dir, "a"), "password": "ana's password"}, nil))
	add := func(name string, data []byte) {
		r := must(http.NewRequest("POST", c.base+"/api/library/add?name="+name, bytes.NewReader(data)))
		res := must(c.http.Do(r))
		defer res.Body.Close()
		if res.StatusCode != http.StatusOK {
			t.Fatal(name, string(must(io.ReadAll(res.Body))))
		}
	}
	add("beach.png", aPicture(t))
	add("secret.txt", []byte("the code of the safe"))
	add("song.mp3", []byte("ID3 not really music"))

	type choice struct {
		On  bool         `json:"on"`
		Can visitors.Can `json:"can"`
	}
	var state struct {
		visitors.State
	}
	check(t, c.do("visitors", struct{}{}, &state))
	if state.On || state.Address != "" {
		t.Fatal("open before Ana allowed it")
	}
	if c.do("visitors-set", choice{On: true}, nil) == nil {
		t.Error("open for nothing")
	}
	check(t, c.do("visitors-set", choice{true, visitors.Can{Albums: []string{"Added by hand"}}}, nil))
	check(t, c.do("visitors", struct{}{}, &state))
	home := state.Address
	if _, text := get(t, home, ""); !strings.Contains(text, `album?name=Added`) || strings.Contains(text, "Leave your photos") || strings.Contains(text, "/music") {
		t.Fatal(text)
	}
	_, album := get(t, home+"album?name=Added+by+hand", "")
	photo := regexp.MustCompile(`/small\?id=([^"]+)`).FindStringSubmatch(album)
	if photo == nil || !strings.Contains(album, "beach.png") || strings.Contains(album, "secret") {
		t.Fatal(album)
	}
	for _, path := range []string{"small?id=", "file?id="} {
		if code, _ := get(t, home+path+photo[1], ""); code != http.StatusOK {
			t.Error(path, code)
		}
	}
	// What isn't for guests stays shut, also for someone who knows its name.
	var found struct{ Items []struct{ ID, Name string } }
	res := must(c.http.Get(c.base + "/api/library?kind=other&limit=9"))
	check(t, json.NewDecoder(res.Body).Decode(&found))
	res.Body.Close()
	res = must(c.http.Get(c.base + "/api/library?kind=document&limit=9"))
	var documents struct{ Items []struct{ ID, Name string } }
	check(t, json.NewDecoder(res.Body).Decode(&documents))
	res.Body.Close()
	secrets := append(found.Items, documents.Items...)
	if len(secrets) == 0 {
		t.Fatal("the document isn't in the library")
	}
	for _, i := range secrets {
		if code, text := get(t, home+"file?id="+url.QueryEscape(i.ID), ""); code == http.StatusOK {
			t.Error("a guest read", i.Name, text)
		}
	}
	for _, path := range []string{"music", "album?name=Other", "api/page", "file?id=../box", "leave", "switch"} {
		if code, _ := get(t, home+path, ""); code == http.StatusOK {
			t.Error("open:", path)
		}
	}
	if code, _ := get(t, home, "evil.example:80"); code != http.StatusForbidden {
		t.Error("a website can point its name here")
	}
	if code, _ := leave(t, home, "", map[string][]byte{"a.png": aPicture(t)}); code == http.StatusOK {
		t.Error("left a photo without permission")
	}

	check(t, c.do("visitors-set", choice{true, visitors.Can{Music: true, Leave: true}}, nil))
	if code, _ := get(t, home+"file?id="+photo[1], ""); code == http.StatusOK {
		t.Error("the album is still open")
	}
	if _, text := get(t, home+"music", ""); !strings.Contains(text, "song.mp3") {
		t.Error(text)
	}
	if code, text := leave(t, home, "", map[string][]byte{"party.png": append(aPicture(t), 1)}); code != http.StatusOK || !strings.Contains(text, "Thank you") {
		t.Error(code, text)
	}
	if code, _ := leave(t, home, "", map[string][]byte{"virus.exe": []byte("MZ")}); code == http.StatusOK {
		t.Error("left a program")
	}
	if code, _ := leave(t, home, "http://evil.example", map[string][]byte{"x.png": aPicture(t)}); code == http.StatusOK {
		t.Error("another website used a guest's browser")
	}
	res = must(c.http.Get(c.base + "/api/library?from=From+guests&limit=9"))
	check(t, json.NewDecoder(res.Body).Decode(&found))
	res.Body.Close()
	if len(found.Items) != 1 || found.Items[0].Name != "party.png" {
		t.Errorf("%+v", found)
	}
	check(t, c.do("visitors-set", choice{}, nil))
	if conn, err := net.Dial("tcp", strings.Trim(strings.TrimPrefix(home, "http://"), "/")); err == nil {
		conn.Close()
		t.Error("still open")
	}
}

// The first browser that shows a video gives the box a picture of it.
func TestPictureForAVideo(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	c := startComputer(t, filepath.Join(dir, "box"), freePort(t))
	check(t, c.do("setup", map[string]string{"name": "Ana", "store": filepath.Join(dir, "a"), "password": "ana's password"}, nil))
	send := func(path string, data []byte) (int, string) {
		res := must(c.http.Post(c.base+"/api/library/"+path, "", bytes.NewReader(data)))
		defer res.Body.Close()
		var out struct{ ID string }
		_ = json.NewDecoder(res.Body).Decode(&out)
		return res.StatusCode, out.ID
	}
	small := func(id string) int {
		res := must(c.http.Get(c.base + "/api/library/small?id=" + id))
		res.Body.Close()
		return res.StatusCode
	}
	_, film := send("add?name=film.mp4", []byte("not really a film"))
	_, note := send("add?name=note.txt", []byte("words"))
	if small(film) == http.StatusOK {
		t.Error("a picture from nowhere")
	}
	for id, data := range map[string][]byte{film: []byte("<script>"), note: aPicture(t), "nothing": aPicture(t)} {
		if code, _ := send("picture?id="+id, data); code == http.StatusOK {
			t.Error("kept for", id)
		}
	}
	if code, _ := send("picture?id="+film, aPicture(t)); code != http.StatusOK || small(film) != http.StatusOK {
		t.Error("the picture wasn't kept", code)
	}
}

type pretendHome struct{ switched map[string]bool }

func (pretendHome) Ready() bool { return false }
func (pretendHome) Album(string, int, int) ([]visitors.File, int, error) {
	return nil, 0, errors.New("asleep")
}
func (pretendHome) Music(string, int, int) ([]visitors.File, int, error) {
	return nil, 0, errors.New("asleep")
}
func (pretendHome) Open(string, visitors.Can) (visitors.File, io.ReadSeekCloser, error) {
	return visitors.File{}, nil, errors.New("asleep")
}
func (pretendHome) Small(string, visitors.Can) ([]byte, error)    { return nil, errors.New("asleep") }
func (pretendHome) Keep(context.Context, string, io.Reader) error { return errors.New("asleep") }
func (pretendHome) Things() []visitors.Thing {
	return []visitors.Thing{{ID: "lamp", Name: "Lamp <b>"}, {ID: "heater", Name: "Heater"}}
}
func (p pretendHome) Switch(_ context.Context, id string, on bool) error {
	p.switched[id] = on
	return nil
}

// Guests switch only the lights chosen for them.
func TestGuestsSwitchLights(t *testing.T) { // not beside other tests, which could take its port during the restart
	file, h := filepath.Join(t.TempDir(), "visitors.json"), pretendHome{map[string]bool{}}
	s := must(visitors.Open(file, "127.0.0.1", h))
	check(t, s.Set(true, visitors.Can{Things: []string{"lamp"}}))
	home := s.State().Address
	check(t, s.Close())
	s = must(visitors.Open(file, "127.0.0.1", h)) // after a restart
	defer s.Close()
	if s.State().Address != home {
		t.Error("the address changed")
	}
	if _, text := get(t, home, ""); !strings.Contains(text, "Lamp &lt;b&gt;") || strings.Contains(text, "Heater") {
		t.Error(text)
	}
	for id, want := range map[string]int{"lamp": http.StatusOK, "heater": http.StatusUnprocessableEntity} {
		res := must(http.PostForm(home+"switch", url.Values{"id": {id}, "on": {"1"}}))
		res.Body.Close()
		if res.StatusCode != want {
			t.Error(id, res.StatusCode)
		}
	}
	if !h.switched["lamp"] || len(h.switched) != 1 {
		t.Errorf("%+v", h.switched)
	}
}

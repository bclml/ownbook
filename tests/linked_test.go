//go:build attacktest

package tests

import (
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bclml/yourbook/src/backup"
	"github.com/bclml/yourbook/src/box"
	"github.com/bclml/yourbook/src/homelink"
	"github.com/bclml/yourbook/src/library"
	"github.com/bclml/yourbook/src/linked"
)

func cookieHeader(c *computer) http.Header {
	req := must(http.NewRequest("GET", c.base, nil))
	for _, cookie := range c.http.Jar.Cookies(req.URL) {
		req.AddCookie(cookie)
	}
	return req.Header
}

func sessionName(c *computer) string {
	for _, cookie := range c.http.Jar.Cookies(must(url.Parse(c.base))) {
		if strings.HasSuffix(cookie.Name, "-person") {
			return cookie.Name
		}
	}
	return ""
}

func (c *computer) get(t *testing.T, path string, out any) int {
	t.Helper()
	res := must(c.http.Get(c.base + "/api/" + path))
	defer res.Body.Close()
	if out != nil {
		check(t, json.NewDecoder(res.Body).Decode(out))
	}
	return res.StatusCode
}

// A linked computer's files are kept by the box, in their owner's section, and
// come back to any computer the owner signs in on.
func TestLinkedComputerBacksUpItsFiles(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	in := func(name string) string { return filepath.Join(dir, name) }
	l := must(net.Listen("tcp4", "127.0.0.1:0"))
	address := l.Addr().String()
	l.Close()
	main := startComputer(t, in("main"), address)
	check(t, main.do("setup", map[string]string{"name": "Ana", "store": in("ana"), "password": "ana's password"}, nil))
	check(t, main.do("home-open", map[string]bool{"on": true}, nil))
	join := func(c *computer) {
		t.Helper()
		var code struct{ Code string }
		check(t, main.do("home-code", struct{}{}, &code))
		check(t, c.do("link", map[string]string{"code": code.Code}, nil))
		p, _ := c.look(t)
		check(t, c.do("signin", map[string]string{"id": p.People[0].ID, "password": "ana's password"}, nil))
	}
	laptop, desktop := startComputer(t, in("laptop"), freePort(t)), startComputer(t, in("desktop"), freePort(t))
	join(laptop)
	join(desktop)

	photo := photoWith("2018:07:04 12:30:00", 1, 640, 480)
	large := strings.Repeat("0123456789abcdef", 300_000) // more than one piece
	write(t, dir, "pictures/2018/lake.jpg", photo)
	write(t, dir, "pictures/large.txt", large)
	var here linked.Status
	backUp := func(c *computer, files int) {
		t.Helper()
		check(t, c.do("backup", struct{}{}, nil))
		until(t, "the laptop's backup", func() bool { c.get(t, "here", &here); return !here.Busy })
		if here.Waiting != "" || len(here.Last.Problems) > 0 || here.Last.Files != files {
			t.Fatalf("%+v", here)
		}
	}
	check(t, laptop.do("plan", box.BackupPlan{Folders: []string{in("pictures")}}, nil))
	backUp(laptop, 2)
	write(t, dir, "pictures/new.txt", "new")
	backUp(laptop, 3)

	// Everything shows in the library, from both computers.
	var found library.Answer
	for _, c := range []*computer{main, laptop} {
		if c.get(t, "library?limit=50", &found); found.Total != 3 || found.Items[0].Name != "new.txt" && found.Items[0].Name != "large.txt" {
			t.Fatalf("%+v", found)
		}
	}
	lake := found.Items[2]
	if lake.Name != "lake.jpg" || lake.Date.Local().Year() != 2018 || lake.From[0] == library.HomeName {
		t.Fatalf("%+v", lake)
	}
	res := must(laptop.http.Get(laptop.base + "/api/library/small?id=" + lake.ID))
	if res.Body.Close(); res.Header.Get("Content-Type") != "image/jpeg" {
		t.Error("no small picture:", res.Status)
	}
	// Part of a file, as video players ask for it, across two pieces.
	for _, i := range found.Items {
		if i.Name != "large.txt" {
			continue
		}
		req := must(http.NewRequest("GET", laptop.base+"/api/library/file?id="+i.ID, nil))
		req.Header.Set("Range", "bytes=4194300-4194309")
		res := must(laptop.http.Do(req))
		part := must(io.ReadAll(res.Body))
		if res.Body.Close(); string(part) != large[4194300:4194310] || !strings.HasPrefix(res.Header.Get("Content-Disposition"), "attachment") {
			t.Errorf("%s %q %s", res.Status, part, res.Header)
		}
	}

	// The other computer brings them all back.
	var versions struct{ Versions []box.Version }
	desktop.get(t, "versions", &versions)
	if len(versions.Versions) != 2 || versions.Versions[0].From == "" {
		t.Fatalf("%+v", versions)
	}
	var back struct {
		Files    int
		Problems []string
	}
	check(t, desktop.do("restore", map[string]string{"id": versions.Versions[0].ID, "into": in("back")}, &back))
	if back.Files != 3 || len(back.Problems) != 0 {
		t.Fatalf("%+v", back)
	}
	same(t, tree(t, in("back")), tree(t, in("pictures")))

	// An archive on the laptop joins the same library.
	zipOf(t, in("facebook-ana.zip"), map[string]string{"your_facebook_activity/posts/media/a.jpg": photo, "your_facebook_activity/posts/media/b.jpg": "b"})
	check(t, laptop.do("import", map[string][]string{"paths": {in("facebook-ana.zip")}}, nil))
	until(t, "the import", func() bool { laptop.get(t, "here", &here); return here.Imported != nil })
	if here.Imported.Error != "" || here.Imported.Files != 2 || here.Imported.New != 1 {
		t.Fatalf("%+v", here.Imported)
	}
	if main.get(t, "library?limit=50&from=Facebook", &found); found.Total != 2 || len(found.From) != 2 {
		t.Fatalf("%+v", found)
	}

	// The saved pass works only on its own computer, and only adds backups.
	var plans map[string]linked.Plan
	check(t, json.Unmarshal(must(os.ReadFile(filepath.Join(in("laptop"), "backup-to-box.json"))), &plans))
	stolen := http.Header{}
	for person, p := range plans {
		stolen.Set(linked.PassHeader, person+":"+p.Pass)
	}
	from := func(name string) *homelink.Remote { return must(homelink.Saved(in(name))) }
	check(t, from("laptop").Call(t.Context(), "upload/ready", stolen, nil, nil))
	if from("desktop").Call(t.Context(), "upload/ready", stolen, nil, nil) == nil {
		t.Error("a stolen pass works on another computer")
	}
	for _, path := range []string{"library", "versions", "whoami"} {
		if from("laptop").Call(t.Context(), path, stolen, nil, nil) == nil {
			t.Error("the pass can read", path)
		}
	}
	// A broken or dishonest listing is refused.
	for name, f := range map[string]backup.File{
		"missing":  {Path: "a.txt", Size: 5, Pieces: []backup.PieceID{backup.PieceID(strings.Repeat("ab", 32))}},
		"escaping": {Path: "../a.txt"},
		"short":    {Path: "a.txt", Size: 5},
	} {
		snap := backup.Snapshot{Source: "x", Files: []backup.File{f}}
		if from("laptop").Call(t.Context(), "upload/finish", stolen, snap, nil) == nil {
			t.Error("accepted a listing with a file", name)
		}
	}
}

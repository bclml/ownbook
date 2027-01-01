//go:build attacktest

package tests

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/bclml/yourbook/src/box"
	"github.com/bclml/yourbook/src/library"
	"github.com/bclml/yourbook/src/servers"
)

// everythingIn describes every file exactly, to show that nothing changed.
func everythingIn(t *testing.T, dir string) string {
	t.Helper()
	var out strings.Builder
	check(t, filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info := must(os.Lstat(path)) // d.Info can be out of date for folders on Windows
		fmt.Fprintln(&out, path, info.Mode(), info.ModTime().UnixNano())
		if info.Mode().IsRegular() {
			fmt.Fprintf(&out, "%x\n", sha256.Sum256(must(os.ReadFile(path))))
		}
		return nil
	}))
	return out.String()
}

func TestServerFilesAreShownNotCopied(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	server := filepath.Join(dir, "nas")
	photo := photoWith("2018:07:04 12:30:00", 1, 900, 600)
	write(t, server, "Beach/one.jpg", photo)
	write(t, server, "Beach/film.mp4", movieWith())
	write(t, server, "taxes.pdf", "pretend pdf")
	write(t, server, "program.exe", "not shown")
	write(t, server, "@eaDir/one.jpg/small.jpg", photo)
	write(t, server, "#recycle/old.jpg", photo)
	write(t, dir, "secret.jpg", photo)
	linked := os.Symlink(filepath.Join(dir, "secret.jpg"), filepath.Join(server, "link.jpg")) == nil
	before := everythingIn(t, server)

	b, h := newBox(t, "ann")
	store := filepath.Join(dir, "store")
	check(t, b.SetPlan(box.BackupPlan{Store: store}))
	check(t, b.AddServer(server, ""))
	if b.AddServer(server, "again") == nil || b.AddServer("nas", "") == nil || b.AddServer(filepath.Join(dir, "missing"), "") == nil {
		t.Error("accepted a folder twice, without a full path, or missing")
	}
	status := func() box.ServerStatus { return b.Status().Servers[0] }
	looked := func(after time.Time) func() bool {
		return func() bool { s := status(); return !s.Busy && s.Looked.After(after) }
	}
	until(t, "a first look", looked(time.Time{}))
	find := func(words string) []*library.Item {
		return must(b.Library()).Find(library.Query{Limit: 50, Words: words}).Items
	}
	if all := find(""); len(all) != 3 {
		t.Fatalf("shows %d items (link made: %v)", len(all), linked)
	}
	one := find("one.jpg")[0]
	if !one.Linked || one.Date.Year() != 2018 || one.Albums[0] != "Beach" || one.From[0] != "nas" {
		t.Errorf("%+v", one)
	}
	read := func(id string) (string, error) {
		_, in, err := b.OpenItem(id)
		if err != nil {
			return "", err
		}
		defer in.Close()
		data, err := io.ReadAll(in)
		return string(data), err
	}
	if got, err := read(one.ID); err != nil || got != photo {
		t.Error("wrong content", err)
	}
	// It can be posted, without the place and without a copy on the way.
	film := find("film")[0]
	must(b.Publish("look", []string{one.ID, film.ID}))

	// A backup holds none of it.
	check(t, b.BackUp(t.Context()))
	if v := must(b.Versions()); len(v) != 0 {
		t.Errorf("copied: %+v", v)
	}
	if now := everythingIn(t, server); now != before {
		t.Error("something on the server changed")
	}

	// While the server is off, everything still shows, also after a restart.
	away := server + " off"
	until(t, "the server to go", func() bool { return os.Rename(server, away) == nil })
	b.LookAgain()
	until(t, "the problem to show", func() bool { return status().Problem != "" })
	check(t, b.Close())
	b = startBox(t, h, freePort(t))
	defer func() { b.Close() }()
	until(t, "the problem to show again", func() bool { return status().Problem != "" })
	if len(find("")) != 3 || len(must(b.SmallPicture(one.ID))) == 0 {
		t.Error("items or small pictures disappeared with the server")
	}
	if _, err := read(one.ID); err == nil {
		t.Error("read a file from a server that is off")
	}
	// An empty folder where the drive should be is not a deletion.
	check(t, os.Mkdir(server, 0o755))
	b.LookAgain()
	until(t, "the empty folder to be noticed", func() bool { return strings.Contains(status().Problem, "empty") })
	if len(find("")) != 3 {
		t.Error("an unconnected drive emptied the library")
	}
	check(t, os.Remove(server))
	check(t, os.Rename(away, server))
	// Real changes do show.
	check(t, os.Remove(filepath.Join(server, "taxes.pdf")))
	write(t, server, "new.txt", "hello")
	last := status().Looked
	b.LookAgain()
	until(t, "the changes", looked(last))
	if len(find("taxes")) != 0 || len(find("new.txt")) != 1 {
		t.Error("changes on the server don't show")
	}
	// Backing the folder up as well shows each thing once, as backed up.
	check(t, b.SetPlan(box.BackupPlan{Store: store, Folders: []string{server}}))
	check(t, b.BackUp(t.Context()))
	// Identical photos in other folders there make one item, under one name.
	if got := must(b.Library()).Find(library.Query{Limit: 50, Kind: "photo"}).Items; len(got) != 1 || got[0].Linked || len(got[0].From) != 2 {
		t.Errorf("%d photos, first %+v", len(got), *got[0])
	}
	now := everythingIn(t, server)
	check(t, b.RemoveServer(server))
	if len(b.Status().Servers) != 0 || everythingIn(t, server) != now {
		t.Error("removing went wrong")
	}
}

func TestServerFilesStayInsideTheFolder(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	write(t, dir, "secret.txt", "secret")
	write(t, dir, "nas/a.txt", "fine")
	info := must(os.Stat(filepath.Join(dir, "secret.txt")))
	f := servers.File{Path: "../secret.txt", Size: info.Size(), Modified: info.ModTime()}
	if _, err := servers.Open(filepath.Join(dir, "nas"), f); err == nil {
		t.Error("opened a file outside the folder")
	}
	if os.Symlink(filepath.Join(dir, "secret.txt"), filepath.Join(dir, "nas", "b.txt")) == nil {
		f.Path = "b.txt"
		if _, err := servers.Open(filepath.Join(dir, "nas"), f); err == nil {
			t.Error("followed a link out of the folder")
		}
	}
	list := must(servers.Look(t.Context(), filepath.Join(dir, "nas"), servers.List{}))
	write(t, dir, "nas/a.txt", "changed since")
	if _, err := servers.Open(filepath.Join(dir, "nas"), list.Files[0]); err == nil {
		t.Error("opened a file that changed")
	}
	if runtime.GOOS == "windows" { // a real network path to this computer
		path := `\\localhost\` + strings.Replace(filepath.Join(dir, "nas"), ":", "$", 1)
		if _, err := os.Stat(path); err != nil {
			t.Skip("no network path to this computer")
		}
		list = must(servers.Look(t.Context(), path, servers.List{}))
		in := must(servers.Open(path, list.Files[0]))
		defer in.Close()
		if !bytes.Equal(must(io.ReadAll(in)), []byte("changed since")) {
			t.Error("wrong content over the network")
		}
	}
}

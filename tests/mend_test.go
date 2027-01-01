//go:build attacktest

package tests

import (
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/bclml/ownbook/src/box"
	"github.com/bclml/ownbook/src/convert"
	"github.com/bclml/ownbook/src/home"
	"github.com/bclml/ownbook/src/identity"
	"github.com/bclml/ownbook/src/share"
)

// Without a second copy, a damaged piece comes again from the computer.
func TestDamageMendsItselfFromTheComputer(t *testing.T) {
	folder := t.TempDir()
	write(t, folder, "a.txt", "something worth keeping")
	s := newStore(t, "k")
	first := take(t, s, folder)
	if again := take(t, s, folder); again.ID != first.ID {
		t.Error("nothing changed, and there is a new snapshot")
	}
	file := pieces(t, s)[0]
	data := must(os.ReadFile(file))
	data[len(data)/2] ^= 1
	check(t, os.WriteFile(file, data, 0o600))
	if p := must(s.CheckAside(bg)); len(p) != 1 {
		t.Fatal(p)
	}
	take(t, s, folder)
	if p := must(s.Check(bg)); len(p) != 0 {
		t.Fatal(p)
	}
	if string(must(os.ReadFile(file+".damaged"))) != string(data) {
		t.Error("the damaged piece is gone")
	}
	write(t, folder, "b.txt", "new")
	if take(t, s, folder).ID == first.ID {
		t.Error("a change was not noticed")
	}
	if heads, p, err := s.Heads(); err != nil || len(p) != 0 || len(heads) != 2 || heads[1].Files != 2 {
		t.Error(heads, p, err)
	}
}

// Names that this computer doesn't allow still come back.
func TestNamesFromOtherComputersComeBack(t *testing.T) {
	folder := t.TempDir()
	write(t, folder, "a", "text")
	s := newStore(t, "k")
	snap := take(t, s, folder)
	f := snap.Files[0]
	snap.Files = nil
	for _, name := range []string{"x/Photo.jpg", "x/photo.jpg", "12:30?.txt", "aux", "end. "} {
		f.Path = name
		snap.Files = append(snap.Files, f)
	}
	into := t.TempDir()
	n, problems, err := s.Restore(bg, snap, "", into)
	if err != nil || n != 5 || len(problems) != 0 || len(tree(t, into)) != 5 {
		t.Fatal(n, problems, err, tree(t, into))
	}
	if runtime.GOOS == "windows" && tree(t, into)["x/photo (2).jpg"] != "text" {
		t.Error(tree(t, into))
	}
}

// Bringing an identity back can be tried again after a power cut.
func TestInterruptedRecoveryGoesOn(t *testing.T) {
	dir := t.TempDir()
	h := must(home.At(filepath.Join(dir, "one")))
	code := must(h.Setup("Ann", filepath.Join(dir, "store")))
	check(t, os.WriteFile(h.Path(home.SettingsFile), []byte("{}"), 0o600))
	check(t, h.Pack(must(h.Open(filepath.Join(dir, "store")))))
	two := must(home.At(filepath.Join(dir, "two")))
	check(t, os.MkdirAll(filepath.Join(dir, "two"), 0o700))
	check(t, os.WriteFile(two.Path(home.SettingsFile), []byte("{}"), 0o600))
	must(two.Recover(filepath.Join(dir, "store"), code.String()))
}

// A box that stays on for months renews its own certificate, and nobody notices.
func TestCertificateIsRenewedWhileRunning(t *testing.T) {
	t.Parallel()
	w := newWorld(t, true)
	a, b := w.join(must(identity.New("Ann")), nil), w.join(must(identity.New("Bob")), nil)
	all := share.Switches{share.Photos: true}
	befriend(t, a, b, all, all)
	to := a.contact().DeviceAddress(1)
	before := expectOpen(t, b, to, share.Photos)
	check(t, a.node.Renew())
	check(t, before.ping(reachable))
	expectOpen(t, b, to, share.Photos)
	expectOpen(t, a, b.contact().DeviceAddress(1), share.Photos)
}

// The box makes a smaller copy of a video by itself, and never reads playlists,
// which could make ffmpeg look at addresses at home.
func TestBoxMakesSmallerVideos(t *testing.T) {
	t.Parallel()
	if !convert.CanChange() {
		t.Skip("this computer has no ffmpeg")
	}
	dir := t.TempDir()
	h := must(home.At(filepath.Join(dir, "home")))
	must(h.Setup("Ann", filepath.Join(dir, "store")))
	b := must(box.Start(h, box.Options{Listen: freePort(t), Every: time.Second, Ready: func() bool { return true }}))
	defer b.Close()
	folder := filepath.Join(dir, "films")
	write(t, folder, "list.avi", "#EXTM3U\n#EXT-X-TARGETDURATION:1\n#EXTINF:1,\nhttp://127.0.0.1:9/x.ts\n#EXT-X-ENDLIST\n")
	check(t, exec.Command("ffmpeg", "-loglevel", "error", "-f", "lavfi", "-i", "testsrc2=size=1280x960:duration=1", filepath.Join(folder, "film.avi")).Run())
	check(t, b.SetPlan(box.BackupPlan{Store: filepath.Join(dir, "store"), Folders: []string{folder}}))
	check(t, b.BackUp(bg))
	check(t, b.MakeSmaller(bg, true))
	for _, i := range must(b.Library()).Videos() {
		in, err := b.PlayVideo(i.ID)
		if (err == nil) != (i.Name == "film.avi") {
			t.Fatalf("%s: %v", i.Name, err)
		}
		if err == nil {
			if n := must(io.Copy(io.Discard, in)); n < 1000 {
				t.Error(n)
			}
			in.Close()
		}
	}
}

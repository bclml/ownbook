//go:build attacktest

package tests

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/bclml/yourbook/src/box"
	"github.com/bclml/yourbook/src/channel"
	"github.com/bclml/yourbook/src/convert"
	"github.com/bclml/yourbook/src/home"
	"github.com/bclml/yourbook/src/identity"
	"github.com/bclml/yourbook/src/mesh"
	sync "github.com/bclml/yourbook/src/same"
	"github.com/bclml/yourbook/src/share"
	"github.com/bclml/yourbook/src/store"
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
	check(t, h.Setup("Ann", filepath.Join(dir, "store"), "a long password"))
	check(t, os.WriteFile(h.Path(home.SettingsFile), []byte("{}"), 0o600))
	check(t, h.Pack(must(h.Open(filepath.Join(dir, "store")))))
	two := must(home.At(filepath.Join(dir, "two")))
	check(t, os.MkdirAll(filepath.Join(dir, "two"), 0o700))
	check(t, os.WriteFile(two.Path(home.SettingsFile), []byte("{}"), 0o600))
	must(two.Recover(filepath.Join(dir, "store"), "a long password", ""))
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
// The page asks every few seconds, so an answer that is still true is tiny.
func TestPageIsSentOnce(t *testing.T) {
	c := startComputer(t, t.TempDir(), "")
	check(t, c.do("setup", map[string]string{"name": "Ana", "store": filepath.Join(t.TempDir(), "store"), "password": "correct horse"}, nil))
	get := func(have string) (p struct {
		Tag  string
		Same bool
		Feed []struct{ Body string }
	}) {
		res := must(c.http.Get(c.base + "/api/page?have=" + have))
		defer res.Body.Close()
		check(t, json.NewDecoder(res.Body).Decode(&p))
		return p
	}
	var tag string
	until(t, "a page that stays the same", func() bool {
		tag = get("").Tag
		return tag != "" && get(tag).Same
	})
	check(t, c.do("post", map[string]any{"body": "hello"}, nil))
	if p := get(tag); p.Same || len(p.Feed) != 1 || p.Tag == tag {
		t.Fatalf("the new post is missing: %+v", p)
	}
}

// A folder that is the same everywhere must never take in a backup.
func TestSharedFolderKeepsOffBackups(t *testing.T) {
	dir := t.TempDir()
	b, _ := newBox(t, "Ana")
	defer b.Close()
	check(t, b.SetPlan(box.BackupPlan{Store: filepath.Join(dir, "disk", "store")}))
	check(t, b.BackUp(context.Background()))
	k := must(sync.Start(filepath.Join(dir, "notes"), "pc", func(string) (sync.Host, error) { return b.SameHost("pc"), nil }))
	defer k.Close()
	for _, bad := range []string{"disk", "disk/store", "disk/store/pieces"} {
		if err := k.Set("ana", filepath.Join(dir, filepath.FromSlash(bad))); err == nil {
			t.Fatal("it took", bad)
		}
	}
	check(t, os.MkdirAll(filepath.Join(dir, "notes"), 0o700))
	check(t, k.Set("ana", filepath.Join(dir, "fine")))
}

// Nebula on Windows read memory it had given back when a packet came in while it
// closed, which ended the whole program for everyone on the box.
func TestClosingWhilePacketsArrive(t *testing.T) {
	id := must(identity.New("Ana"))
	for range 25 {
		const at = "127.0.0.1:45871"
		n := must(mesh.Start(mesh.Options{Identity: id, DeviceNumber: 1, Listen: at}))
		stop, done := make(chan struct{}), make(chan struct{})
		go func() {
			defer close(done)
			c := must(net.Dial("udp", at))
			defer c.Close()
			for junk := make([]byte, 64); ; {
				select {
				case <-stop:
					return
				default:
					_, _ = c.Write(junk) // nobody may be there any more
				}
			}
		}()
		time.Sleep(20 * time.Millisecond)
		start := time.Now()
		check(t, n.Close())
		if took := time.Since(start); took > 4*time.Second {
			t.Fatal("closing took", took)
		}
		close(stop)
		<-done
	}
}

// A backup that reads a long video must not stop anyone from tidying up.
func TestFilesCanMoveWhileTheyAreRead(t *testing.T) {
	deep := filepath.Join(t.TempDir(), strings.Repeat("long name ", 9)+"x", strings.Repeat("longer name ", 9)+"x", strings.Repeat("longest name ", 5)+"x")
	check(t, os.MkdirAll(deep, 0o700))
	write(t, deep, "film.mp4", "a long film")
	at := filepath.Join(deep, "film.mp4")
	f := must(store.Peek(at))
	defer f.Close()
	check(t, os.Rename(at, at+".moved"))
	check(t, os.Remove(at+".moved"))
	if got := must(io.ReadAll(f)); string(got) != "a long film" {
		t.Errorf("%q", got)
	}
}

// Yen have no smaller coin, and the provider counts them whole.
func TestYenAreNotChargedAHundredfold(t *testing.T) {
	c, base := publicChannel(t, "Yuki")
	check(t, c.SetSettings(channel.Settings{Name: "Yuki", Currency: "jpy", Tiers: []channel.Tier{{Name: "Fan", Price: 90000}}}))
	clip := add(t, c, channel.Details{Title: "Film", Access: channel.Buy, Price: 50000, Spread: channel.SpreadNever}, film(1<<20))
	check(t, c.SetStripe(t.Context(), "sk_test_right"))
	v := newViewer(base)
	out, code := v.tell("/api/buy", map[string]string{"what": "video:" + clip})
	if code != 200 {
		t.Fatal(out)
	}
	session := strings.TrimPrefix(out["url"], "https://pay.example/")
	payments.mu.Lock()
	asked := payments.sessions[session].Get("line_items[0][price_data][unit_amount]")
	payments.paid[session] = true // the imitation says that 500 was paid
	payments.mu.Unlock()
	if asked != "500" {
		t.Fatal("asked for", asked, "yen instead of 500")
	}
	must(v.Get(base + "/paid?session=" + session)).Body.Close()
	if sales := must(c.Numbers()).Sales; len(sales) != 1 || sales[0].Amount != 50000 {
		t.Fatalf("%+v", sales)
	}
}

func TestBoxMakesSmallerVideos(t *testing.T) {
	t.Parallel()
	if !convert.CanChange() {
		t.Skip("this computer has no ffmpeg")
	}
	dir := t.TempDir()
	h := must(home.At(filepath.Join(dir, "home")))
	check(t, h.Setup("Ann", filepath.Join(dir, "store"), "a long password"))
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

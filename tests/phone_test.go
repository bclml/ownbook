//go:build attacktest

package tests

import (
	"encoding/json"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/bclml/yourbook/src/box"
	"github.com/bclml/yourbook/src/library"
	"github.com/bclml/yourbook/src/linked"
	"github.com/bclml/yourbook/src/qr"
)

// linkedPair is a box and a phone that uses it, both with Ana signed in.
func linkedPair(t *testing.T, dir string) (main, phone *computer, door string) {
	t.Helper()
	door = freePort(t)
	main = startComputer(t, filepath.Join(dir, "main"), door)
	check(t, main.do("setup", map[string]string{"name": "Ana", "store": filepath.Join(dir, "ana"), "password": "ana's password"}, nil))
	check(t, main.do("home-open", map[string]bool{"on": true}, nil))
	var code struct{ Code string }
	check(t, main.do("home-code", struct{}{}, &code))
	phone = startComputer(t, filepath.Join(dir, "phone"), freePort(t))
	check(t, phone.do("link", map[string]string{"code": code.Code}, nil))
	p, _ := phone.look(t)
	check(t, phone.do("signin", map[string]string{"id": p.People[0].ID, "password": "ana's password"}, nil))
	return main, phone, door
}

// Files leave the phone only after the box proved that it has them, and then
// stay in the library.
func TestMakeRoomOnThePhone(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	camera := filepath.Join(dir, "camera")
	old := time.Now().AddDate(0, 0, -60)
	for name, text := range map[string]string{"old.jpg": "old picture", "changed.jpg": "before", "damaged.jpg": strings.Repeat("will be damaged", 50)} {
		write(t, camera, name, text)
		check(t, os.Chtimes(filepath.Join(camera, name), old, old))
	}
	write(t, camera, "new.jpg", "new picture")
	write(t, camera, ".trashed-1-gone.jpg", "in Android's trash")
	_, phone, _ := linkedPair(t, dir)
	check(t, phone.do("plan", box.BackupPlan{Folders: []string{camera}}, nil))
	backUp := func() linked.Status {
		t.Helper()
		var here linked.Status
		check(t, phone.do("backup", struct{}{}, nil))
		until(t, "the backup", func() bool { phone.get(t, "here", &here); return !here.Busy })
		if here.Waiting != "" || len(here.Last.Problems) > 0 {
			t.Fatalf("%+v", here)
		}
		return here
	}
	if here := backUp(); here.Last.Files != 4 {
		t.Fatalf("%+v", here.Last)
	}
	// Same size and time, but other content: only comparing it can tell.
	check(t, os.WriteFile(filepath.Join(camera, "changed.jpg"), []byte("after!"), 0o600))
	check(t, os.Chtimes(filepath.Join(camera, "changed.jpg"), old, old))

	var room linked.Room
	check(t, phone.do("free-look", map[string]int{"days": 30}, &room))
	if room.Files != 3 {
		t.Fatalf("%+v", room)
	}
	check(t, phone.do("free-check", map[string]int{"days": 30}, nil))
	var free linked.Freeing
	until(t, "the check", func() bool {
		check(t, phone.do("free-ready", struct{}{}, &free))
		return !free.Busy && free.Checked > 0
	})
	ready := map[string]bool{}
	for _, l := range free.Ready {
		ready[filepath.Base(l.Path)] = true
	}
	if len(ready) != 2 || !ready["old.jpg"] || !ready["damaged.jpg"] {
		t.Fatalf("%+v", free)
	}

	// The box's own copies of everything are damaged: nothing may go.
	kept := []string{}
	check(t, filepath.Walk(filepath.Join(dir, "ana"), func(path string, info os.FileInfo, err error) error {
		if err == nil && info.Mode().IsRegular() && strings.Contains(filepath.ToSlash(path), "/pieces/") {
			kept = append(kept, path)
		}
		return err
	}))
	if len(kept) == 0 {
		t.Fatal("no pieces found")
	}
	good := map[string][]byte{}
	for _, path := range kept {
		good[path] = must(os.ReadFile(path))
		bad := append([]byte{}, good[path]...)
		bad[len(bad)/2] ^= 1
		check(t, os.Chmod(path, 0o600))
		check(t, os.WriteFile(path, bad, 0o600))
	}
	check(t, phone.do("free-check", map[string]int{"days": 30}, nil))
	until(t, "the second check", func() bool {
		check(t, phone.do("free-ready", struct{}{}, &free))
		return !free.Busy && free.Checked+len(free.Problems) > 0
	})
	if len(free.Ready) != 0 {
		t.Fatalf("would remove files the box can't give back: %+v", free)
	}
	for path, data := range good {
		check(t, os.WriteFile(path, data, 0o600))
	}

	// The app removes one. It stays in the library and comes back in a restore.
	check(t, os.Remove(filepath.Join(camera, "old.jpg")))
	backUp()
	backUp()
	var found library.Answer
	phone.get(t, "library?limit=50", &found)
	names := map[string]bool{}
	for _, i := range found.Items {
		names[i.Name] = true
	}
	if !names["old.jpg"] || !names["new.jpg"] {
		t.Fatalf("%+v", names)
	}
	var versions struct{ Versions []box.Version }
	phone.get(t, "versions", &versions)
	check(t, phone.do("restore", map[string]string{"id": versions.Versions[0].ID, "into": filepath.Join(dir, "back")}, nil))
	if got := tree(t, filepath.Join(dir, "back"))["old.jpg"]; got == "" {
		t.Error("the removed picture didn't come back")
	}
}

// The phone uses the box when it isn't at home, until it is unlinked.
func TestPhoneAwayFromHome(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	main, phone, _ := linkedPair(t, dir)
	check(t, phone.do("away-set", map[string]bool{"on": true}, nil))
	// The phone is somewhere else now: the address at home leads nowhere.
	phone.page.Close()
	file := filepath.Join(dir, "phone", "house-box.json")
	var saved struct {
		Addresses []string `json:"addresses"`
		Pin       string   `json:"pin"`
	}
	check(t, json.Unmarshal(must(os.ReadFile(file)), &saved))
	saved.Addresses = []string{freePort(t)}
	check(t, os.WriteFile(file, must(json.Marshal(saved)), 0o600))
	phone = startComputer(t, filepath.Join(dir, "phone"), freePort(t))
	people, _ := phone.look(t)
	if len(people.People) != 1 {
		t.Fatalf("%+v", people)
	}
	check(t, phone.do("signin", map[string]string{"id": people.People[0].ID, "password": "ana's password"}, nil))
	var here struct {
		Elsewhere linked.AwayStatus `json:"elsewhere"`
	}
	if phone.get(t, "here", &here); !here.Elsewhere.Now || !here.Elsewhere.Mine {
		t.Fatalf("%+v", here)
	}
	// So does the box's MeshCore radio.
	air := &ether{}
	_, far := onAir(t, air.radio(t, false), "", "Zed")
	check(t, main.do("radio-use", map[string]string{"port": air.radio(t, false).at}, nil))
	check(t, phone.do("radio-name", map[string]string{"name": "Ana"}, nil))
	until(t, "Zed to hear Ana", func() bool { return chatOf(far[0], "Ana") != "" })
	check(t, phone.do("radio-say", map[string]string{"chat": "Public", "body": "From far away"}, nil))
	until(t, "the message", func() bool { return len(said(far[0], "From far away")) == 1 })
	// Files and backups go that way too.
	camera := filepath.Join(dir, "camera")
	write(t, camera, "trip.jpg", "far away")
	check(t, phone.do("plan", box.BackupPlan{Folders: []string{camera}}, nil))
	check(t, phone.do("backup", struct{}{}, nil))
	var found library.Answer
	until(t, "the picture on the box", func() bool { main.get(t, "library?limit=5", &found); return found.Total == 1 })

	var home struct {
		Home struct {
			Devices []struct{ ID string } `json:"devices"`
		} `json:"home"`
	}
	main.get(t, "page", &home)
	if len(home.Home.Devices) != 1 {
		t.Fatalf("%+v", home)
	}
	check(t, main.do("home-remove", map[string]string{"id": home.Home.Devices[0].ID}, nil))
	if phone.do("free-look", map[string]int{"days": 0}, nil) == nil {
		t.Error("an unlinked phone still reaches the box from elsewhere")
	}
}

// What the camera sees: turned, leaning, small, and with a shadow over it.
func TestCodesAreReadFromPictures(t *testing.T) {
	t.Parallel()
	for _, text := range []string{"HELLO", "https://example.com/c/abc", strings.Repeat("yourbook-invite:Zm9vYmFy", 20)} {
		code := must(qr.Draw(text))
		for _, v := range []struct{ size, turn, lean, shadow float64 }{{4, 0, 0, 0}, {3.3, 0.3, 0, 0}, {5, math.Pi / 2, 0.15, 0}, {4.5, -2.5, 0.1, 0.6}} {
			n := float64(len(code))
			width := int((n + 12) * v.size * 1.5)
			gray := make([]byte, width*width)
			for y := range width {
				for x := range width {
					dx, dy := float64(x)-float64(width)/2, float64(y)-float64(width)/2
					dx += v.lean * dy
					cx := (dx*math.Cos(v.turn)+dy*math.Sin(v.turn))/v.size + n/2
					cy := (dy*math.Cos(v.turn)-dx*math.Sin(v.turn))/v.size + n/2
					light := 230.0
					if cx >= 0 && cy >= 0 && cx < n && cy < n && code[int(cy)][int(cx)] {
						light = 30
					}
					gray[y*width+x] = byte(light * (1 - v.shadow*float64(x)/float64(width)))
				}
			}
			if got, err := qr.Read(gray, width); err != nil || got != text {
				t.Errorf("%d letters, %+v: %q %v", len(text), v, got, err)
			}
		}
	}
	if _, err := qr.Read(make([]byte, 100*100), 100); err == nil {
		t.Error("read something in the dark")
	}
}

// The phone app runs the program, which stops when the app is gone.
func TestProgramStopsWithItsParent(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	bin := filepath.Join(dir, "yourbook")
	if runtime.GOOS == "windows" {
		bin += ".exe"
	}
	if out, err := exec.Command("go", "build", "-o", bin, "../src/cmd/yourbook").CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	cmd := exec.Command(bin, "run", "-with-parent", "-no-browser", "-no-tor", "-home", filepath.Join(dir, "home"), "-web", freePort(t))
	in := must(cmd.StdinPipe())
	check(t, cmd.Start())
	defer cmd.Process.Kill()
	until(t, "the page", func() bool { _, err := os.Stat(filepath.Join(dir, "home", "page-address")); return err == nil })
	check(t, in.Close())
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		check(t, err)
	case <-time.After(15 * time.Second):
		t.Fatal("it keeps running")
	}
}

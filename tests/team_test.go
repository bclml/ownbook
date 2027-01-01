//go:build attacktest

package tests

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/bclml/yourbook/src/box"
	"github.com/bclml/yourbook/src/home"
	"github.com/bclml/yourbook/src/house"
	"github.com/bclml/yourbook/src/library"
)

// helper links a second computer and lets it help.
func helper(t *testing.T, dir string) (main, second *computer, copies string) {
	t.Helper()
	main, second, _ = linkedPair(t, dir)
	copies = filepath.Join(dir, "phone", "copy")
	check(t, second.do("same-help", map[string]bool{"on": true}, nil))
	return main, second, copies
}

type teamPage struct {
	Status struct {
		Team   []box.Mate
		CopyAt *struct{ Name string }
	}
}

// A second computer gets a complete copy of the backup by itself. It can't read
// it, but the recovery of the box can use it.
func TestAHelperKeepsACopy(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	write(t, filepath.Join(dir, "papers"), "letter.txt", "the giraffe is green")
	main, _, copies := helper(t, dir)
	check(t, main.do("plan", box.BackupPlan{Folders: []string{filepath.Join(dir, "papers")}}, nil))
	check(t, main.do("backup", struct{}{}, nil))
	var p teamPage
	until(t, "the copy", func() bool { main.get(t, "page", &p); return p.Status.CopyAt != nil })
	if len(p.Status.Team) != 1 || !p.Status.Team[0].Keeps {
		t.Errorf("%+v", p.Status.Team)
	}
	original, copied := tree(t, filepath.Join(dir, "ana")), tree(t, copies)
	for name, data := range copied {
		if original[name] != data {
			t.Errorf("%s is different", name)
		}
	}
	if len(copied) < 4 {
		t.Error("too little was copied:", len(copied))
	}
}

// Work goes only to helpers, only for what they were given, and results land in
// the library.
func TestJobsForHelpers(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	in := func(name string) string { return filepath.Join(dir, name) }
	check(t, os.MkdirAll(in("papers"), 0o700))
	write(t, in("papers"), "letter.txt", "the giraffe is green")
	// This box never reads by itself, as a light one.
	h := must(house.Open(in("box"), box.Options{Listen: "127.0.0.1:0", Wait: func() bool { return true }}))
	t.Cleanup(func() { h.Close() })
	id, err := h.Add("Ana", in("store"), "ana's password", "")
	check(t, err)
	check(t, h.SignIn(id, "ana's password"))
	b := must(h.Box(id))
	check(t, b.SetPlan(box.BackupPlan{Store: in("store"), Folders: []string{in("papers")}}))
	check(t, b.BackUp(t.Context()))
	can := box.Skills{Reads: true, Hears: true}
	for _, d := range []string{"one", "two"} {
		check(t, b.SameBook().Allow(box.BigJobs, d, true))
	}
	job := must(b.Work(t.Context(), "one", "Old PC", can))
	if job == nil || job.Kind != box.JobRead {
		t.Fatalf("%+v", job)
	}
	if again := must(b.Work(t.Context(), "two", "Laptop", can)); again != nil {
		t.Error("the same work for two computers")
	}
	piece := job.File.Pieces[0]
	must(b.JobPiece("one", piece))
	if _, err := b.JobPiece("two", piece); err == nil {
		t.Error("a helper read what it wasn't given")
	}
	if b.JobDone("two", box.Done{ID: job.ID, Kind: job.Kind, Fact: &library.Fact{Words: "wrong"}}) == nil {
		t.Error("an answer from another computer")
	}
	check(t, b.JobDone("one", box.Done{ID: job.ID, Kind: job.Kind, Fact: &library.Fact{Words: "the giraffe is green"}}))
	until(t, "search finds it", func() bool { return len(must(b.Library()).Find(library.Query{Words: "giraffe"}).Items) > 0 })

	// Speech goes to whoever listens, and an answer comes back.
	if _, ok := b.HearElsewhere(t.Context(), []byte("x")); ok {
		t.Error("heard by nobody")
	}
	go func() {
		for range 50 {
			if j := b.Listen(t.Context(), "two", "Laptop", can); j != nil {
				b.Heard("one", j.ID, "not mine", true)
				b.Heard("two", j.ID, string(j.Sound)+" lights on", true)
				return
			}
		}
	}()
	until(t, "a listener", func() bool {
		text, ok := b.HearElsewhere(t.Context(), []byte("kitchen"))
		return ok && text == "kitchen lights on"
	})

	// Only the chosen computer gets the backup's files, and no others.
	if files := must(b.CopyList("one", "Old PC", box.Skills{Free: 1 << 20})); files != nil {
		t.Error("a copy where there is no room")
	}
	if files := must(b.CopyList("one", "Old PC", box.Skills{Free: 1 << 40})); len(files) < 4 {
		t.Error(files)
	}
	if files := must(b.CopyList("two", "Laptop", box.Skills{Free: 1 << 41})); files != nil {
		t.Error("two copies")
	}
	must(b.CopyFile("one", "ownbook-backup"))
	for device, name := range map[string]string{"two": "ownbook-backup", "one": "../box/" + home.SettingsFile} {
		if _, err := b.CopyFile(device, name); err == nil {
			t.Errorf("%s got %s", device, name)
		}
	}
}

// Without helping switched on, a linked computer gets no work.
func TestNoJobsWithoutAYes(t *testing.T) {
	t.Parallel()
	_, second, _ := linkedPair(t, t.TempDir())
	for _, path := range []string{"upload/job-next", "upload/job-listen", "upload/copy-list", "upload/copy-file"} {
		if err := second.do(path, map[string]any{"can": box.Skills{Reads: true, Hears: true, Free: 1 << 40}}, nil); err == nil {
			t.Error(path)
		}
	}
}

// The box shows live what arrives from each device, and only to those who may
// see it.
func TestWhoIsBackedUpNow(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	write(t, filepath.Join(dir, "camera"), "beach.jpg", "a picture")
	main, phone, _ := linkedPair(t, dir)
	check(t, phone.do("plan", box.BackupPlan{Folders: []string{filepath.Join(dir, "camera")}}, nil))
	check(t, phone.do("backup", struct{}{}, nil))
	var lives []box.Live
	until(t, "the phone's backup", func() bool {
		check(t, main.do("live", struct{}{}, &lives))
		for _, l := range lives {
			if l.Device != "" && !l.Busy && l.Name == "Ana" && l.Done.Files == 1 {
				return true
			}
		}
		return false
	})
	var code struct{ Code string }
	check(t, main.do("join-code", map[string]bool{"young": false}, &code))
	check(t, phone.do("signout", struct{}{}, nil))
	check(t, phone.do("setup", map[string]string{"name": "Ben", "store": filepath.Join(dir, "ben"), "password": "ben's password", "join": code.Code}, nil))
	check(t, phone.do("live", struct{}{}, &lives))
	for _, l := range lives {
		if l.Name != "Ben" {
			t.Errorf("Ben sees %+v", l)
		}
	}
}

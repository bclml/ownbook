//go:build attacktest

package tests

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bclml/ownbook/src/box"
	"github.com/bclml/ownbook/src/homelink"
	"github.com/bclml/ownbook/src/keep"
	"github.com/bclml/ownbook/src/older"
)

func count(t *testing.T, dir string) (n int) {
	t.Helper()
	check(t, filepath.WalkDir(dir, func(_ string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			n++
		}
		return err
	}))
	return n
}

// A friend keeps an encrypted copy, only when asked and only as much as
// offered, and the owner gets everything back from it.
func TestFriendKeepsACopy(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	in := func(name string) string { return filepath.Join(dir, name) }
	ann, annHome, code := codedBox(t, "Ann")
	bob, _ := newBox(t, "Bob")
	cat, _ := newBox(t, "Cat")
	defer func() { ann.Close() }()
	defer bob.Close()
	defer cat.Close()
	makeFriends(t, ann, bob)
	makeFriends(t, bob, cat)
	write(t, in("files"), "letter.txt", "private words")
	write(t, in("files"), "big.bin", strings.Repeat("0123456789abcdef", 1<<17))
	plan := ann.Status().Plan
	plan.Folders = []string{in("files")}
	check(t, ann.SetPlan(plan))
	check(t, ann.BackUp(t.Context()))

	bobID, annID := string(boxID(bob)), string(boxID(ann))
	eventually(t, "the two boxes to connect", func(c context.Context) error { return ann.Talk().Refresh(c) })
	if _, err := ann.KeepAt(t.Context(), bobID, 0); err == nil {
		t.Fatal("used room that nobody offered")
	}
	write(t, in("used"), "holiday.jpg", "x")
	if bob.KeepFor(annID, 1, in("used")) == nil || bob.KeepFor(annID, 1, "used") == nil || bob.KeepFor("stranger", 1, in("kept")) == nil {
		t.Error("took a folder in use, half a path, or a stranger")
	}
	check(t, bob.KeepFor(annID, 1, in("kept")))
	room := must(ann.KeepAt(t.Context(), bobID, 0))
	if room.Limit != 1<<30 || room.Used != 0 {
		t.Fatalf("%+v", room)
	}
	check(t, ann.SendCopy(t.Context()))
	if s := ann.Status().Keep; s.By != bobID || s.Last.IsZero() || s.Problem != "" {
		t.Errorf("%+v", s)
	}
	if s := bob.Status().Keep; len(s.For) != 1 || s.For[0].Used < 1000 {
		t.Errorf("%+v", s)
	}
	if got, want := count(t, in("kept")), count(t, filepath.Join(plan.Store, "pieces")); got <= want {
		t.Errorf("%d files arrived, with %d pieces", got, want)
	}
	check(t, filepath.WalkDir(in("kept"), func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() && strings.Contains(string(must(os.ReadFile(p))), "private words") {
			t.Error("the friend can read", p)
		}
		return err
	}))

	// It comes back, also after stopping half way, and opens with the code.
	check(t, os.MkdirAll(in("back"), 0o700))
	check(t, ann.BringBack(t.Context(), bobID, in("back")))
	check(t, ann.Close())
	_ = annHome
	h := openHouse(t, in("new"))
	id, err := h.Import(in("back"), code, "ann's new password", "")
	check(t, err)
	check(t, h.SignIn(id, "ann's new password"))
	again := must(h.Box(id))
	snaps := must(again.Versions())
	if len(snaps) == 0 {
		t.Fatal("no backup came back")
	}
	_, _, err = again.Restore(t.Context(), snaps[0].ID, "", in("restored"))
	check(t, err)
	same(t, tree(t, in("restored")), tree(t, in("files")))
}

// Names from outside never become a path of their own, nothing is replaced,
// and the limit holds.
func TestKeeperRefusesTricks(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "kept")
	check(t, os.Mkdir(dir, 0o700)) // without it, the drive counts as away
	limit := int64(100)
	k := &keep.Keeper{Offer: func(*http.Request) (string, int64) { return dir, limit }}
	put := func(name, body string) int {
		r := httptest.NewRequest(http.MethodPut, "/file", strings.NewReader(body))
		q := r.URL.Query()
		q.Set("name", name)
		r.URL.RawQuery = q.Encode()
		w := httptest.NewRecorder()
		k.ServeHTTP(w, r)
		return w.Code
	}
	hash := strings.Repeat("ab", 32)
	for _, name := range []string{"", "../evil", "pieces/../../evil", "pieces/ab/" + hash + "/x", "pieces/cd/" + hash, `pieces\ab\` + hash, "/etc/passwd", "C:/evil", "snapshots/x", "pieces/ab/" + strings.ToUpper(hash), "section\x00"} {
		if put(name, "x") != http.StatusBadRequest {
			t.Errorf("accepted %q", name)
		}
	}
	good := "pieces/ab/" + hash
	if put(good, "first") != 204 || put(good, "other") != 204 {
		t.Fatal("refused a good piece")
	}
	if got := must(os.ReadFile(filepath.Join(dir, good))); string(got) != "first" {
		t.Errorf("replaced a piece: %s", got)
	}
	for range 30 { // the same small file again and again takes no extra room
		if put("section", "12345") != 204 {
			t.Fatal("refused an update")
		}
	}
	if put("pieces/cd/"+strings.Repeat("cd", 32), strings.Repeat("x", 200)) != http.StatusInsufficientStorage {
		t.Error("went over the limit")
	}
	limit = 0
	if put("section", "1") != http.StatusForbidden {
		t.Error("still open after the offer ended")
	}
}

// The weekly check finds damage, repairs it from the second copy, and proves
// that a file can be restored.
func TestBackupIsCheckedAndRepaired(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	in := func(name string) string { return filepath.Join(dir, name) }
	b, _ := newBox(t, "Ann")
	defer b.Close()
	write(t, in("files"), "a.txt", strings.Repeat("first ", 1000))
	write(t, in("files"), "b.txt", strings.Repeat("second ", 1000))
	plan := b.Status().Plan
	plan.Store, plan.Folders, plan.Second = in("main"), []string{in("files")}, in("second")
	check(t, b.SetPlan(plan))
	check(t, b.BackUp(t.Context()))
	check(t, b.CheckBackup(t.Context()))
	if c := b.Status().Care; c.Checked.IsZero() || c.Sample == "" || len(c.Problems) > 0 {
		t.Fatalf("%+v", c)
	}
	damage := func(store string) {
		check(t, filepath.WalkDir(filepath.Join(store, "pieces"), func(p string, d os.DirEntry, err error) error {
			if err == nil && !d.IsDir() {
				data := must(os.ReadFile(p))
				data[len(data)/2] ^= 1
				return os.WriteFile(p, data, 0o600)
			}
			return err
		}))
	}
	damage(plan.Store)
	check(t, b.CheckBackup(t.Context()))
	if c := b.Status().Care; c.Repaired == 0 || len(c.Problems) > 0 {
		t.Errorf("not repaired: %+v", c)
	}
	damage(plan.Store)
	damage(plan.Second)
	check(t, b.CheckBackup(t.Context()))
	if c := b.Status().Care; len(c.Problems) == 0 {
		t.Error("damage was not reported")
	}
}

// A section goes straight to another box in the same home. Only the code opens
// the way, and the old one stops first.
func TestMoveStraightToAnotherBox(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	in := func(name string) string { return filepath.Join(dir, name) }
	old, fresh := openHouse(t, in("old")), openHouse(t, in("new"))
	id, code, err := old.Add("Ann", in("store"), "ann's password", "")
	check(t, err)
	check(t, old.SignIn(id, "ann's password"))
	check(t, must(old.Box(id)).SetPlan(box.BackupPlan{Store: in("store")}))
	must(must(old.Box(id)).Talk().Publish("before the move", nil, nil))
	if _, err := old.HandOver(id, "wrong password", "127.0.0.1:0"); err == nil {
		t.Fatal("moved with a wrong password")
	}
	over := must(old.HandOver(id, "ann's password", "127.0.0.1:0"))
	if _, err := old.Box(id); err == nil {
		t.Error("the section still runs on the old box")
	}
	none := func(int, int) {}
	if fresh.Bring(t.Context(), over[:len(over)-4], "", in("x"), none) == nil || fresh.Bring(t.Context(), "ownbook-home:"+strings.TrimPrefix(over, "ownbook-move:"), "", in("x"), none) == nil {
		t.Error("took a damaged code")
	}
	dial, _ := must2(homelink.Take(over))
	if _, err := (keep.Friend{Dial: dial, Token: "guess"}).Room(t.Context()); err == nil {
		t.Error("a guess opened it")
	}
	check(t, fresh.Bring(t.Context(), over, "", in("moved"), none))
	now, err := fresh.Import(in("moved"), code.String(), "another password", "")
	check(t, err)
	check(t, fresh.SignIn(now, "another password"))
	if feed := must(fresh.Box(now)).Talk().Feed(); len(feed) != 1 || feed[0].Body != "before the move" {
		t.Errorf("%+v", feed)
	}
	check(t, old.Delete(id, "ann's password"))
	if fresh.Bring(t.Context(), over, "", in("y"), none) == nil {
		t.Error("the code still works after deleting")
	}
}

func must2[A, B any](a A, b B, err error) (A, B) {
	if err != nil {
		panic(err)
	}
	return a, b
}

// Backups of other programs are copied exactly or not at all, and read.
func TestOlderBackups(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	in := func(name string) string { return filepath.Join(dir, name) }
	h := in("FileHistory")
	write(t, h, "ann/PC/Data/C/Docs/plan (2024_07_01 10_20_30 UTC).txt", "old plan")
	write(t, h, "ann/PC/Data/C/Docs/plan (2025_07_01 10_20_30 UTC).txt", "new plan")
	write(t, h, "ann/PC/Data/C/Docs/a (b) (2025_07_01 10_20_30 UTC).txt", "brackets")
	write(t, h, "ann/PC/Configuration/Catalog1.edb", "notes")
	before := everythingIn(t, h)
	if size := must(older.Measure(t.Context(), h)); size.Files != 4 || size.Partly || size.Newest.IsZero() {
		t.Errorf("%+v", size)
	}
	last := older.Progress{}
	check(t, older.Copy(t.Context(), h, in("other"), func(p older.Progress) { last = p }))
	same(t, tree(t, filepath.Join(in("other"), "FileHistory")), tree(t, h))
	if !last.Safe {
		t.Error("never called it safe")
	}
	if older.Copy(t.Context(), h, in("other"), func(older.Progress) {}) == nil || older.Copy(t.Context(), h, filepath.Join(h, "inside"), func(older.Progress) {}) == nil {
		t.Error("copied over something, or into itself")
	}
	store := newStore(t, "older")
	snap := must(older.Read(t.Context(), "Windows File History", h, store))
	got := map[string]string{}
	for _, f := range snap.Files {
		got[f.Path] = content(t, store, f)
	}
	same(t, got, map[string]string{
		"ann/PC/Data/C/Docs/plan.txt": "new plan", "ann/PC/Data/C/Docs/plan (2024-07-01 102030).txt": "old plan", "ann/PC/Data/C/Docs/a (b).txt": "brackets",
	})
	if everythingIn(t, h) != before {
		t.Error("the old backup changed")
	}
}

var (
	_ = io.Discard
	_ net.Conn
	_ = time.Second
	_ box.Care
)

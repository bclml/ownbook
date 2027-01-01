//go:build attacktest

package tests

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/bclml/yourbook/src/box"
	"github.com/bclml/yourbook/src/house"
	"github.com/bclml/yourbook/src/phone"
)

// Whoever runs the box chooses what others can use.
func TestFeaturesForEachPerson(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	h := openHouse(t, filepath.Join(dir, "box"))
	ana := must(h.Add("Ana", filepath.Join(dir, "a"), "ana's password", ""))
	if _, err := h.JoinCode(ana, false, "everything"); err == nil {
		t.Error("made up a feature")
	}
	ben := must(h.Add("Ben", filepath.Join(dir, "b"), "ben's password", must(h.JoinCode(ana, false, house.Social, box.BackupFeature))))
	cat := must(h.Add("Cat", filepath.Join(dir, "c"), "cat's password", must(h.JoinCode(ana, false, house.Phone))))
	if h.May(ben, box.BackupFeature) || h.May(ben, house.Social) || !h.May(ben, house.Phone) || h.May(cat, house.Phone) || !h.May(cat, box.BackupFeature) || !h.May(ana, house.Phone) || h.May("nobody", house.Phone) {
		t.Fatal("the choice in the code doesn't count")
	}
	if h.SetFeatures(ben, ben, nil) == nil || h.SetFeatures(ana, ana, []string{house.Phone}) == nil {
		t.Error("Ben helped himself, or Ana locked herself out")
	}
	if ext := h.Desk().All(); len(ext) != 2 || slices.ContainsFunc(ext, func(p phone.Person) bool { return p.ID == cat }) {
		t.Errorf("%+v", ext)
	}

	// Ben's own folders stay where they are, but his account is kept safe.
	files := filepath.Join(dir, "files")
	check(t, os.MkdirAll(files, 0o700))
	check(t, os.WriteFile(filepath.Join(files, "note.txt"), []byte("hello"), 0o600))
	check(t, h.SignIn(ben, "ben's password"))
	b := must(h.Box(ben))
	check(t, b.SetPlan(box.BackupPlan{Store: filepath.Join(dir, "b"), Folders: []string{files}}))
	check(t, b.BackUp(t.Context()))
	if last := b.Status().Last; last.Files != 0 || len(last.Problems) != 0 {
		t.Errorf("%+v", last)
	}
	check(t, h.SetFeatures(ana, ben, []string{house.Phone}))
	check(t, b.BackUp(t.Context()))
	if last := b.Status().Last; last.Files != 1 {
		t.Errorf("%+v", last)
	}
	check(t, h.Close())
	if h = openHouse(t, filepath.Join(dir, "box")); h.May(ben, house.Phone) || !h.May(ben, house.Social) {
		t.Error("forgotten after a restart")
	}
}

// Nobody joins without whoever runs the box.
func TestAskToJoin(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	h := openHouse(t, filepath.Join(dir, "box"))
	if _, err := h.AskToJoin("Early"); err == nil {
		t.Error("asked a box that nobody runs")
	}
	ana := must(h.Add("Ana", filepath.Join(dir, "a"), "ana's password", ""))
	if _, err := h.Add("Zed", filepath.Join(dir, "z"), "zed's password", ""); err == nil {
		t.Fatal("joined without permission")
	}
	ben, zed := must(h.AskToJoin(" Ben  B ")), must(h.AskToJoin("Zed"))
	waiting := h.Joiners(ana)
	if len(waiting) != 2 || waiting[0].Name != "Ben B" || waiting[0].Key == ben || len(h.Joiners("someone")) != 0 {
		t.Fatalf("%+v", waiting)
	}
	if code, err := h.Joined(ben); code != "" || err != nil {
		t.Error("in before the answer", err)
	}
	if h.AnswerJoiner("someone", waiting[0].Key, true, false) == nil {
		t.Error("someone else answered")
	}
	check(t, h.AnswerJoiner(ana, waiting[0].Key, true, false, house.Phone))
	check(t, h.AnswerJoiner(ana, waiting[1].Key, false, false))
	if _, err := h.Joined(zed); err == nil {
		t.Error("a no is not a no")
	}
	if _, err := h.Joined(waiting[0].Key); err == nil {
		t.Error("what the page shows is enough to get in")
	}
	id := must(h.Add("Ben", filepath.Join(dir, "b"), "ben's password", must(h.Joined(ben))))
	if h.May(id, house.Phone) || !h.May(id, house.Social) {
		t.Error("the choice was lost")
	}
	if _, err := h.Add("Two", filepath.Join(dir, "two"), "two's password", must(h.Joined(ben))); err == nil {
		t.Error("the permission worked twice")
	}
	if h.AnswerJoiner(ben, waiting[1].Key, true, false) == nil || h.AnswerJoiner(ana, waiting[1].Key, true, false) == nil {
		t.Error("answered twice, or by someone else")
	}
	for range 5 {
		must(h.AskToJoin("Crowd"))
	}
	if _, err := h.AskToJoin("Crowd"); err == nil {
		t.Error("no end to the questions")
	}
}

//go:build attacktest

package tests

import (
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/bclml/yourbook/src/box"
	"github.com/bclml/yourbook/src/house"
)

var sixNumbers = regexp.MustCompile(`^\d{6}$`)

// pinAt waits until a helper sees who forgot their password.
func pinAt(t *testing.T, helper *box.Box, name string) box.Plea {
	t.Helper()
	until(t, "the PIN", func() bool { return len(helper.Pleas()) == 1 })
	p := helper.Pleas()[0]
	if p.Name != name || !sixNumbers.MatchString(p.PIN) {
		t.Fatalf("%+v", p)
	}
	return p
}

func another(pin string) string {
	if pin == "000000" {
		return "000001"
	}
	return "000000"
}

// Family on the same box lets Ben back in with a PIN.
func TestFamilyHelpsWithForgottenPassword(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	h := openHouse(t, filepath.Join(dir, "box"))
	ana := must(h.Add("Ana", filepath.Join(dir, "a"), "ana's password", ""))
	ben := must(h.Add("Ben", filepath.Join(dir, "b"), "ben's password", must(h.JoinCode(ana, false))))
	kim := must(h.Add("Kim", filepath.Join(dir, "k"), "kim's password", must(h.JoinCode(ana, true))))
	check(t, h.SignIn(ben, "ben's password"))
	b := must(h.Box(ben))
	check(t, b.SetPlan(box.BackupPlan{Store: filepath.Join(dir, "b")}))
	must(b.Talk().Publish("still here", nil, nil))
	if h.SetRescue(ben, "a wrong guess", nil, []string{ana}) == nil || h.SetRescue(ben, "ben's password", nil, []string{kim}) == nil || h.SetRescue(ben, "ben's password", nil, []string{ben}) == nil {
		t.Fatal("chose with a wrong password, a young person, or himself")
	}
	check(t, h.SetRescue(ben, "ben's password", nil, []string{ana}))
	if s := b.Safety().Rescue; len(s) != 1 || s[0].Ready {
		t.Fatalf("%+v", s)
	}
	check(t, h.SignIn(ana, "ana's password")) // now she gets her half
	if s := b.Safety().Rescue; !s[0].Ready || !s[0].Family {
		t.Fatalf("%+v", s)
	}
	check(t, h.Close())

	// After a restart, Ben's section is locked and he forgot his password.
	h = openHouse(t, filepath.Join(dir, "box"))
	if who := must(h.Rescuers(ben)); len(who) != 1 || who[0].Name != "Ana" {
		t.Fatalf("%+v", who)
	}
	if h.AskRescuer(t.Context(), ben, ana) == nil {
		t.Fatal("asked someone who isn't signed in")
	}
	check(t, h.SignIn(ana, "ana's password"))
	a := must(h.Box(ana))
	check(t, h.AskRescuer(t.Context(), ben, ana))
	p := pinAt(t, a, "Ben")
	check(t, h.AskRescuer(t.Context(), ben, ana))
	if again := pinAt(t, a, "Ben"); again.PIN != p.PIN {
		t.Error("asking twice changed the PIN")
	}
	if h.Rescued(t.Context(), ben, ana, p.PIN, "short") == nil {
		t.Error("took a bad password")
	}
	for range 5 {
		if h.Rescued(t.Context(), ben, ana, another(p.PIN), "a new password") == nil {
			t.Fatal("a wrong PIN opened it")
		}
	}
	if h.Rescued(t.Context(), ben, ana, p.PIN, "a new password") == nil {
		t.Fatal("guessing has no end")
	}
	check(t, h.AskRescuer(t.Context(), ben, ana))
	p = pinAt(t, a, "Ben")
	check(t, h.Rescued(t.Context(), ben, ana, p.PIN, "a new password"))
	if h.SignIn(ben, "ben's password") == nil {
		t.Error("the forgotten password still works")
	}
	check(t, h.SignIn(ben, "a new password"))
	if b = must(h.Box(ben)); len(b.Talk().Feed()) != 1 {
		t.Error("something was lost")
	}
	if h.Rescued(t.Context(), ben, ana, p.PIN, "another password") == nil {
		t.Error("a PIN worked twice")
	}

	// It can happen again, and Ana can say that it isn't Ben.
	check(t, h.AskRescuer(t.Context(), ben, ana))
	p = pinAt(t, a, "Ben")
	a.Refuse(p.Key)
	if len(a.Pleas()) != 0 || h.Rescued(t.Context(), ben, ana, p.PIN, "another password") == nil || h.AskRescuer(t.Context(), ben, ana) == nil {
		t.Error("a refused PIN still works, or a new one can be had right away")
	}
	// Who isn't chosen any more forgets their half.
	check(t, h.SetRescue(ben, "a new password", nil, nil))
	if len(must(h.Rescuers(ben))) != 0 {
		t.Error("still listed")
	}
	if _, err := a.PleadHere(ben, ""); err == nil || !strings.Contains(err.Error(), "any more") {
		t.Error("the half is still there:", err)
	}
}

// A friend elsewhere helps, also while the section is locked after a restart.
func TestFriendHelpsWithForgottenPassword(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	h := openHouse(t, filepath.Join(dir, "box"))
	ann := must(h.Add("Ann", filepath.Join(dir, "a"), "ann's password", ""))
	check(t, h.SignIn(ann, "ann's password"))
	a := must(h.Box(ann))
	check(t, a.SetPlan(box.BackupPlan{Store: filepath.Join(dir, "a")}))
	bob, _ := newBox(t, "Bob")
	defer bob.Close()
	cat, _ := newBox(t, "Cat")
	defer cat.Close()
	makeFriends(t, a, bob)
	makeFriends(t, a, cat)
	bobID := string(boxID(bob))
	check(t, h.SetRescue(ann, "ann's password", []string{bobID}, nil))
	until(t, "Bob to get his half", func() bool { s := a.Safety().Rescue; return len(s) == 1 && s[0].Ready })
	if len(must(bob.Friends())) != 1 || len(bob.Status().Keep.For) != 0 {
		t.Error("the key that asks shows up as a friend")
	}

	lockedOut := func(h *house.House, password string) {
		t.Helper()
		check(t, h.AskRescuer(t.Context(), ann, bobID))
		p := pinAt(t, bob, "Ann")
		if err := h.Rescued(t.Context(), ann, bobID, another(p.PIN), password); err == nil || !strings.Contains(err.Error(), "not the PIN") {
			t.Fatal(err)
		}
		check(t, h.Rescued(t.Context(), ann, bobID, p.PIN, password))
		check(t, h.SignIn(ann, password))
	}
	lockedOut(h, "the second password") // signed out, while it still runs
	check(t, h.Close())
	h = openHouseAt(t, filepath.Join(dir, "box"), h)
	lockedOut(h, "the third password")
	a = must(h.Box(ann))
	chat(t, a, bob, "I'm back")
	// The backup opens with the new password too.
	other := openHouse(t, filepath.Join(dir, "other"))
	until(t, "the backup to take the new password", func() bool {
		_, err := other.Import(filepath.Join(dir, "a"), "the third password", "", "")
		return err == nil
	})

	// A friend who wasn't chosen has nothing to give, and an end is an end.
	if h.AskRescuer(t.Context(), ann, string(boxID(cat))) == nil {
		t.Error("asked somebody who wasn't chosen")
	}
	check(t, a.Remove(bobID))
	if slices.ContainsFunc(must(h.Rescuers(ann)), func(r box.Rescuer) bool { return r.ID == bobID }) {
		t.Error("someone who is no friend any more can still help")
	}
}

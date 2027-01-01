//go:build attacktest

package tests

import (
	"path/filepath"
	"testing"

	"github.com/bclml/ownbook/src/share"
)

// Until the adult approves, a young person's new friend gets nothing.
func TestAdultApprovesFriends(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	h := openHouse(t, filepath.Join(dir, "home"))
	in := func(name string) string { return filepath.Join(dir, name) }
	adult, _, err := h.Add("Ana", in("ana"), "ana's password", "")
	check(t, err)
	kid, _, err := h.Add("Kim", in("kim"), "kim's password", must(h.JoinCode(adult, true)))
	check(t, err)
	mate, _, err := h.Add("Ben", in("ben"), "ben's password", must(h.JoinCode(adult, false)))
	check(t, err)
	check(t, h.SignIn(adult, "ana's password"))
	check(t, h.SignIn(kid, "kim's password"))
	check(t, h.SignIn(mate, "ben's password"))
	kim, all := must(h.Box(kid)), share.Switches{}
	for _, f := range share.All() {
		all[f] = true
	}
	must(kim.Talk().Publish("for my friends", nil, nil))

	friend, _ := newBox(t, "Fay")
	stranger, _ := newBox(t, "Sam")
	defer friend.Close()
	defer stranger.Close()
	check(t, friend.Accept(must(kim.Join(must(friend.Invite(all)), all))))
	check(t, kim.Accept(must(stranger.Join(must(kim.Invite(all)), all))))
	waiting := must(h.Waiting(adult))
	if len(waiting) != 2 || len(must(kim.Friends())) != 0 || waiting[0].YoungName != "Kim" || waiting[0].Name != "Fay" {
		t.Fatalf("%+v", waiting)
	}
	if len(must(h.Waiting(mate))) != 0 {
		t.Error("someone else sees who is waiting")
	}
	for _, who := range []string{mate, kid} {
		if h.Answer(who, kid, waiting[0].ID, true) == nil || h.GrownUp(who, kid) == nil {
			t.Error("someone else could approve")
		}
	}
	check(t, h.Answer(adult, kid, waiting[1].ID, false))
	check(t, h.Answer(adult, kid, waiting[0].ID, true))
	until(t, "the approved friend to see the post", func() bool { return len(friend.Talk().Feed()) == 1 })
	if len(stranger.Talk().Feed()) != 0 || len(must(kim.Friends())) != 1 {
		t.Error("the one who was turned away got in")
	}
	if h.MoveOut(t.Context(), adult, "ana's password", in("out")) == nil {
		t.Error("the adult left without handing over")
	}
	check(t, h.GrownUp(adult, kid))
	check(t, kim.Accept(must(stranger.Join(must(kim.Invite(all)), all))))
	if len(must(kim.Friends())) != 2 {
		t.Error("still waiting after the approvals ended")
	}
}

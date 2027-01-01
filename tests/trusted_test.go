//go:build attacktest

package tests

import (
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"testing"
	"time"

	"github.com/bclml/ownbook/src/box"
	"github.com/bclml/ownbook/src/home"
	"github.com/bclml/ownbook/src/recovery"
	"github.com/bclml/ownbook/src/talk"
)

// codedBox also gives the printed code, and has a backup drive.
func codedBox(t *testing.T, name string) (*box.Box, home.Home, string) {
	t.Helper()
	dir := t.TempDir()
	h := must(home.At(filepath.Join(dir, "home")))
	code := must(h.Setup(name, filepath.Join(dir, "store")))
	b := startBox(t, h, freePort(t))
	check(t, b.SetPlan(box.BackupPlan{Store: filepath.Join(dir, "store")}))
	return b, h, code.String()
}

// Two of three friends bring an identity back. One alone learns nothing.
func TestTrustedFriendsBringBackAnIdentity(t *testing.T) {
	t.Parallel()
	ann, _, code := codedBox(t, "Ann")
	me := boxID(ann)
	friends := map[string]*box.Box{}
	ids := []string{}
	for _, name := range []string{"Bob", "Cat", "Dan"} {
		f, _ := newBox(t, name)
		defer f.Close()
		makeFriends(t, ann, f)
		friends[name] = f
		ids = append(ids, string(boxID(f)))
	}
	if ann.SetTrusted(wrongCode(code), slices.Clone(ids)) == nil {
		t.Error("a wrong printed code was accepted")
	}
	check(t, ann.SetTrusted(code, slices.Clone(ids)))
	until(t, "all three to have their share", func() bool {
		s := ann.Safety().Trusted
		return len(s) == 3 && !slices.ContainsFunc(s, func(f box.TrustedFriend) bool { return !f.Ready })
	})
	check(t, ann.Close()) // the box is gone

	key, ask, err := recovery.NewAsk()
	check(t, err)
	one := must(friends["Bob"].HelpRecover(string(me), ask))
	if _, got, err := box.OpenHelp(key, []string{one}); err != nil || got != nil {
		t.Fatal("one friend was enough:", err)
	}
	if _, got, _ := box.OpenHelp(key, []string{one, one}); got != nil {
		t.Fatal("the same friend twice was enough")
	}
	two := must(friends["Dan"].HelpRecover(string(me), ask))
	names, got, err := box.OpenHelp(key, []string{one, two})
	check(t, err)
	if got == nil || len(names) != 2 || talk.PersonID(must(got.Identity.Contact().Fingerprint())) != me || len(got.Lists) != 2 {
		t.Fatalf("%v %+v", names, got)
	}
	other, _, _ := recovery.NewAsk()
	if _, got, _ := box.OpenHelp(other, []string{one, two}); got != nil {
		t.Error("the answers open for someone else")
	}
	if _, err := friends["Bob"].HelpRecover(string(boxID(friends["Bob"])), ask); err == nil {
		t.Error("answered for someone who isn't a friend")
	}
}

func wrongCode(code string) string { return must(recovery.NewCode()).String()[:len(code)] }

// After a theft, friends trust only the new identity, and the old one is out.
func TestStolenIdentityIsReplaced(t *testing.T) {
	t.Parallel()
	ann, home1, code := codedBox(t, "Ann")
	bob, bobHome := newBox(t, "Bob")
	defer func() { bob.Close() }()
	makeFriends(t, ann, bob)
	chat(t, ann, bob, "before the theft")
	old := boxID(ann)
	if _, err := ann.BeginReplacing(wrongCode(code)); err == nil {
		t.Fatal("a wrong printed code was accepted")
	}
	next := must(ann.BeginReplacing(code))
	if next == code || !regexp.MustCompile(`^([0-9A-Z]{4}-)+[0-9A-Z]{4}$`).MatchString(next) {
		t.Fatal("no new code:", next)
	}
	until(t, "the friend to know", func() bool { r := ann.Safety().Replacing; return r != nil && r.Told == 1 })
	check(t, ann.Close())
	check(t, box.FinishReplacing(home1, "a long password"))
	home1 = must(home1.Unlock("a long password"))
	ann = startBox(t, home1, freePort(t))
	defer ann.Close()
	if boxID(ann) == old {
		t.Fatal("still the old identity")
	}
	chat(t, ann, bob, "with the new identity")
	chat(t, bob, ann, "welcome back")
	f := must(bob.Friends())
	if len(f) != 1 || f[0].ID == string(old) {
		t.Fatalf("%+v", f)
	}
	// The earlier conversation stays one conversation. A house starts the box
	// again by itself for this.
	check(t, bob.Close())
	bob = startBox(t, bobHome, freePort(t))
	if !slices.ContainsFunc(bob.Talk().Messages(talk.Chat), func(m talk.Message) bool { return m.Body == "before the theft" && m.From == boxID(ann) }) {
		t.Error("the earlier messages are no longer theirs")
	}
}

// A friend whose box is off must not hold up what goes to the others.
func TestAnAbsentFriendHoldsUpNobody(t *testing.T) {
	t.Parallel()
	ann, _ := newBox(t, "Ann")
	defer ann.Close()
	bob, _ := newBox(t, "Bob")
	cat, _ := newBox(t, "Cat")
	defer cat.Close()
	makeFriends(t, ann, bob)
	makeFriends(t, ann, cat)
	chat(t, ann, bob, "hello Bob")
	chat(t, ann, cat, "hello Cat")
	check(t, bob.Close())
	must(ann.Talk().Send(talk.Chat, []talk.PersonID{boxID(bob)}, "", "are you there?"))
	time.Sleep(time.Second) // now it is waiting for Bob
	for i := range 4 {
		start := time.Now()
		chat(t, ann, cat, fmt.Sprint("quick ", i))
		if took := time.Since(start); took > 4*time.Second {
			t.Error("a message took", took)
		}
	}
}

// Bob's box is off when Ann writes, and Ann's is off when Bob is back. A friend
// of both keeps the message, and can't read it.
func TestMessagesWaitAtAFriend(t *testing.T) {
	t.Parallel()
	ann, _ := newBox(t, "Ann")
	bob, bobHome := newBox(t, "Bob")
	cat, catHome := newBox(t, "Cat")
	defer func() { cat.Close() }()
	makeFriends(t, ann, bob)
	makeFriends(t, ann, cat)
	makeFriends(t, bob, cat)
	chat(t, ann, bob, "first")
	until(t, "a first pick-up", func() bool {
		found, _ := filepath.Glob(catHome.Path(home.SettingsFile))
		return len(found) == 1 && len(must(bob.Friends())) == 2
	})
	time.Sleep(2 * time.Second) // Bob's box tells Cat's what it may pick up
	check(t, bob.Close())
	must(ann.Talk().Send(talk.Chat, []talk.PersonID{boxID(bob)}, "", "the secret plan"))
	var held []string
	until(t, "the message to wait at Cat's", func() bool {
		held, _ = filepath.Glob(filepath.Join(catHome.Path("held"), "*", "*"))
		return len(held) == 1
	})
	check(t, ann.Close())
	bob = startBox(t, bobHome, freePort(t))
	defer bob.Close()
	until(t, "the message", func() bool {
		return slices.ContainsFunc(bob.Talk().Messages(talk.Chat), func(m talk.Message) bool { return m.Body == "the secret plan" && m.From == boxID(ann) })
	})
	eventually(t, "Cat to let go of it", func(ctx) error {
		if left, _ := filepath.Glob(filepath.Join(catHome.Path("held"), "*", "*")); len(left) > 0 {
			return errors.New("still there")
		}
		return nil
	})
}

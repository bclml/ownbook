//go:build attacktest

package tests

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/bclml/yourbook/src/identity"
	"github.com/bclml/yourbook/src/share"
	"github.com/bclml/yourbook/src/talk"
)

func pid(p person) talk.PersonID { return talk.PersonID(must(p.contact().Fingerprint())) }

func eventually(t *testing.T, what string, try func(context.Context) error) {
	t.Helper()
	var err error
	for deadline := time.Now().Add(40 * time.Second); time.Now().Before(deadline); time.Sleep(200 * time.Millisecond) {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		err = try(ctx)
		cancel()
		if err == nil {
			return
		}
	}
	t.Fatalf("%s: %v", what, err)
}

func TestFeedGroupChatAndMail(t *testing.T) {
	t.Parallel()
	w, dir := newWorld(t, true), t.TempDir()
	people := []person{}
	talks := []*talk.Service{}
	for _, name := range []string{"alice", "bob", "carol"} {
		p := w.box(must(identity.New(name)), nil)
		s := must(talk.Open(p.node, filepath.Join(dir, name), testLock, nil, nil))
		t.Cleanup(func() { s.Close() })
		people, talks = append(people, p), append(talks, s)
	}
	alice, bob, carol := people[0], people[1], people[2]
	befriend(t, alice, bob, everything, everything)
	befriend(t, alice, carol, share.Switches{share.Messages: true}, everything) // no feed for Carol
	befriend(t, bob, carol, everything, everything)

	must(talks[0].Publish("hello feed", nil, nil))
	eventually(t, "bob's feed", talks[1].Refresh)
	if feed := talks[1].Feed(); len(feed) != 1 || feed[0].Author != pid(alice) || feed[0].Body != "hello feed" {
		t.Fatalf("bob's feed: %+v", feed)
	}
	ctx, cancel := context.WithTimeout(context.Background(), blocked)
	defer cancel()
	talks[2].Refresh(ctx)
	if feed := talks[2].Feed(); len(feed) != 0 {
		t.Fatalf("carol sees a feed she was not given: %+v", feed)
	}

	group := []talk.PersonID{pid(bob), pid(carol)}
	must(talks[0].Send(talk.Chat, group, "", "hi both"))
	must(talks[0].Send(talk.Mail, group, "Dinner", "A longer letter."))
	eventually(t, "group delivery", talks[0].Deliver)
	for i, s := range talks[1:] {
		chat, mail := s.Messages(talk.Chat), s.Messages(talk.Mail)
		if len(chat) != 1 || chat[0].From != pid(alice) || len(chat[0].Participants()) != 3 {
			t.Fatalf("person %d chat: %+v", i, chat)
		}
		if len(mail) != 1 || mail[0].Subject != "Dinner" {
			t.Fatalf("person %d mail: %+v", i, mail)
		}
	}
	if _, err := talks[0].Send(talk.Chat, []talk.PersonID{"stranger"}, "", "hi"); err == nil {
		t.Fatal("wrote to someone who is not a friend")
	}
}

// Messages written while a friend's box is off arrive once, in order, after it
// returns, even if the sender's program was restarted in between.
func TestMessagesWaitForABoxThatIsOff(t *testing.T) {
	t.Parallel()
	w, dir := newWorld(t, true), t.TempDir()
	alice := w.box(must(identity.New("alice")), nil)
	bob := w.box(must(identity.New("bob")), nil)
	befriend(t, alice, bob, everything, everything)
	check(t, bob.node.Close())

	from := must(talk.Open(alice.node, filepath.Join(dir, "alice"), testLock, nil, nil))
	must(from.Send(talk.Chat, []talk.PersonID{pid(bob)}, "", "one"))
	must(from.Send(talk.Chat, []talk.PersonID{pid(bob)}, "", "two"))
	ctx, cancel := context.WithTimeout(context.Background(), blocked)
	defer cancel()
	if from.Deliver(ctx) == nil || from.Waiting() != 2 {
		t.Fatal("messages to a box that is off should stay queued")
	}
	check(t, from.Close())
	check(t, alice.node.Close())

	alice, bob = w.box(alice.id, nil), w.box(bob.id, nil)
	befriend(t, alice, bob, everything, everything)
	from = must(talk.Open(alice.node, filepath.Join(dir, "alice"), testLock, nil, nil))
	defer from.Close()
	to := must(talk.Open(bob.node, filepath.Join(dir, "bob"), testLock, nil, nil))
	defer to.Close()
	eventually(t, "late delivery", from.Deliver)
	check(t, from.Deliver(context.Background()))
	got := to.Messages(talk.Chat)
	if len(got) != 2 || got[0].Body != "one" || got[1].Body != "two" || from.Waiting() != 0 {
		t.Fatalf("got %+v, %d waiting", got, from.Waiting())
	}
}

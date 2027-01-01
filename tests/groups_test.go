//go:build attacktest

package tests

import (
	"bytes"
	"slices"
	"testing"
	"time"

	"github.com/bclml/yourbook/src/box"
	"github.com/bclml/yourbook/src/share"
	"github.com/bclml/yourbook/src/talk"
)

var allOfIt = func() share.Switches {
	s := share.Switches{}
	for _, f := range share.All() {
		s[f] = true
	}
	return s
}()

func makeFriends(t *testing.T, a, b *box.Box) {
	t.Helper()
	check(t, a.Accept(must(b.Join(must(a.Invite(allOfIt)), allOfIt))))
}

// hears waits until someone in a room hears this sound.
func hears(t *testing.T, who *box.Box, sound string, speak func()) {
	t.Helper()
	v, err := who.Visit()
	check(t, err)
	deadline := time.After(20 * time.Second)
	tick := time.NewTicker(50 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case piece, ok := <-v.Hear():
			if !ok {
				t.Fatal("the room ended")
			}
			if bytes.HasSuffix(piece, []byte(sound)) {
				return
			}
		case <-tick.C:
			speak()
		case <-deadline:
			t.Fatal("nobody heard", sound)
		}
	}
}

func lines(b *box.Box, group string) (out []string) {
	for _, g := range b.Groups().Groups() {
		if g.ID == group {
			for _, l := range g.Lines {
				out = append(out, l.Body)
			}
		}
	}
	return out
}

// A group for playing together: text channels, a voice room, and someone who is
// put out of it.
func TestGroupWithTextAndVoice(t *testing.T) {
	t.Parallel()
	ann, _ := newBox(t, "Ann")
	bob, _ := newBox(t, "Bob")
	cat, _ := newBox(t, "Cat")
	eve, _ := newBox(t, "Eve")
	for _, b := range []*box.Box{ann, bob, cat, eve} {
		defer b.Close()
	}
	makeFriends(t, ann, bob)
	makeFriends(t, ann, cat)
	makeFriends(t, ann, eve)
	makeFriends(t, bob, cat)

	g := must(ann.Groups().Create("Raiders"))
	check(t, ann.Groups().Invite(g.ID, []talk.PersonID{boxID(bob), boxID(cat)}))
	check(t, ann.Groups().AddChannel(g.ID, "Lobby", true))
	in := func(b *box.Box) bool {
		return slices.ContainsFunc(b.Groups().Groups(), func(v groupsView) bool { return v.ID == g.ID && len(v.Members) == 3 && !v.Gone })
	}
	until(t, "the group to arrive", func() bool { return in(bob) && in(cat) })
	text, voice := "", ""
	for _, v := range bob.Groups().Groups() {
		for _, c := range v.Channels {
			if c.Voice {
				voice = c.ID
			} else {
				text = c.ID
			}
		}
	}
	if text == "" || voice == "" {
		t.Fatalf("%+v", bob.Groups().Groups())
	}
	check(t, bob.Groups().Say(g.ID, text, "ready?"))
	until(t, "the line", func() bool {
		return slices.Contains(lines(ann, g.ID), "ready?") && slices.Contains(lines(cat, g.ID), "ready?")
	})
	if len(eve.Groups().Groups()) != 0 {
		t.Error("someone outside sees the group")
	}
	if bob.Groups().Expel(g.ID, boxID(cat)) == nil {
		t.Error("a member could put another one out")
	}

	// Everyone in the room hears the others, whoever's box the room is on.
	for _, b := range []*box.Box{ann, bob, cat} {
		check(t, b.EnterRoom(g.ID, voice))
	}
	say := func(b *box.Box, sound string) func() {
		return func() { must(b.Visit()).Say([]byte(sound)) }
	}
	hears(t, cat, "from bob", say(bob, "from bob"))
	hears(t, ann, "from cat", say(cat, "from cat"))
	hears(t, bob, "from ann", say(ann, "from ann"))
	if eve.EnterRoom(g.ID, voice) == nil {
		t.Error("a stranger entered the room")
	}

	check(t, ann.Groups().Expel(g.ID, boxID(cat)))
	until(t, "the group to go", func() bool { return !in(cat) && len(lines(cat, g.ID)) >= 0 && gone(cat, g.ID) })
	cat.LeaveRoom()
	if cat.EnterRoom(g.ID, voice) == nil {
		t.Error("someone who was put out came back in")
	}
	check(t, bob.Groups().Say(g.ID, text, "without cat"))
	until(t, "the next line", func() bool { return slices.Contains(lines(ann, g.ID), "without cat") })
	if slices.Contains(lines(cat, g.ID), "without cat") {
		t.Error("someone who was put out still reads along")
	}
}

func gone(b *box.Box, group string) bool {
	return !slices.ContainsFunc(b.Groups().Groups(), func(v groupsView) bool { return v.ID == group && !v.Gone })
}

// A call rings at the friend's, both hear each other, and it needs its switch.
func TestCalls(t *testing.T) {
	t.Parallel()
	ann, _ := newBox(t, "Ann")
	bob, _ := newBox(t, "Bob")
	dan, _ := newBox(t, "Dan")
	defer ann.Close()
	defer bob.Close()
	defer dan.Close()
	makeFriends(t, ann, bob)
	check(t, ann.Accept(must(dan.Join(must(ann.Invite(everything)), everything)))) // without calls

	room := ""
	eventually(t, "ringing", func(_ ctx) (err error) { room, err = ann.Voice().Ring(boxID(bob)); return err })
	until(t, "the phone to ring", func() bool { return len(bob.Voice().Ringing()) == 1 })
	check(t, ann.EnterRoom("", room))
	check(t, bob.EnterRoom("", bob.Voice().Ringing()[0].Room))
	hears(t, bob, "hello", func() { must(ann.Visit()).Say([]byte("hello")) })
	hears(t, ann, "hi", func() { must(bob.Visit()).Say([]byte("hi")) })
	if len(bob.Voice().Ringing()) != 0 {
		t.Error("still ringing after answering")
	}
	ann.LeaveRoom()
	bob.LeaveRoom()
	if _, err := ann.Voice().Ring(boxID(dan)); err == nil {
		t.Error("could call without the switch")
	}
	if dan.EnterRoom("", room) == nil {
		t.Error("someone else entered the call")
	}
}

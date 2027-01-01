package phone

import (
	"bytes"
	"cmp"
	"encoding/binary"
	"errors"
	"math"
	"os"
	"slices"
	"strings"
	"time"
)

// This is what happens to a caller besides talking: the menu, ringing the right
// people, being put through, and leaving a message.

// reach rings people, all at once, and gives the first who answers. Nobody does
// if it is nil. With a tone the caller hears that it rings, which the phone
// company does itself until someone answers.
func (c *call) reach(people []*Service, wait time.Duration, tone bool) *Service {
	c.mu.Lock()
	c.live.State, c.live.Since, c.live.In = "ringing", time.Now(), true
	c.mu.Unlock()
	for len(c.take)+len(c.refuse) > 0 { // from before
		select {
		case <-c.take:
		case <-c.refuse:
		}
	}
	ringing := []*Service{}
	for _, s := range people {
		if s != nil && !slices.Contains(ringing, s) && s.attach(c) {
			ringing = append(ringing, s)
		}
	}
	rung := slices.Clone(ringing)
	var who *Service
	end, tick, began := time.NewTimer(wait), time.NewTicker(20*time.Millisecond), time.Now()
	defer end.Stop()
	defer tick.Stop()
wait:
	for len(ringing) > 0 {
		select {
		case s := <-c.take:
			if slices.Contains(ringing, s) {
				who = s
				break wait
			}
		case s := <-c.refuse:
			s.detach(c)
			ringing = slices.DeleteFunc(ringing, func(o *Service) bool { return o == s })
		case <-end.C:
			break wait
		case <-c.ctx.Done():
			break wait
		case <-tick.C:
			if tone {
				c.far.say(ringTone(time.Since(began)))
			}
		case _, ok := <-c.far.heard():
			if !ok {
				c.end()
				break wait
			}
		case <-c.far.pressed():
		}
	}
	for _, s := range ringing {
		if s != who {
			s.detach(c)
		}
	}
	// Everyone sees that they missed a call, but not twice: with a single
	// person, the message that follows says so already.
	if who == nil && (len(rung) > 1 || c.ctx.Err() != nil) {
		for _, s := range rung {
			s.note(c, 0, nil)
		}
	}
	return who
}

// ringTone is what North American phones play: two seconds of every six.
func ringTone(at time.Duration) []byte {
	out := make([]byte, 0, 2*Samples)
	n := int(at/(20*time.Millisecond)) * Samples
	for i := range Samples {
		v := 0.0
		if (n+i)%(6*8000) < 2*8000 {
			t := 2 * math.Pi * float64(n+i) / 8000
			v = 2500 * (math.Sin(440*t) + math.Sin(480*t))
		}
		out = binary.LittleEndian.AppendUint16(out, uint16(int16(v)))
	}
	return out
}

// talk lets someone talk until the call ends, and everyone they put it through
// to after them.
func (c *call) talk(who *Service) {
	for {
		start := time.Now()
		if c.trunk != nil || c.look().In {
			c.is("talking")
		}
		to := c.carry(c.ctx)
		who.note(c, time.Since(start), nil)
		who.detach(c)
		if to == nil {
			return
		}
		c.about("From " + who.name())
		next := c.reach([]*Service{to}, 25*time.Second, true)
		if next == nil && c.ctx.Err() == nil { // back to who tried
			c.about(to.name() + " didn't answer")
			next = c.reach([]*Service{who}, 25*time.Second, true)
		}
		if next == nil {
			if c.ctx.Err() == nil {
				c.voicemail(to, "")
			}
			return
		}
		who = next
	}
}

func (c *call) about(text string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.live.About = text
}

// name is what this person is called on the box.
func (s *Service) name() string {
	s.mu.Lock()
	d, me := s.desk, s.me
	s.mu.Unlock()
	p, _ := d.at(me)
	return cmp.Or(p.Name, "them")
}

// PutThrough gives the call to someone else on the box. It rings back if they
// don't answer.
func (s *Service) PutThrough(id, who string) error {
	c := s.current(id)
	if c == nil || c.look().State != "talking" {
		return errOver
	}
	s.mu.Lock()
	d := s.desk
	s.mu.Unlock()
	p, to := d.at(who)
	if p.ID == "" || to == s {
		return errors.New("choose who to put them through to")
	}
	if to == nil {
		return errors.New(p.Name + " has to sign in on the box first")
	}
	if to.Live() != nil {
		return errors.New(p.Name + " is in another call")
	}
	select {
	case c.move <- to:
	default:
	}
	return nil
}

// play lets the caller hear something. It ends early if they press a key, and
// isn't ok if they hung up.
func (c *call) play(samples []byte) (key byte, ok bool) {
	return c.send(samples, c.far.pressed())
}

func (c *call) send(samples []byte, keys <-chan byte) (key byte, ok bool) {
	r, tick := bytes.NewReader(samples), time.NewTicker(20*time.Millisecond)
	defer tick.Stop()
	for r.Len() > 0 {
		select {
		case <-c.ctx.Done():
			return 0, false
		case <-tick.C:
			piece := make([]byte, 2*Samples)
			_, _ = r.Read(piece) // silence after the end
			c.far.say(piece)
			if c.far.silent() > tooQuiet {
				return 0, false
			}
		case k := <-keys:
			return k, true
		case _, heard := <-c.far.heard():
			if !heard {
				return 0, false
			}
		}
	}
	return 0, true
}

// pause keeps the line open while something takes its time. A key that is
// pressed meanwhile waits for whoever listens next.
func pause[T any](c *call, work func() T) (out T, ok bool) {
	done := make(chan T, 1)
	c.s.work.Go(func() { done <- work() })
	for {
		select {
		case out = <-done:
			return out, true
		default:
			if _, ok := c.send(make([]byte, 2*Samples), nil); !ok {
				return out, false
			}
		}
	}
}

// tell says something to the caller, in the computer's voice.
func (c *call) tell(text string) (key byte, ok bool) {
	c.s.mu.Lock()
	d := c.s.desk
	c.s.mu.Unlock()
	sound, ok := pause(c, func() []byte {
		s, err := d.speak(c.ctx, text)
		if err != nil {
			c.s.trouble(err)
		}
		return s
	})
	if !ok {
		return 0, false
	}
	return c.play(sound)
}

func (s *Service) trouble(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.problem = err.Error()
}

// key waits for one.
func (c *call) key(wait time.Duration) (byte, bool) {
	return c.play(make([]byte, int(wait/time.Millisecond)*16))
}

// front greets a caller before anyone rings.
func (c *call) front(m Menu) {
	if _, ok := c.play(make([]byte, 8000)); !ok { // the first moment of a call is often lost
		c.s.note(c, 0, nil)
		return
	}
	if !m.open(time.Now()) {
		c.voicemail(c.s, cmp.Or(m.Away, "Nobody is here at the moment.")+" Please leave a message after the tone.")
		return
	}
	if m.Way == "assistant" {
		c.assist(m)
		return
	}
	text := cmp.Or(m.Hello, "Hello.")
	for _, k := range m.Keys {
		switch k.Do {
		case "ring", "say":
			text += " For " + k.title() + ", press " + k.Key + "."
		case "message":
			text += " To leave a message, press " + k.Key + "."
		}
	}
	for range 3 {
		key, ok := c.tell(text)
		if ok && key == 0 {
			key, ok = c.key(6 * time.Second)
		}
		if !ok {
			c.s.note(c, 0, nil)
			return
		}
		if key != 0 && c.choose(m, key) {
			return
		}
	}
	c.voicemail(c.s, "Please leave a message after the tone.")
}

// title is what a key is for. What a "say" key says can be long, so its first
// part, up to a colon, names it: "opening hours: we are open from nine".
func (k Key) title() string {
	if k.Do == "say" {
		name, _, _ := strings.Cut(k.Say, ":")
		return strings.TrimSpace(name)
	}
	return k.Say
}

// choose does what a key is for. It reports whether the call is done with.
func (c *call) choose(m Menu, key byte) bool {
	// Extensions can be entered at any time. They are longer than one key.
	pressed := string(key)
	people := adults(c.s.Extensions())
	longer := func() bool {
		return slices.ContainsFunc(people, func(p Person) bool { return len(p.Extension) > len(pressed) && strings.HasPrefix(p.Extension, pressed) })
	}
	for longer() {
		next, ok := c.key(1500 * time.Millisecond)
		if !ok {
			c.s.note(c, 0, nil)
			return true
		}
		if next == 0 {
			break
		}
		pressed += string(next)
	}
	for _, p := range people {
		if p.Extension == pressed {
			c.put([]string{p.ID}, p.Name)
			return true
		}
	}
	at := slices.IndexFunc(m.Keys, func(k Key) bool { return k.Key == pressed[:1] })
	if at < 0 || len(pressed) > 1 {
		return c.answer(m, "Sorry, that is not one of the choices.")
	}
	switch k := m.Keys[at]; k.Do {
	case "ring":
		c.put(k.To, k.Say)
	case "message":
		c.voicemail(c.s, "Please leave a message after the tone.")
	default:
		_, what, found := strings.Cut(k.Say, ":")
		if !found {
			what = k.Say
		}
		return c.answer(m, what)
	}
	return true
}

// answer says something from the menu. A caller who knows what they want can
// press the next key right away.
func (c *call) answer(m Menu, text string) bool {
	key, ok := c.tell(text)
	if !ok {
		c.s.note(c, 0, nil)
		return true
	}
	return key != 0 && c.choose(m, key)
}

// put rings people for a caller who is on the line already.
func (c *call) put(ids []string, name string) {
	c.s.mu.Lock()
	d := c.s.desk
	c.s.mu.Unlock()
	lines := []*Service{}
	for _, id := range ids {
		if _, s := d.at(id); s != nil {
			lines = append(lines, s)
		}
	}
	wait := cmp.Or(c.s.wait(), 25*time.Second)
	if who := c.reach(lines, wait, true); who != nil {
		c.talk(who)
		return
	}
	if c.ctx.Err() != nil {
		return // those who were called have it in their lists
	}
	// A message for one person goes to them, and one for several to whose line
	// it is.
	to := c.s
	if len(lines) == 1 {
		to = lines[0]
	}
	c.voicemail(to, "Sorry, "+name+" can't take your call right now. Please leave a message after the tone.")
}

// voicemail plays the greeting and a beep, and records. It gives the message to
// one person.
func (c *call) voicemail(to *Service, text string) {
	c.is("voicemail")
	var record []byte
	defer func() {
		to.detach(c)
		to.note(c, 0, record)
	}()
	// Whose voicemail it is sees it, unless they are in another call.
	to.attach(c)
	hello, err := to.lock.Read(to.greeting(), voiceLabel)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		to.trouble(err)
	}
	if text != "" || len(hello) == 0 && to.hasVoice() {
		if _, ok := c.tell(cmp.Or(text, to.name()+" can't answer right now. Please leave a message after the tone.")); !ok {
			return
		}
		hello = nil
	}
	if _, ok := c.play(append(append(make([]byte, 8000), hello...), beep()...)); !ok {
		return
	}
	record = c.record(maxRecord, 0)
}

func (s *Service) hasVoice() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.desk != nil && s.desk.Speak != nil
}

// record keeps what the caller says, until they hang up or press a key. With
// quiet it also ends when they have finished speaking.
func (c *call) record(longest, quiet time.Duration) (out []byte) {
	end, tick := time.NewTimer(longest), time.NewTicker(20*time.Millisecond)
	defer end.Stop()
	defer tick.Stop()
	began, spoke := time.Now(), time.Time{}
	nothing := make([]byte, 2*Samples)
	for {
		select {
		case <-c.ctx.Done():
			return out
		case <-end.C:
			return out
		case <-c.far.pressed():
			return out
		case <-tick.C:
			c.far.say(nothing)
			if c.far.silent() > tooQuiet {
				return out
			}
			if quiet > 0 && (!spoke.IsZero() && time.Since(spoke) > quiet || spoke.IsZero() && time.Since(began) > 7*time.Second) {
				if spoke.IsZero() {
					return nil
				}
				return out
			}
		case sound, ok := <-c.far.heard():
			if !ok {
				return out
			}
			if out = append(out, sound...); loud(sound) {
				spoke = time.Now()
			}
		}
	}
}

// loud tells speech from the noise of a phone line.
func loud(sound []byte) bool {
	sum := 0
	for i := 0; i+1 < len(sound); i += 2 {
		v := int(int16(binary.LittleEndian.Uint16(sound[i:])))
		sum += max(v, -v)
	}
	return len(sound) > 1 && sum/(len(sound)/2) > 350
}

func beep() []byte {
	out := []byte{}
	for i := range 3200 {
		out = binary.LittleEndian.AppendUint16(out, uint16(int16(8000*math.Sin(2*math.Pi*1000*float64(i)/8000))))
	}
	return out
}

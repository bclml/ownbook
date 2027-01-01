package meshcore

import (
	"bytes"
	"cmp"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/bclml/yourbook/src/store"
)

const (
	fileLabel = "ownbook meshcore"
	// MaxText is in bytes. With more, the packet wouldn't fit through the USB
	// cable of a companion radio.
	MaxText     = 140
	maxTries    = 4 // two along the known path, then to everyone
	maxContacts = 400
	maxLines    = 2000
	maxChannels = 12
	helloEvery  = 47 * time.Hour  // like MeshCore's own repeaters, not to fill the air
	helloWait   = 2 * time.Minute // between two that a person asks for
	keepTrying  = 24 * time.Hour
)

// A line's states.
const (
	Waiting   = "waiting"   // for a radio, or for its turn
	Sent      = "sent"      // on the air; channels never get further
	Delivered = "delivered" // they have it
	Lost      = "lost"
)

// Contact is someone this node heard an introduction of.
type Contact struct {
	ID      string    `json:"id"` // their public key
	Name    string    `json:"name"`
	Heard   time.Time `json:"heard"`
	Advert  uint32    `json:"advert"` // the time in their newest introduction
	PathLen byte      `json:"pathLen"`
	Path    []byte    `json:"path,omitempty"`
	Blocked bool      `json:"blocked,omitempty"`
	key     []byte
	secret  []byte
}

// Line is one message.
type Line struct {
	ID    string    `json:"id"`
	Chat  string    `json:"chat"` // a contact's ID or a channel's name
	From  string    `json:"from,omitempty"`
	Mine  bool      `json:"mine,omitempty"`
	Text  string    `json:"text"`
	At    time.Time `json:"at"`
	Stamp uint32    `json:"stamp"` // the time as it was in the packet
	State string    `json:"state,omitempty"`
	Tries int       `json:"tries,omitempty"`
}

type nodeState struct {
	Seed     []byte     `json:"seed"`
	Name     string     `json:"name"`
	Contacts []*Contact `json:"contacts"`
	Channels []Channel  `json:"channels"` // besides Public
	Lines    []*Line    `json:"lines"`
	Seen     time.Time  `json:"seen"`  // when the person last looked
	Stamp    uint32     `json:"stamp"` // the last one used
	Hello    time.Time  `json:"hello"` // the last introduction
}

// Node is one person on the air.
type Node struct {
	path  string
	lock  store.Lock
	young bool

	mu    sync.Mutex
	state nodeState
	hub   *Hub
	dirty bool
	// acks are what others answer, by what was sent.
	acks map[[4]byte]string
	// until is when to stop waiting for an answer, by line.
	until map[string]time.Time
	flown map[string]bool // lines that wait in the hub now
}

// OpenNode reads a person's node. They aren't on the air until they pick a
// name. Young people only reach others on the same box, as strangers can write
// to anyone they hear.
func OpenNode(path string, lock store.Lock, young bool) (*Node, error) {
	n := &Node{path: path, lock: lock, young: young, acks: map[[4]byte]string{}, until: map[string]time.Time{}, flown: map[string]bool{}}
	data, err := lock.Read(path, fileLabel)
	if errors.Is(err, fs.ErrNotExist) {
		return n, nil
	}
	if err == nil {
		err = json.Unmarshal(data, &n.state)
	}
	if err != nil {
		return nil, err
	}
	n.state.Contacts = slices.DeleteFunc(n.state.Contacts, func(c *Contact) bool { return !n.know(c) })
	for _, l := range n.state.Lines {
		if l.Mine && l.State == Sent && n.contact(l.Chat) != nil {
			l.State = Waiting // no answer came before the box stopped
		}
	}
	return n, nil
}

// know fills in what isn't kept in the file.
func (n *Node) know(c *Contact) bool {
	var err error
	if c.key, err = hex.DecodeString(c.ID); err == nil {
		c.secret, err = sharedWith(n.state.Seed, c.key)
	}
	return err == nil
}

// save needs n.mu, like everything below that doesn't take it.
func (n *Node) save() error {
	data, err := json.Marshal(n.state)
	if err == nil {
		err = n.lock.Write(n.path, fileLabel, data)
	}
	n.dirty = err != nil
	return err
}

// Close leaves the air.
func (n *Node) Close() error {
	n.mu.Lock()
	hub := n.hub
	n.mu.Unlock()
	if hub != nil {
		hub.Leave(n)
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.dirty {
		return n.save()
	}
	return nil
}

func (n *Node) public() []byte { return publicOf(n.state.Seed) }

func (n *Node) contact(id string) *Contact {
	for _, c := range n.state.Contacts {
		if c.ID == id {
			return c
		}
	}
	return nil
}

func (n *Node) channels() []Channel { return append([]Channel{public}, n.state.Channels...) }

func (n *Node) channel(name string) *Channel {
	for _, c := range n.channels() {
		if c.Name == name {
			return &c
		}
	}
	return nil
}

// stamp is the time, but never the same twice: others take a second message
// with the same time for the first one.
func (n *Node) stamp() uint32 {
	n.state.Stamp = max(n.state.Stamp+1, uint32(time.Now().Unix()))
	return n.state.Stamp
}

// SetName puts the person on the air under a nickname, or changes it.
func (n *Node) SetName(name string) error {
	if name = CleanName(name); name == "" {
		return errors.New("choose a nickname of letters and numbers")
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.hub != nil && !n.hub.free(name, n) {
		return errors.New("someone on this box already has that nickname")
	}
	before := n.state
	if n.state.Seed == nil {
		n.state.Seed = newSeed()
	}
	n.state.Name, n.state.Hello = name, time.Time{} // the next tick says hello
	if err := n.save(); err != nil {
		n.state = before
		return err
	}
	if n.hub != nil {
		n.hub.wakeUp()
	}
	return nil
}

// Hello introduces the person again, for radios that were off.
func (n *Node) Hello() error {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.state.Name == "" {
		return errors.New("choose a nickname first")
	}
	if time.Since(n.state.Hello) < helloWait {
		return errors.New("you just did. Wait two minutes, so that others can use the air too")
	}
	n.state.Hello = time.Time{}
	if n.hub != nil {
		n.hub.wakeUp()
	}
	return nil
}

// Say sends a text to a contact or a channel.
func (n *Node) Say(chat, text string) error {
	if text = strings.TrimSpace(text); text == "" || !utf8.ValidString(text) || strings.ContainsRune(text, 0) {
		return errors.New("write something first")
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	room := MaxText
	if n.state.Name == "" {
		return errors.New("choose a nickname first")
	}
	if c := n.contact(chat); c != nil {
		if c.Blocked {
			return errors.New("you blocked them")
		}
		if n.young && !n.home(c) {
			return errors.New("until an adult changes your account, you can only write to people at home")
		}
	} else if n.channel(chat) == nil {
		return errors.New("they aren't in your list")
	} else if n.young {
		return errors.New("channels are only for adults, as anyone can write there")
	} else {
		room -= len(n.state.Name) + 2
	}
	if len(text) > room {
		return errors.New("that is too long for a radio message")
	}
	l := &Line{ID: newLineID(), Chat: chat, Mine: true, Text: text, At: time.Now().UTC(), Stamp: n.stamp(), State: Waiting}
	n.add(l)
	if err := n.save(); err != nil {
		return err
	}
	if n.hub != nil {
		n.hub.wakeUp()
	}
	return nil
}

func newLineID() string {
	b := make([]byte, 6)
	rand.Read(b)
	return hex.EncodeToString(b)
}

func (n *Node) add(l *Line) {
	n.state.Lines = append(n.state.Lines, l)
	if extra := len(n.state.Lines) - maxLines; extra > 0 {
		n.state.Lines = slices.Delete(n.state.Lines, 0, extra)
	}
}

func (n *Node) line(id string) *Line {
	for _, l := range slices.Backward(n.state.Lines) {
		if l.ID == id {
			return l
		}
	}
	return nil
}

// home tells whether a contact is someone on this box.
func (n *Node) home(c *Contact) bool { return n.hub != nil && n.hub.has(c.key) }

// Block keeps someone from reaching this person, or lets them again.
func (n *Node) Block(id string, on bool) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	c := n.contact(id)
	if c == nil {
		return errors.New("they aren't in your list")
	}
	c.Blocked = on
	return n.save()
}

// Join adds a channel: by its name alone if that starts with #, or with the key
// that someone gave.
func (n *Node) Join(name, key string) error {
	name = strings.TrimSpace(cut(strings.TrimSpace(name), maxName))
	c := Channel{Name: name}
	switch raw, err := hex.DecodeString(strings.TrimSpace(key)); {
	case key != "" && (err != nil || len(raw) != 16 && len(raw) != 32):
		return errors.New("a channel's key is 32 letters and numbers")
	case key != "":
		c.Key = raw
	case strings.HasPrefix(name, "#") && len(name) > 1:
		c = topic(strings.ToLower(name))
	default:
		return errors.New("start the name with #, or add the channel's key")
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.young {
		return errors.New("channels are only for adults, as anyone can write there")
	}
	if c.Name == "" || n.channel(c.Name) != nil {
		return errors.New("you already have a channel with that name")
	}
	if len(n.state.Channels) >= maxChannels {
		return errors.New("leave another channel first")
	}
	n.state.Channels = append(n.state.Channels, c)
	return n.save()
}

// Drop leaves a channel, or forgets a contact, with what was said there.
func (n *Node) Drop(chat string) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.state.Channels = slices.DeleteFunc(n.state.Channels, func(c Channel) bool { return c.Name == chat })
	n.state.Contacts = slices.DeleteFunc(n.state.Contacts, func(c *Contact) bool { return c.ID == chat })
	n.state.Lines = slices.DeleteFunc(n.state.Lines, func(l *Line) bool { return l.Chat == chat })
	return n.save()
}

// Seen notes that the person looked at their messages.
func (n *Node) Seen() error {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.news() == 0 {
		return nil
	}
	n.state.Seen = time.Now().UTC()
	return n.save()
}

// News is how many messages to this person alone they didn't see yet.
func (n *Node) News() int {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.news()
}

func (n *Node) news() int {
	count := 0
	for _, l := range n.state.Lines {
		if !l.Mine && l.At.After(n.state.Seen) && n.contact(l.Chat) != nil {
			count++
		}
	}
	return count
}

// Chat is a contact or a channel, for the page.
type Chat struct {
	ID      string    `json:"id"`
	Name    string    `json:"name"`
	Open    bool      `json:"open,omitempty"` // a channel
	Home    bool      `json:"home,omitempty"` // on this box
	Blocked bool      `json:"blocked,omitempty"`
	Heard   time.Time `json:"heard,omitzero"`
	Last    time.Time `json:"last,omitzero"`
	New     int       `json:"new,omitempty"`
}

// View is all of a person's radio messages.
type View struct {
	Name  string `json:"name"`
	Chats []Chat `json:"chats"`
	Lines []Line `json:"lines"`
	New   int    `json:"new"` // messages to this person alone
	Max   int    `json:"max"`
	Young bool   `json:"young,omitempty"`
}

// View is for the page.
func (n *Node) View() View {
	n.mu.Lock()
	defer n.mu.Unlock()
	out := View{Name: n.state.Name, Chats: []Chat{}, Lines: []Line{}, New: n.news(), Max: MaxText, Young: n.young}
	last, fresh := map[string]time.Time{}, map[string]int{}
	for _, l := range n.state.Lines {
		out.Lines, last[l.Chat] = append(out.Lines, *l), l.At
		if !l.Mine && l.At.After(n.state.Seen) {
			fresh[l.Chat]++
		}
	}
	if !n.young {
		for _, c := range n.channels() {
			out.Chats = append(out.Chats, Chat{ID: c.Name, Name: c.Name, Open: true, Last: last[c.Name], New: fresh[c.Name]})
		}
	}
	people := []Chat{}
	for _, c := range n.state.Contacts {
		if home := n.home(c); home || !n.young {
			people = append(people, Chat{ID: c.ID, Name: c.Name, Home: home, Blocked: c.Blocked, Heard: c.Heard, Last: last[c.ID], New: fresh[c.ID]})
		}
	}
	slices.SortFunc(people, func(a, b Chat) int {
		return cmp.Or(b.Last.Compare(a.Last), cmp.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)))
	})
	out.Chats = append(out.Chats, people...)
	return out
}

// Newest is who wrote last to this person alone, and when, for notifications.
func (n *Node) Newest(after time.Time) (count int, name string, at time.Time) {
	n.mu.Lock()
	defer n.mu.Unlock()
	for _, l := range n.state.Lines {
		if c := n.contact(l.Chat); !l.Mine && c != nil && l.At.After(after) {
			count, name, at = count+1, c.Name, l.At
		}
	}
	return count, name, at
}

// ackOf is what the receiver of a text answers: a proof that they read it.
func ackOf(plain, sender []byte) (out [4]byte) {
	sum := sha256.Sum256(append(bytes.Clone(plain), sender...))
	copy(out[:], sum[:])
	return out
}

func textOf(stamp uint32, try int, text string) []byte {
	return append(binary.LittleEndian.AppendUint32(nil, stamp), append([]byte{byte(try & 3)}, text...)...)
}

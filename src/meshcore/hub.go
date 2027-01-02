package meshcore

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/bclml/yourbook/src/store"
)

// What goes first when several packets wait.
const (
	rankAnswer = iota // somebody's radio is waiting for it
	rankText
	rankHello
)

const (
	seenFor    = 10 * time.Minute
	maxQueue   = 200
	staleAfter = 30 * time.Second // an answer this late is no use
	// The air belongs to everyone. This is the part of any hour that one box
	// may fill, and what is left over afterwards for others each time.
	hourShare = 6 * time.Minute
	breath    = 300 * time.Millisecond
)

// outgoing is a packet on its way out. Done is told whether it flew, and how
// long an answer can take.
type outgoing struct {
	from   *Node
	packet packet
	rank   int
	wait   time.Duration
	done   func(flew bool, patience time.Duration)
	due    time.Time
}

// Region is how radios in one part of the world are set, so that they
// understand each other and keep to the law.
type Region struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Hertz uint32 `json:"hertz"`
	Width uint32 `json:"width"`
	SF    byte   `json:"sf"`
	CR    byte   `json:"cr"`
}

// Regions are only for radios with the modem firmware, which has no settings of
// its own. Others keep what was chosen in MeshCore's own app.
var Regions = []Region{
	{"us", "USA and Canada", 910525000, 62500, 7, 5},
	{"eu", "Europe and the UK", 869618000, 62500, 8, 8},
	{"au", "Australia", 916575000, 62500, 7, 7},
	{"nz", "New Zealand", 917375000, 62500, 7, 5},
}

// State is how the radio is, for the page.
type State struct {
	Port    string    `json:"port"`           // empty without a radio
	On      bool      `json:"on"`             // it answers
	Name    string    `json:"name,omitempty"` // of the device
	Modem   bool      `json:"modem,omitempty"`
	Region  string    `json:"region,omitempty"`
	Problem string    `json:"problem,omitempty"`
	MHz     float64   `json:"mhz,omitempty"`
	Heard   time.Time `json:"heard,omitzero"` // the last packet of anyone
	Packets int       `json:"packets"`
	Waiting int       `json:"waiting"`
	Resting bool      `json:"resting,omitempty"` // used its share of this hour
}

type hubFile struct {
	Port   string `json:"port"`
	Region string `json:"region"`
}

// radio is a connected device, whichever firmware it has.
type radio interface {
	about() about
	// send puts a packet in the air, and returns once it is out.
	send(ctx context.Context, raw []byte) error
	// run gives every packet that is heard to the hub, until the device is gone.
	run(heard func([]byte)) error
}

type about struct {
	name   string
	modem  bool
	region Region // how it is set
}

// Hub is the radio of a box, and everyone who uses it.
type Hub struct {
	path string
	log  *slog.Logger
	stop context.CancelFunc
	work sync.WaitGroup
	wake chan struct{}

	mu      sync.Mutex
	file    hubFile
	state   State
	nodes   []*Node
	keys    map[*Node][]byte // public ones, to know who is at home
	names   map[*Node]string
	queue   []outgoing // everything, until it was given to those at home
	air     []outgoing // what the radio still has to send
	flash   chan struct{}
	changed chan struct{} // closed when another radio is chosen
	seen    map[[8]byte]time.Time
	used    []spent
	cards   []packet // the newest introductions, for who comes on the air later
	met     bool     // everyone at home was introduced to each other
}

type spent struct {
	at   time.Time
	took time.Duration
}

// Open reads which radio the box uses, and keeps connecting to it.
func Open(path string, log *slog.Logger) (*Hub, error) {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	h := &Hub{
		path: path, log: log, wake: make(chan struct{}, 1), flash: make(chan struct{}, 1), changed: make(chan struct{}),
		keys: map[*Node][]byte{}, names: map[*Node]string{}, seen: map[[8]byte]time.Time{},
	}
	data, err := os.ReadFile(path)
	if err == nil {
		err = json.Unmarshal(data, &h.file)
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	ctx, stop := context.WithCancel(context.Background())
	h.stop = stop
	h.work.Go(func() { h.loop(ctx) })
	h.work.Go(func() { h.connect(ctx) })
	return h, nil
}

// Close lets go of the radio.
func (h *Hub) Close() error {
	h.stop()
	h.work.Wait()
	return nil
}

// State describes the radio.
func (h *Hub) State() State {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := h.state
	out.Port, _, _ = strings.Cut(h.file.Port, "#") // the key stays here
	out.Region, out.Waiting = h.file.Region, len(h.air)
	out.Resting = h.usedNow(time.Now()) >= hourShare
	return out
}

// Use chooses the radio: a USB port, or the address of one on the home network.
// Nothing chosen lets go of it.
func (h *Hub) Use(port, region string) error {
	if region != "" && !slices.ContainsFunc(Regions, func(r Region) bool { return r.ID == region }) {
		return errors.New("choose where you live from the list")
	}
	port = strings.TrimSpace(port)
	if port != "" && !networked(port) && (port != PhonePort || os.Getenv(PhoneSocket) == "") && !slices.ContainsFunc(Ports(), func(p Port) bool { return p.ID == port }) {
		return errors.New("that device isn't connected any more")
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if before, key, _ := strings.Cut(h.file.Port, "#"); port == before && key != "" {
		port = h.file.Port // the page never saw the key
	}
	file := hubFile{Port: port, Region: region}
	data, err := json.Marshal(file)
	if err == nil {
		err = store.Replace(h.path, data)
	}
	if err != nil {
		return err
	}
	h.file, h.state = file, State{}
	close(h.changed)
	h.changed = make(chan struct{})
	return nil
}

// Join puts a person's node on the air.
func (h *Hub) Join(n *Node) {
	h.mu.Lock()
	h.nodes, h.met = append(h.nodes, n), false
	h.mu.Unlock()
	n.mu.Lock()
	n.hub = h
	n.mu.Unlock()
	h.wakeUp()
}

// Leave takes it off again.
func (h *Hub) Leave(n *Node) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.nodes = slices.DeleteFunc(h.nodes, func(o *Node) bool { return o == n })
	delete(h.keys, n)
	delete(h.names, n)
	gone := func(o outgoing) bool { return o.from == n }
	h.queue, h.air = slices.DeleteFunc(h.queue, gone), slices.DeleteFunc(h.air, gone)
}

// has and free are called with a node's lock held, so the hub never takes a
// node's lock while it holds its own.
func (h *Hub) has(key []byte) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, k := range h.keys {
		if bytes.Equal(k, key) {
			return true
		}
	}
	return false
}

func (h *Hub) free(name string, except *Node) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	for n, taken := range h.names {
		if n != except && strings.EqualFold(taken, name) {
			return false
		}
	}
	return true
}

func (h *Hub) wakeUp() {
	select {
	case h.wake <- struct{}{}:
	default:
	}
}

// loop gives everyone their turn, and passes messages between people at home.
func (h *Hub) loop(ctx context.Context) {
	second := time.NewTicker(time.Second)
	defer second.Stop()
	soon := time.NewTimer(time.Hour)
	for {
		select {
		case <-ctx.Done():
			return
		case <-second.C:
		case <-soon.C:
		case <-h.wake:
		}
		now := time.Now()
		h.introduceAll()
		h.mu.Lock()
		nodes, onAir := slices.Clone(h.nodes), h.state.On
		for m, at := range h.seen {
			if now.Sub(at) > seenFor {
				delete(h.seen, m)
			}
		}
		h.mu.Unlock()
		for _, n := range nodes {
			h.put(n.tick(now, onAir))
		}
		soon.Reset(h.passOn(now))
	}
}

// introduceAll makes sure that everyone at home knows each other, without
// using the radio. Who signs in later, or picks a name, is new again.
func (h *Hub) introduceAll() {
	h.mu.Lock()
	nodes := slices.Clone(h.nodes)
	h.mu.Unlock()
	type card struct {
		key, hello []byte
		name       string
	}
	cards := map[*Node]card{}
	for _, n := range nodes {
		n.mu.Lock()
		if n.state.Name != "" {
			cards[n] = card{key: n.public(), name: n.state.Name}
		}
		n.mu.Unlock()
	}
	h.mu.Lock()
	same := h.met && len(cards) == len(h.names)
	for n, c := range cards {
		same = same && h.names[n] == c.name
	}
	if !same {
		clear(h.keys)
		clear(h.names)
		for n, c := range cards {
			h.keys[n], h.names[n] = c.key, c.name
		}
		h.met = true
	}
	heard := slices.Clone(h.cards)
	h.mu.Unlock()
	if same {
		return
	}
	for n := range cards {
		for _, p := range heard {
			n.hear(p)
		}
		n.mu.Lock()
		hello := flooding(kindAdvert, introduce(n.state.Seed, n.stamp(), n.state.Name))
		n.mu.Unlock()
		for o := range cards {
			if o != n {
				o.hear(hello)
			}
		}
	}
}

func (h *Hub) put(list []outgoing) {
	now := time.Now()
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, o := range list {
		o.due = now.Add(o.wait)
		h.queue = append(h.queue, o)
	}
}

// passOn takes what is due. People at home get it at once; what isn't just for
// one of them waits for the radio. It says when to look again.
func (h *Hub) passOn(now time.Time) time.Duration {
	for {
		h.mu.Lock()
		at := slices.IndexFunc(h.queue, func(o outgoing) bool { return !o.due.After(now) })
		if at < 0 {
			next := time.Hour
			for _, o := range h.queue {
				next = min(next, max(o.due.Sub(now), time.Millisecond))
			}
			h.mu.Unlock()
			return next
		}
		o := h.queue[at]
		h.queue = slices.Delete(h.queue, at, at+1)
		h.seen[o.packet.mark()] = now // repeaters will send it back to us
		nodes, onAir := slices.Clone(h.nodes), h.state.On
		h.mu.Unlock()
		if h.give(nodes, o.from, o.packet) {
			if o.done != nil {
				o.done(true, 5*time.Second)
			}
			continue
		}
		if onAir {
			h.mu.Lock()
			if len(h.air) < maxQueue {
				h.air = append(h.air, o)
				o.done = nil
			}
			h.mu.Unlock()
			select {
			case h.flash <- struct{}{}:
			default:
			}
		}
		if o.done != nil { // there is no radio, or far too much to send
			o.done(false, 0)
		}
	}
}

// give hands a packet to everyone at home but its sender. It reports whether it
// was for one of them alone.
func (h *Hub) give(nodes []*Node, from *Node, p packet) bool {
	for _, n := range nodes {
		if n == from {
			continue
		}
		mine, out := n.hear(p)
		h.put(out)
		if mine {
			h.wakeUp()
			return true
		}
	}
	return false
}

// heard handles what the radio received.
func (h *Hub) heard(raw []byte) {
	p, err := parse(raw)
	if err != nil {
		return
	}
	now := time.Now()
	h.mu.Lock()
	h.state.Heard, h.state.Packets = now.UTC(), h.state.Packets+1
	// A direct packet with repeaters still to go isn't here yet: the same one
	// comes again. Only answers are useful early.
	passing := !p.flooded() && p.pathLen&63 != 0
	_, again := h.seen[p.mark()]
	if !passing {
		h.seen[p.mark()] = now
	}
	if !again && p.kind == kindAdvert && len(p.payload) > 32 {
		h.cards = slices.DeleteFunc(h.cards, func(c packet) bool { return bytes.Equal(c.payload[:32], p.payload[:32]) })
		if h.cards = append(h.cards, p); len(h.cards) > maxContacts {
			h.cards = slices.Delete(h.cards, 0, 1)
		}
	}
	nodes := slices.Clone(h.nodes)
	h.mu.Unlock()
	if again || p.version != 0 || passing && p.kind != kindAck {
		return
	}
	h.give(nodes, nil, p)
}

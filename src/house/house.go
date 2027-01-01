// Package house lets several people share one box. Each has their own section,
// locked with their own password.
package house

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/bclml/ownbook/src/albums"
	"github.com/bclml/ownbook/src/box"
	"github.com/bclml/ownbook/src/home"
	"github.com/bclml/ownbook/src/homelink"
	"github.com/bclml/ownbook/src/meshcore"
	"github.com/bclml/ownbook/src/recovery"
	"github.com/bclml/ownbook/src/store"
	"github.com/bclml/ownbook/src/think"
)

const (
	listFile  = "people.json"
	joinLife  = 24 * time.Hour
	maxPeople = 20
	// After a few wrong passwords, each further try has to wait.
	freeTries, retryWait = 5, 30 * time.Second
)

// Person is someone with a section here. This list is not secret: it is shown
// to everyone who signs in.
type Person struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Runner      bool   `json:"runner,omitempty"` // may let others join
	NeedsLock   bool   `json:"needsLock,omitempty"`
	Moved       bool   `json:"moved,omitempty"` // lives on another box now
	Port        uint16 `json:"port"`
	Fingerprint string `json:"fingerprint,omitempty"`
	// Adult is who approves a young person's new friends.
	Adult string `json:"adult,omitempty"`
	// LimitGB is how much room their backups may take, or 0 for no limit.
	LimitGB int `json:"limitGB,omitempty"`
	// LeaveBy is when someone who was asked to leave can be removed.
	LeaveBy time.Time `json:"leaveBy,omitzero"`
	// MoveTo is where their backup goes once they sign in, see folder.go.
	MoveTo string `json:"moveTo,omitempty"`
}

type list struct {
	People []Person             `json:"people"`
	Joins  map[string]time.Time `json:"joins"` // expiry, by hash of the code
	// Young says which of those codes are for a young person, and whose care
	// they are in.
	Young map[string]string `json:"young,omitempty"`
	// Folder is where everyone's backups are, see folder.go.
	Folder string `json:"folder,omitempty"`
}

// House is the people who share a box, and their running sections.
type House struct {
	root string
	opts box.Options
	mind *think.Mind

	albums   albums.Shelf
	door     atomic.Pointer[func(net.Conn)]
	changing sync.Mutex // one sign-in, move or new person at a time
	mu       sync.Mutex
	list     list
	boxes    map[string]*box.Box
	giving   map[string]*homelink.Giving // sections on their way to another box
	tries    map[string]int
	nextTry  map[string]time.Time
}

// Open reads who shares the box kept in root. Everyone's section stays locked
// until they sign in.
func Open(root string, opts box.Options) (*House, error) {
	root, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	h := &House{
		root: root, opts: opts, list: list{Joins: map[string]time.Time{}},
		boxes: map[string]*box.Box{}, giving: map[string]*homelink.Giving{}, tries: map[string]int{}, nextTry: map[string]time.Time{},
	}
	data, err := os.ReadFile(filepath.Join(root, listFile))
	if err == nil {
		err = json.Unmarshal(data, &h.list)
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("read who shares this box: %w", err)
	}
	if h.list.Joins == nil {
		h.list.Joins = map[string]time.Time{}
	}
	if err := h.adopt(); err != nil {
		return nil, err
	}
	if h.mind, err = think.Open(filepath.Join(root, "think.json")); err != nil {
		return nil, err
	}
	if h.opts.Desk, err = h.switchboard(); err != nil {
		return nil, err
	}
	h.opts.Air, err = meshcore.Open(filepath.Join(root, "meshcore.json"), opts.Logger)
	return h, err
}

// Air is the box's MeshCore radio.
func (h *House) Air() *meshcore.Hub {
	return h.opts.Air
}

// adopt turns a box from before boxes were shared into its first section. The
// identity moves last, so an interrupted move is finished next time.
func (h *House) adopt() error {
	old, err := home.At(h.root)
	if err != nil {
		return err
	}
	if _, err := os.Stat(old.Path("identity.key")); err != nil || len(h.list.People) > 0 && !h.list.People[0].NeedsLock {
		return nil
	}
	id, err := old.Identity()
	if err != nil {
		return err
	}
	if len(h.list.People) == 0 {
		fingerprint, err := id.Contact().Fingerprint()
		if err != nil {
			return err
		}
		h.list.People = []Person{{
			ID: newID(), Name: id.Contact().Name(), Runner: true, NeedsLock: true,
			Port: h.freePort(), Fingerprint: fingerprint,
		}}
		if err := h.save(); err != nil {
			return err
		}
	}
	section, err := h.section(h.list.People[0].ID)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(section.Path(""), 0o700); err != nil {
		return err
	}
	for _, name := range []string{home.SettingsFile, home.HistoryFile, "identity.key"} {
		if err := os.Rename(old.Path(name), section.Path(name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return nil
}

func newID() string {
	b := make([]byte, 8)
	rand.Read(b)
	return hex.EncodeToString(b)
}

func (h *House) section(id string) (home.Home, error) {
	if raw, err := hex.DecodeString(id); err != nil || len(raw) != 8 {
		return home.Home{}, errors.New("no such person")
	}
	return home.At(filepath.Join(h.root, "people", id))
}

// save needs h.mu, except while opening.
func (h *House) save() error {
	data, err := json.MarshalIndent(h.list, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(h.root, 0o700); err != nil {
		return err
	}
	return store.Replace(filepath.Join(h.root, listFile), data)
}

// change edits the list and saves it. If saving fails nothing changes.
func (h *House) change(edit func(*list) error) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	before := list{slices.Clone(h.list.People), maps.Clone(h.list.Joins), maps.Clone(h.list.Young), h.list.Folder}
	err := edit(&h.list)
	if err == nil {
		err = h.save()
	}
	if err != nil {
		h.list = before
	}
	return err
}

func (l *list) find(id string) (*Person, error) {
	for i := range l.People {
		if l.People[i].ID == id {
			return &l.People[i], nil
		}
	}
	return nil, errors.New("no such person")
}

// Root is the folder that holds everything of this box.
func (h *House) Root() string { return h.root }

// People lists everyone with a section here.
func (h *House) People() []Person {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.list.People)
}

func (h *House) person(id string) (Person, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	p, err := h.list.find(id)
	if err != nil {
		return Person{}, err
	}
	return *p, nil
}

// freePort gives each section its own port, counting up from the box's.
func (h *House) freePort() uint16 {
	_, text, _ := net.SplitHostPort(h.opts.Listen)
	first, _ := strconv.ParseUint(text, 10, 16)
	port := uint16(first)
	if port == 0 {
		return 0 // any free one, each time
	}
	for slices.ContainsFunc(h.list.People, func(p Person) bool { return p.Port == port }) {
		port++
	}
	return port
}

func joinHash(code string) string {
	sum := sha256.Sum256([]byte("ownbook join\x00" + code))
	return hex.EncodeToString(sum[:])
}

// JoinCode lets one more person have a section. Only whoever runs the box can
// make one. With young set, they will approve that person's new friends.
func (h *House) JoinCode(by string, young bool) (string, error) {
	code := rand.Text()
	return code, h.change(func(l *list) error {
		p, err := l.find(by)
		if err != nil {
			return err
		}
		if !p.Runner {
			return errors.New("only the person who runs this box can let others join")
		}
		maps.DeleteFunc(l.Joins, func(_ string, until time.Time) bool { return time.Now().After(until) })
		maps.DeleteFunc(l.Young, func(hash, _ string) bool { _, ok := l.Joins[hash]; return !ok })
		if len(l.Joins)+len(l.People) >= maxPeople {
			return errors.New("this box is full")
		}
		l.Joins[joinHash(code)] = time.Now().Add(joinLife).UTC()
		if young {
			if l.Young == nil {
				l.Young = map[string]string{}
			}
			l.Young[joinHash(code)] = by
		}
		return nil
	})
}

// allowed checks a join code without using it up. The first person needs none.
func (h *House) allowed(code string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.list.People) == 0 {
		return nil
	}
	if until, ok := h.list.Joins[joinHash(code)]; !ok || time.Now().After(until) {
		return errors.New("ask the person who runs this box for a new join code")
	}
	return nil
}

// Add makes a section for a new person, and returns their recovery code.
func (h *House) Add(name, storeDir, password, join string) (id string, code recovery.Code, err error) {
	id, err = h.enter(join, password, func(s home.Home) error {
		code, err = s.Setup(name, storeDir)
		return err
	})
	return id, code, err
}

// Import brings a whole section here from a backup or from another box.
func (h *House) Import(storeDir, code, password, join string) (string, error) {
	return h.enter(join, password, func(s home.Home) error {
		_, err := s.Recover(storeDir, code)
		return err
	})
}

func (h *House) enter(join, password string, fill func(home.Home) error) (string, error) {
	h.changing.Lock()
	defer h.changing.Unlock()
	if err := h.allowed(join); err != nil {
		return "", err
	}
	if err := home.CheckPassword(password); err != nil {
		return "", err
	}
	id := newID()
	section, err := h.section(id)
	if err != nil {
		return "", err
	}
	if err := fill(section.WithPassword(password)); err != nil {
		return "", err
	}
	// Until it is on the list, a section here is unused and harmless.
	open, err := section.Unlock(password)
	if err != nil {
		return "", err
	}
	who, err := open.Identity()
	if err != nil {
		return "", err
	}
	fingerprint, err := who.Contact().Fingerprint()
	if err != nil {
		return "", err
	}
	return id, h.change(func(l *list) error {
		for _, p := range l.People {
			if p.Fingerprint == fingerprint {
				return fmt.Errorf("%s already has a section on this box", p.Name)
			}
		}
		l.People = append(l.People, Person{
			ID: id, Name: who.Contact().Name(), Runner: len(l.People) == 0, Port: h.freePort(), Fingerprint: fingerprint, Adult: l.Young[joinHash(join)],
		})
		delete(l.Joins, joinHash(join))
		delete(l.Young, joinHash(join))
		return nil
	})
}

// Close stops every section.
func (h *House) Close() error {
	h.changing.Lock()
	defer h.changing.Unlock()
	h.mu.Lock()
	boxes := h.boxes
	h.boxes = map[string]*box.Box{}
	for id, g := range h.giving {
		g.Close()
		delete(h.giving, id)
	}
	h.mu.Unlock()
	var errs []error
	for _, b := range boxes {
		errs = append(errs, b.Close())
	}
	errs = append(errs, h.albums.Close(), h.opts.Air.Close())
	return errors.Join(errs...)
}

// Box is a person's running section, if they have signed in.
func (h *House) Box(id string) (*box.Box, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	b, ok := h.boxes[id]
	if !ok {
		return nil, home.ErrLocked
	}
	return b, nil
}

func (h *House) start(p Person, open home.Home) error {
	if _, err := h.Box(p.ID); err == nil {
		return nil
	}
	opts := h.opts
	host, _, err := net.SplitHostPort(opts.Listen)
	if err != nil {
		return err
	}
	opts.Listen = net.JoinHostPort(host, fmt.Sprint(p.Port))
	opts.Limit = func() int64 { return h.limitOf(p.ID) }
	opts.Young, opts.Person = p.Adult != "", p.ID
	opts.Restart = func() {
		if err := h.restart(p.ID, open); err != nil && opts.Logger != nil {
			opts.Logger.Error("could not start a section again", "error", err)
		}
	}
	opts.Enter = func(c net.Conn) {
		if enter := h.door.Load(); enter != nil {
			(*enter)(c)
		} else {
			c.Close()
		}
	}
	b, err := box.Start(open, opts)
	if err != nil {
		return err
	}
	h.mu.Lock()
	h.boxes[p.ID] = b
	h.mu.Unlock()
	if err := h.follow(p, b); err != nil && opts.Logger != nil {
		opts.Logger.Warn("move a backup to the others", "error", err) // it stays where it is
	}
	return nil
}

// OnEnter says where people's own devices go when they come from elsewhere.
func (h *House) OnEnter(enter func(net.Conn)) { h.door.Store(&enter) }

func (h *House) stop(id string) error {
	h.mu.Lock()
	b := h.boxes[id]
	delete(h.boxes, id)
	h.mu.Unlock()
	if b == nil {
		return nil
	}
	return b.Close()
}

// MoveOut puts a person's whole section into a folder and stops it here, so
// that it can carry on from another box. Nothing here is deleted.
func (h *House) MoveOut(ctx context.Context, id, password, dir string) error {
	return h.moveAway(id, password, func(_ Person, open home.Home) error { return box.Export(ctx, open, dir) })
}

// moveAway stops a section, lets take copy it or hand it out, and marks it as
// moved.
func (h *House) moveAway(id, password string, take func(Person, home.Home) error) error {
	h.changing.Lock()
	defer h.changing.Unlock()
	p, open, err := h.unlock(id, password)
	if err != nil {
		return err
	}
	if p.Moved {
		return errors.New("this section has already moved")
	}
	for _, other := range h.People() {
		if other.Adult == id {
			return fmt.Errorf("you approve new friends for %s; stop that in Settings first", other.Name)
		}
	}
	leave := h.leavingAlbums(id)
	// Stop first, so that no message arrives after the copy is made.
	if err := h.stop(id); err != nil {
		return err
	}
	err = take(p, open)
	if err == nil {
		err = h.change(func(l *list) error { return l.set(id, func(p *Person) { p.Moved = true }) })
	}
	if err != nil {
		return errors.Join(fmt.Errorf("nothing was moved: %w", err), h.start(p, open))
	}
	leave()
	return nil
}

func (l *list) set(id string, edit func(*Person)) error {
	p, err := l.find(id)
	if err == nil {
		edit(p)
	}
	return err
}

package web

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/bclml/yourbook/src/homelink"
	"github.com/bclml/yourbook/src/house"
	"github.com/bclml/yourbook/src/meshcore"
	"github.com/bclml/yourbook/src/store"
)

// A phone can have a MeshCore radio of its own, over Bluetooth. Its messages
// stay on the phone and never pass the box, because this is for when the box
// and the internet are out of reach. So this can't ask the box each time who
// may use it. It remembers the last answer, and asks again when it can.
type pocket struct {
	dir string
	log func(string, ...any)

	mu     sync.Mutex
	who    pocketPerson
	hub    *meshcore.Hub
	node   *meshcore.Node
	asked  time.Time
	asking bool
}

// pocketPerson is who uses the radio, as their box said the last time.
type pocketPerson struct {
	ID string `json:"id"`
	// Why not, or empty if they may. Strangers can write over a radio, so the
	// rules for young people count here too.
	No string `json:"no,omitempty"`
}

// asker finds out who is signed in. It fails while the box is away.
type asker func(*http.Request) (pocketPerson, error)

type pocketRequest struct {
	radioRequest
	// Person is who the page belongs to, or empty while the box is away.
	Person string `json:"person"`
}

type pocketNews struct {
	On       bool   `json:"on"`  // a radio was chosen
	New      int    `json:"new"` // not looked at yet
	Messages int    `json:"messages"`
	From     string `json:"from,omitempty"`
	Latest   int64  `json:"latest"`
}

const askAgain = 10 * time.Minute

var (
	errNoPocket = errors.New("connect your radio first")
	safeID      = regexp.MustCompile(`^[A-Za-z0-9_-]{1,100}$`)
)

// openPocket starts the radio again if one was in use. Only the phone app can
// have one, and it says so with meshcore.PhoneSocket.
func openPocket(root string, log func(string, ...any)) *pocket {
	p := &pocket{dir: filepath.Join(root, "pocket"), log: log}
	if os.Getenv(meshcore.PhoneSocket) == "" {
		return p
	}
	data, err := os.ReadFile(filepath.Join(p.dir, "person.json"))
	if errors.Is(err, fs.ErrNotExist) {
		return p
	}
	if err == nil {
		err = json.Unmarshal(data, &p.who)
	}
	if err == nil {
		err = p.start()
	}
	if err != nil { // the rest of the app must still work
		log("the phone's own radio did not start", "error", err)
	}
	return p
}

// start needs p.mu, like everything below that doesn't take it.
func (p *pocket) start() error {
	if p.who.No != "" || p.node != nil {
		return nil
	}
	if !safeID.MatchString(p.who.ID) { // it becomes part of a file's name
		return errNotSignedIn
	}
	key, err := p.key()
	if err != nil {
		return err
	}
	if p.hub == nil {
		if p.hub, err = meshcore.Open(filepath.Join(p.dir, "radio.json"), nil); err != nil {
			p.hub = nil
			return err
		}
	}
	if p.node, err = meshcore.OpenNode(filepath.Join(p.dir, p.who.ID+".air"), store.Lock{Key: key}, false); err != nil {
		p.node = nil
		return err
	}
	p.hub.Join(p.node)
	return nil
}

// key locks the messages. Other apps can't read this folder, and the box's own
// keys aren't on a linked phone.
func (p *pocket) key() ([]byte, error) {
	if err := os.MkdirAll(p.dir, 0o700); err != nil {
		return nil, err
	}
	path := filepath.Join(p.dir, "key")
	key, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		key = make([]byte, 32)
		rand.Read(key)
		err = store.Replace(path, key)
	}
	if err == nil && len(key) != 32 {
		err = errors.New("the key of the radio messages is damaged")
	}
	return key, err
}

func (p *pocket) stop() error {
	node := p.node
	p.node = nil
	if node == nil {
		return nil
	}
	return node.Close()
}

// Close leaves the air.
func (p *pocket) Close() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	err := p.stop()
	if p.hub != nil {
		err = errors.Join(err, p.hub.Close())
		p.hub = nil
	}
	return err
}

// learn takes what the box says of the person. Someone else has messages of
// their own, and who may not use radios is off the air at once.
func (p *pocket) learn(who pocketPerson) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.asked = time.Now()
	if who == p.who && (p.node != nil || who.No != "") {
		return nil
	}
	err := p.stop()
	p.who = who
	data, problem := json.Marshal(who)
	if problem == nil {
		if problem = os.MkdirAll(p.dir, 0o700); problem == nil {
			problem = store.Replace(filepath.Join(p.dir, "person.json"), data)
		}
	}
	return errors.Join(err, problem, p.start())
}

// mine gives the person's place on the air. Now and then it asks the box in the
// background whether they still may, and it waits for that if the page belongs
// to someone else than the last time.
func (p *pocket) mine(r *http.Request, person string, ask asker) (*meshcore.Hub, *meshcore.Node, error) {
	p.mu.Lock()
	known := p.who.ID != ""
	other := known && person != "" && person != p.who.ID
	if known && !other && !p.asking && time.Since(p.asked) > askAgain {
		p.asking = true
		later := r.Clone(context.WithoutCancel(r.Context())) // it outlives the request
		go func() {
			who, err := ask(later)
			if err == nil {
				err = p.learn(who)
			}
			p.mu.Lock()
			p.asking, p.asked = false, time.Now()
			p.mu.Unlock()
			if err != nil {
				p.log("could not ask who uses the radio", "error", err)
			}
		}()
	}
	p.mu.Unlock()
	if other {
		who, err := ask(r)
		if err == nil {
			err = p.learn(who)
		}
		if err != nil {
			return nil, nil, err
		}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.who.No != "" {
		return nil, nil, errors.New(p.who.No)
	}
	if p.node == nil {
		return nil, nil, errNoPocket
	}
	return p.hub, p.node, nil
}

// judge says whether someone may have a radio of their own.
func judge(id string, people []house.Person) (pocketPerson, error) {
	at := slices.IndexFunc(people, func(p house.Person) bool { return id != "" && p.ID == id })
	switch {
	case at < 0:
		return pocketPerson{}, errNotSignedIn
	case people[at].Adult != "":
		return pocketPerson{id, "until an adult changes your account, you can only write to people at home"}, nil
	case slices.Contains(people[at].Without, house.Radio):
		return pocketPerson{id, "whoever runs this box has switched this off for you"}, nil
	}
	return pocketPerson{ID: id}, nil
}

// askHere is for a phone that is a box itself.
func (s *Server) askHere(r *http.Request) (pocketPerson, error) {
	id := signedIn(r.Context())
	if _, err := s.house.Box(id); err != nil {
		return pocketPerson{}, err
	}
	return judge(id, s.house.People())
}

// askBox is for a phone that is linked to one. Every version of YourBook has
// the page, and it has all that is needed.
func (s *Server) askBox(u *using) asker {
	return func(r *http.Request) (pocketPerson, error) {
		var at struct {
			Ready  bool           `json:"ready"`
			Person string         `json:"person"`
			People []house.Person `json:"people"`
		}
		if err := u.remote.Call(r.Context(), "page", homelink.WithSession(r, s.cookie+"-person"), nil, &at); err != nil {
			return pocketPerson{}, err
		}
		if !at.Ready {
			return pocketPerson{}, errNotSignedIn
		}
		return judge(at.Person, at.People)
	}
}

// pocketRadio adds what the page may ask of the phone's own radio. A linked
// phone answers this itself and never passes it on.
func (s *Server) pocketRadio(mux *http.ServeMux, ask asker) {
	p := s.pocket
	handle(mux, "pocket", func(_ http.ResponseWriter, r *http.Request, in pocketRequest) (radioState, error) {
		hub, node, err := p.mine(r, in.Person, ask)
		if errors.Is(err, errNoPocket) { // nothing is wrong, there just is none
			return radioState{View: meshcore.View{Chats: []meshcore.Chat{}, Lines: []meshcore.Line{}}}, nil
		}
		if err != nil {
			return radioState{}, err
		}
		return radioState{hub.State(), node.View()}, nil
	})
	for path, do := range nodeActions {
		handle(mux, "pocket-"+path, func(_ http.ResponseWriter, r *http.Request, in pocketRequest) (none, error) {
			_, node, err := p.mine(r, in.Person, ask)
			if err != nil {
				return none{}, err
			}
			return none{}, do(node, in.radioRequest)
		})
	}
	// The app itself finds the radio. This only starts or stops using it.
	handle(mux, "pocket-use", func(_ http.ResponseWriter, r *http.Request, in pocketRequest) (none, error) {
		port := ""
		if in.On {
			who, err := ask(r)
			if err != nil {
				return none{}, err
			}
			if err = p.learn(who); err != nil {
				return none{}, err
			}
			if who.No != "" {
				return none{}, errors.New(who.No)
			}
			port = meshcore.PhonePort
		}
		p.mu.Lock()
		hub := p.hub
		p.mu.Unlock()
		if hub == nil {
			return none{}, nil
		}
		return none{}, hub.Use(port, "")
	})
	// For the number in the menu, and for the app's notifications.
	mux.HandleFunc("GET /api/pocket-news", func(w http.ResponseWriter, r *http.Request) {
		after, _ := strconv.ParseInt(r.URL.Query().Get("after"), 10, 64)
		out := pocketNews{Latest: after}
		if hub, node, err := p.mine(r, "", ask); err == nil {
			out.On, out.New = hub.State().Port != "", node.News()
			if n, name, at := node.Newest(time.UnixMilli(after)); n > 0 {
				out.Messages, out.From, out.Latest = n, name, at.UnixMilli()
			}
		}
		answer(w, http.StatusOK, out)
	})
}

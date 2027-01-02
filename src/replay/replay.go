// Package replay makes music and videos from another box play smoothly. While
// something plays, more of it is fetched ahead. What arrived stays on this
// device for a while, so playing it again doesn't fetch it again.
//
// It is only a help for playing, and never a way to keep what someone shared:
//   - Every part is locked with a key that is only in memory. Once YourBook
//     stops, nobody can read them, and the next start deletes them.
//   - The box that has the original is asked again each time something is
//     opened. If it says no, because it was deleted or is no longer shared,
//     nothing is played from here.
package replay

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"
)

const (
	// Playing starts once the first part is here, so on a slow connection parts
	// must be small.
	partSize = 256 << 10
	// It fetches this far ahead. That is a whole song, or some minutes of
	// video, without using up someone's mobile data on a film they close.
	ahead = 32 << 20
	// A page asks for the start of every video it shows, and nobody watches
	// them all. So fetching far ahead starts once this much was really played.
	serious = 4 << 20
	little  = 1 << 20 // ahead, until then
	atOnce  = 2       // parts, or waiting for each answer slows a far box down

	mostKept = 2 << 30
	keepFor  = 24 * time.Hour
	// Without a connection nobody can be asked. What was allowed a moment ago
	// plays on for this long, such as on a train.
	trust    = time.Hour
	patience = 2 * time.Minute // for one part
	idle     = time.Minute     // a player that stopped asking is gone
)

// Keeper keeps parts of what was played.
type Keeper struct {
	// Again is after how long the box is asked anew whether something may
	// still be played. It is changed only by tests, before anything plays.
	Again time.Duration

	dir  string
	lock cipher.AEAD
	free func(string) int64 // bytes on the drive, or less than 0 if unknown

	ctx  context.Context
	stop context.CancelFunc
	work sync.WaitGroup

	mu     sync.Mutex
	films  map[string]*film
	bytes  int64
	closed bool
}

// film is one song or video, for one person.
type film struct {
	k    *Keeper
	name string // of its files

	// All of this is under the keeper's lock.
	size    int64
	header  http.Header
	asked   time.Time // when its box last allowed it
	used    time.Time
	parts   map[int64]time.Time // when each was last played
	getting map[int64]chan struct{}
	fetch   func(ctx context.Context, from, to int64) (*part, error)
	at      int64 // where it is being played
	reach   int64 // how far ahead to fetch
	running int   // how many fetch ahead
}

// part is a piece of an answer from the box.
type part struct {
	code   int
	header http.Header
	size   int64 // of the whole
	data   []byte
}

// Open starts with nothing: earlier parts can't be read any more.
func Open(dir string, free func(string) int64) (*Keeper, error) {
	if err := os.RemoveAll(dir); err != nil {
		return nil, err
	}
	key := make([]byte, 32)
	rand.Read(key)
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	lock, err := cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		return nil, err
	}
	k := &Keeper{Again: 30 * time.Second, dir: dir, lock: lock, free: free, films: map[string]*film{}}
	k.ctx, k.stop = context.WithCancel(context.Background())
	k.work.Go(func() {
		tick := time.NewTicker(time.Hour)
		defer tick.Stop()
		for {
			select {
			case <-k.ctx.Done():
				return
			case <-tick.C:
				k.mu.Lock()
				k.tidy()
				k.mu.Unlock()
			}
		}
	})
	return k, nil
}

// Close deletes everything.
func (k *Keeper) Close() error {
	k.mu.Lock()
	k.closed = true
	k.mu.Unlock()
	k.stop()
	k.work.Wait()
	return os.RemoveAll(k.dir)
}

var errClosed = errors.New("closed")

// refused is an answer that isn't a part, so the page should get it as it is.
type refused struct{ code int }

func (r refused) Error() string { return fmt.Sprint("the box answered ", r.code) }

// gone tells that nobody could be asked, instead of that the answer was no.
func gone(err error) bool {
	var r refused
	return !errors.As(err, &r) || r.code == http.StatusBadGateway || r.code == http.StatusServiceUnavailable || r.code == http.StatusGatewayTimeout
}

// Serve answers a player's request, from here if possible. Person keeps people
// apart. Everything that isn't a player asking for music or video goes to next.
func (k *Keeper) Serve(w http.ResponseWriter, r *http.Request, person string, next http.Handler) {
	// Players always ask for a range. Pictures and downloads don't.
	if r.Method != http.MethodGet || person == "" || !strings.HasPrefix(r.Header.Get("Range"), "bytes=") {
		next.ServeHTTP(w, r)
		return
	}
	f := k.film(person+"\x00"+r.URL.Path+"\x00"+r.URL.Query().Encode(), r, next)
	if f == nil || f.allowed(r.Context()) != nil {
		next.ServeHTTP(w, r)
		return
	}
	k.mu.Lock()
	for name, values := range f.header {
		w.Header()[name] = values
	}
	size := f.size
	k.mu.Unlock()
	http.ServeContent(w, r, "", time.Time{}, &reader{f: f, ctx: r.Context(), size: size, eager: strings.HasPrefix(w.Header().Get("Content-Type"), "audio/")})
}

func (k *Keeper) film(what string, r *http.Request, next http.Handler) *film {
	sum := sha256.Sum256([]byte(what))
	name := hex.EncodeToString(sum[:16])
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.closed {
		return nil
	}
	f := k.films[name]
	if f == nil {
		f = &film{k: k, name: name, used: time.Now(), parts: map[int64]time.Time{}, getting: map[int64]chan struct{}{}}
		k.films[name] = f
		k.tidy()
	}
	f.used = time.Now()
	f.fetch = from(r, next) // with the newest sign-in
	return f
}

// from asks next for a part, as the same person.
func from(r *http.Request, next http.Handler) func(context.Context, int64, int64) (*part, error) {
	values := context.WithoutCancel(r.Context()) // who is signed in may be in it
	asking := r.Clone(values)
	return func(ctx context.Context, from, to int64) (p *part, err error) {
		inner, cancel := context.WithTimeout(values, patience)
		defer cancel()
		defer context.AfterFunc(ctx, cancel)()
		req := asking.Clone(inner)
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", from, to-1))
		req.Header.Del("If-Range")
		got := &catcher{header: http.Header{}, most: int(to - from)}
		defer func() {
			// A proxy gives up this way when the connection breaks.
			if e := recover(); e != nil {
				if e != http.ErrAbortHandler {
					panic(e)
				}
				p, err = nil, errors.New("the connection broke")
			}
		}()
		next.ServeHTTP(got, req)
		return got.part(from, to)
	}
}

// allowed asks the box whether this may be played, if that was a while ago.
func (f *film) allowed(ctx context.Context) error {
	k := f.k
	k.mu.Lock()
	since, fetch, size := time.Since(f.asked), f.fetch, f.size
	k.mu.Unlock()
	if size > 0 && since < k.Again {
		return nil
	}
	// The first time, this already brings the first part.
	most := int64(1)
	if size == 0 {
		most = partSize
	}
	p, err := fetch(ctx, 0, most)
	if err != nil {
		if size > 0 && since < trust && gone(err) {
			return nil
		}
		return err // what is here stays locked away until the answer is yes
	}
	if kind := p.header.Get("Content-Type"); !strings.HasPrefix(kind, "audio/") && !strings.HasPrefix(kind, "video/") {
		return refused{http.StatusOK}
	}
	if size > 0 && size != p.size {
		k.forget(f)
		return errors.New("it has changed")
	}
	k.mu.Lock()
	f.size, f.asked, f.header = p.size, time.Now(), http.Header{}
	for _, name := range []string{"Content-Type", "Content-Disposition"} {
		if v := p.header.Get(name); v != "" {
			f.header.Set(name, v)
		}
	}
	k.mu.Unlock()
	if size == 0 {
		k.put(f, 0, p.data)
	}
	return nil
}

// length is how long part n is.
func (f *film) length(n int64) int64 { return min(partSize, f.size-n*partSize) }

// get gives part n, from here or from the box.
func (f *film) get(ctx context.Context, n int64) ([]byte, error) {
	k := f.k
	for {
		if data := k.take(f, n); data != nil {
			return data, nil
		}
		k.mu.Lock()
		if k.closed {
			k.mu.Unlock()
			return nil, errClosed
		}
		wait := f.getting[n]
		if wait != nil {
			k.mu.Unlock()
			select {
			case <-wait:
				continue
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		ready := make(chan struct{})
		f.getting[n] = ready
		fetch, from, to := f.fetch, n*partSize, n*partSize+f.length(n)
		k.mu.Unlock()
		p, err := fetch(ctx, from, to)
		if err == nil {
			k.put(f, n, p.data)
		}
		k.mu.Lock()
		delete(f.getting, n)
		close(ready)
		k.mu.Unlock()
		if err != nil {
			return nil, err
		}
		return p.data, nil
	}
}

// playing notes where the player is, and fetches ahead of it.
func (f *film) playing(at, reach int64) {
	k := f.k
	k.mu.Lock()
	defer k.mu.Unlock()
	f.at, f.reach, f.used = at, reach, time.Now()
	for ; f.running < atOnce && !k.closed; f.running++ {
		k.work.Go(f.ahead)
	}
}

// ahead fetches one part after the other until enough is here.
func (f *film) ahead() {
	k := f.k
	for {
		k.mu.Lock()
		next := int64(-1)
		if !k.closed && time.Since(f.used) < idle {
			for n := f.at / partSize; n*partSize < min(f.size, f.at+f.reach); n++ {
				if _, here := f.parts[n]; !here && f.getting[n] == nil {
					next = n
					break
				}
			}
		}
		if next < 0 {
			f.running--
			k.mu.Unlock()
			return
		}
		k.mu.Unlock()
		if _, err := f.get(k.ctx, next); err != nil || !k.has(f, next) {
			// The player asks itself if it needs it, and this starts again then.
			k.mu.Lock()
			f.running--
			k.mu.Unlock()
			return
		}
	}
}

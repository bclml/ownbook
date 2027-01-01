// Package keep lets friends hold an encrypted copy of each other's backup, so
// that a fire or theft in one home doesn't take everything.
//
// What arrives was locked by its owner with a key the keeper never has. The
// keeper sees how much there is and when it arrives, and nothing else. The copy
// is an ordinary YourBook backup folder, so it can also be handed over on a
// drive. Nothing in it is ever replaced, except three small files that say how
// to open it.
package keep

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/bclml/yourbook/src/store"
)

const (
	maxFile   = 1 << 30
	patience  = 30 * time.Minute // for one file
	temporary = ".arriving-*"
)

// Small files that change. They are sent every time, after everything else.
var changing = []string{"section", "recovery.sealed", "ownbook-backup"}

var fixed = regexp.MustCompile(`^(pieces/([0-9a-f]{2})/([0-9a-f]{64})|snapshots/[0-9]{8}T[0-9]{6}\.[0-9]{3}Z-[A-Z2-7]{8})$`)

// Good reports whether a name is a file of a backup folder, and safe as a path.
func Good(name string) bool { return goodName(name) }

// Save puts a file in a backup folder, complete or not at all.
func Save(dir, name string, in io.Reader) error {
	if !goodName(name) {
		return errors.New("that isn't part of a backup")
	}
	return save(filepath.Join(dir, filepath.FromSlash(name)), in, -1)
}

// Changes reports whether a file must be copied every time.
func Changes(name string) bool { return slices.Contains(changing, name) }

// Names lists what a complete copy of a folder needs, in the order to copy it:
// a list of files only goes once everything in it is there.
func Names(dir string) ([]string, error) {
	var snapshots, all []string
	err := names(dir, func(name string) error {
		if strings.HasPrefix(name, "snapshots/") {
			snapshots = append(snapshots, name)
		} else {
			all = append(all, name)
		}
		return nil
	})
	return append(append(all, snapshots...), changing...), err
}

// goodName is the only way a name from outside becomes a path.
func goodName(name string) bool {
	if slices.Contains(changing, name) {
		return true
	}
	m := fixed.FindStringSubmatch(name)
	return m != nil && strings.HasPrefix(m[3], m[2])
}

// Room is what a keeper offers a friend.
type Room struct {
	Limit int64 `json:"limit"`
	Used  int64 `json:"used"`
}

// Keeper holds copies for friends.
type Keeper struct {
	// Offer says where a friend's copy goes and how big it may be. 0 is no.
	Offer func(r *http.Request) (dir string, limit int64)

	mu   sync.Mutex
	used map[string]int64 // by folder, once counted
}

// Size adds up a copy.
func (k *Keeper) Size(dir string) (int64, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.size(dir)
}

func (k *Keeper) size(dir string) (int64, error) {
	if n, ok := k.used[dir]; ok {
		return n, nil
	}
	if _, err := os.Stat(dir); err != nil {
		return 0, err // its drive is away, which is not the same as empty
	}
	var n int64
	err := filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil || d.IsDir() {
			return err
		}
		info, err := d.Info()
		if err == nil {
			n += info.Size()
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	if k.used == nil {
		k.used = map[string]int64{}
	}
	k.used[dir] = n
	return n, nil
}

// Forget is for after a copy was deleted.
func (k *Keeper) Forget(dir string) {
	k.mu.Lock()
	delete(k.used, dir)
	k.mu.Unlock()
}

// reserve makes room before anything is written.
func (k *Keeper) reserve(dir string, limit, size int64) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	used, err := k.size(dir)
	if err != nil {
		return err
	}
	if used+size > limit {
		return errFull
	}
	k.used[dir] = used + size
	return nil
}

var errNotThere = errors.New("that file isn't there")

var errFull = errors.New("the room your friend offered is full")

func (k *Keeper) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	control := http.NewResponseController(w)
	control.SetReadDeadline(time.Now().Add(patience))
	control.SetWriteDeadline(time.Now().Add(patience))
	dir, limit := k.Offer(r)
	if limit <= 0 {
		http.Error(w, "no room offered", http.StatusForbidden)
		return
	}
	// Without this, files would go to the folder where the drive should be.
	if _, err := os.Stat(dir); err != nil {
		http.Error(w, "the drive is not connected", http.StatusServiceUnavailable)
		return
	}
	name := r.URL.Query().Get("name")
	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/room":
		used, err := k.Size(dir)
		if err != nil {
			http.Error(w, "the drive is not connected", http.StatusServiceUnavailable)
			return
		}
		fmt.Fprintf(w, "%d %d\n", limit, used)
	case r.Method == http.MethodGet && r.URL.Path == "/list":
		if err := names(dir, func(name string) error {
			_, err := io.WriteString(w, name+"\n")
			return err
		}); err != nil {
			panic(http.ErrAbortHandler) // half a list must not look like a whole one
		}
	case !goodName(name):
		http.Error(w, "not a backup file", http.StatusBadRequest)
	case r.Method == http.MethodGet && r.URL.Path == "/file":
		f, err := os.Open(filepath.Join(dir, filepath.FromSlash(name)))
		if err != nil {
			http.Error(w, "not here", http.StatusNotFound)
			return
		}
		defer f.Close()
		// The size lets the other side notice when something is missing.
		info, err := f.Stat()
		if err != nil {
			http.Error(w, "not here", http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Length", strconv.FormatInt(info.Size(), 10))
		io.Copy(w, f)
	case r.Method == http.MethodPut && r.URL.Path == "/file":
		if err := k.take(dir, limit, name, r); errors.Is(err, errFull) {
			http.Error(w, "full", http.StatusInsufficientStorage)
		} else if err != nil {
			http.Error(w, "could not be saved", http.StatusInternalServerError)
		} else {
			w.WriteHeader(http.StatusNoContent)
		}
	default:
		http.NotFound(w, r)
	}
}

func (k *Keeper) take(dir string, limit int64, name string, r *http.Request) error {
	if r.ContentLength < 0 || r.ContentLength > maxFile {
		return errors.New("bad size")
	}
	to := filepath.Join(dir, filepath.FromSlash(name))
	if _, err := os.Stat(to); err == nil && !slices.Contains(changing, name) {
		return nil // never replaced
	}
	size := r.ContentLength
	if old, err := os.Stat(to); err == nil {
		size -= old.Size()
	}
	if err := k.reserve(dir, limit, size); err != nil {
		return err
	}
	err := save(to, io.LimitReader(r.Body, r.ContentLength), r.ContentLength)
	if err != nil {
		k.Forget(dir) // count again
	}
	return err
}

// save makes a file appear complete or not at all.
func save(to string, in io.Reader, size int64) error {
	if err := os.MkdirAll(filepath.Dir(to), 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(to), temporary)
	if err != nil {
		return err
	}
	n, err := io.Copy(f, in)
	if err == nil && size >= 0 && n != size {
		err = io.ErrUnexpectedEOF
	}
	if err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err == nil {
		err = store.Again(func() error { return os.Rename(f.Name(), to) })
	}
	if err != nil {
		os.Remove(f.Name())
	}
	return err
}

// names lists the files of a store that never change, snapshots first. So
// whoever copies in the other direction knows of every piece they need.
func names(dir string, do func(string) error) error {
	for _, top := range []string{"snapshots", "pieces"} {
		err := filepath.WalkDir(filepath.Join(dir, top), func(path string, d fs.DirEntry, err error) error {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			if err != nil || d.IsDir() {
				return err
			}
			rel, err := filepath.Rel(dir, path)
			if err != nil {
				return err
			}
			if name := filepath.ToSlash(rel); goodName(name) {
				return do(name)
			}
			return nil
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// Friend is the keeper's box, seen from the owner's.
type Friend struct {
	Dial func(ctx context.Context) (net.Conn, error)
	Mbps int // most to send, 0 for no limit
	// Pause reports that something more urgent needs the connection, or is nil.
	Pause func() bool
	// Token is only for a box at home that hands over a whole section.
	Token string
}

func (f Friend) ask(ctx context.Context, method, path string, query url.Values, body io.Reader, size int64) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, "http://box"+path+"?"+query.Encode(), body)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.ContentLength = size
	}
	if f.Token != "" {
		req.Header.Set("Authorization", "Bearer "+f.Token)
	}
	t := &http.Transport{DisableKeepAlives: true, ResponseHeaderTimeout: patience, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) { return f.Dial(ctx) }}
	res, err := t.RoundTrip(req)
	if err != nil {
		return nil, errors.New("your friend's box can't be reached right now")
	}
	if res.StatusCode/100 == 2 {
		return res, nil
	}
	res.Body.Close()
	switch res.StatusCode {
	case http.StatusNotFound:
		return nil, errNotThere
	case http.StatusForbidden:
		return nil, errors.New("your friend has not offered you room yet")
	case http.StatusInsufficientStorage:
		return nil, errFull
	case http.StatusServiceUnavailable:
		return nil, errors.New("the drive at your friend's is not connected")
	}
	return nil, errors.New("your friend's box answered " + res.Status)
}

// Room asks what the friend offers.
func (f Friend) Room(ctx context.Context) (out Room, err error) {
	res, err := f.ask(ctx, http.MethodGet, "/room", nil, nil, 0)
	if err != nil {
		return out, err
	}
	defer res.Body.Close()
	line, _ := io.ReadAll(io.LimitReader(res.Body, 100))
	limit, used, _ := strings.Cut(strings.TrimSpace(string(line)), " ")
	out.Limit, err = strconv.ParseInt(limit, 10, 64)
	if err == nil {
		out.Used, err = strconv.ParseInt(used, 10, 64)
	}
	return out, err
}

func (f Friend) list(ctx context.Context) ([]string, error) {
	res, err := f.ask(ctx, http.MethodGet, "/list", nil, nil, 0)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	var out []string
	in := bufio.NewScanner(res.Body)
	for in.Scan() {
		if goodName(in.Text()) {
			out = append(out, in.Text())
		}
	}
	return out, in.Err()
}

// Send brings the friend's copy up to date with the store in dir. It carries
// on where it stopped, and calls each after every file.
func (f Friend) Send(ctx context.Context, dir string, each func(done, all int)) error {
	have, err := f.list(ctx)
	if err != nil {
		return err
	}
	there := make(map[string]bool, len(have))
	for _, name := range have {
		there[name] = true
	}
	var snapshots, todo []string
	if err := names(dir, func(name string) error {
		switch {
		case there[name]:
		case strings.HasPrefix(name, "snapshots/"):
			snapshots = append(snapshots, name)
		default:
			todo = append(todo, name)
		}
		return nil
	}); err != nil {
		return err
	}
	// A list of files only goes once everything in it is there.
	todo = append(append(todo, snapshots...), changing...)
	for i, name := range todo {
		if err := f.put(ctx, dir, name); err != nil && !(errors.Is(err, fs.ErrNotExist) && slices.Contains(changing, name)) {
			return err
		}
		each(i+1, len(todo))
	}
	return nil
}

func (f Friend) put(ctx context.Context, dir, name string) error {
	in, err := os.Open(filepath.Join(dir, filepath.FromSlash(name)))
	if err != nil {
		return err
	}
	defer in.Close()
	info, err := in.Stat()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, patience)
	defer cancel()
	res, err := f.ask(ctx, http.MethodPut, "/file", url.Values{"name": {name}}, &slow{in: in, mbps: f.Mbps, pause: f.Pause, ctx: ctx}, info.Size())
	if err != nil {
		return err
	}
	return res.Body.Close()
}

// slow leaves room on the line for calls and everything else.
type slow struct {
	in    io.Reader
	mbps  int
	pause func() bool
	ctx   context.Context
}

func (s *slow) Read(p []byte) (int, error) {
	for s.pause != nil && s.pause() {
		select {
		case <-time.After(time.Second):
		case <-s.ctx.Done():
			return 0, s.ctx.Err()
		}
	}
	if s.mbps <= 0 {
		return s.in.Read(p)
	}
	n, err := s.in.Read(p[:min(len(p), 16<<10)])
	select {
	case <-time.After(time.Duration(n) * 8 * time.Microsecond / time.Duration(s.mbps)):
	case <-s.ctx.Done():
		return n, s.ctx.Err()
	}
	return n, err
}

// Fetch brings the whole copy back into a folder. It carries on where it
// stopped. Opening the folder afterwards checks every file in it.
func (f Friend) Fetch(ctx context.Context, dir string, each func(done, all int)) error {
	todo, err := f.list(ctx)
	if err != nil {
		return err
	}
	slices.Reverse(todo) // content first
	todo = append(todo, changing...)
	for i, name := range todo {
		to := filepath.Join(dir, filepath.FromSlash(name))
		if _, err := os.Stat(to); err != nil || slices.Contains(changing, name) {
			err := f.get(ctx, name, to)
			switch {
			case errors.Is(err, errNotThere) && name == changing[2]:
				return errors.New("there is no copy of your backup")
			case errors.Is(err, errNotThere) && slices.Contains(changing[:2], name): // an older backup may not have it
			case err != nil:
				return err
			}
		}
		each(i+1, len(todo))
	}
	return nil
}

func (f Friend) get(ctx context.Context, name, to string) error {
	ctx, cancel := context.WithTimeout(ctx, patience)
	defer cancel()
	res, err := f.ask(ctx, http.MethodGet, "/file", url.Values{"name": {name}}, nil, 0)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	return save(to, io.LimitReader(res.Body, maxFile), res.ContentLength)
}

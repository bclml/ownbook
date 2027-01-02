package replay

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"time"
)

func (k *Keeper) path(f *film, n int64) string {
	return filepath.Join(k.dir, f.name+"-"+strconv.FormatInt(n, 10))
}

// bound ties a part to its place, so that parts can't be swapped.
func (f *film) bound(n int64) []byte { return fmt.Appendf(nil, "%s %d", f.name, n) }

func (k *Keeper) has(f *film, n int64) bool {
	k.mu.Lock()
	defer k.mu.Unlock()
	_, ok := f.parts[n]
	return ok
}

// take reads a part that is here, or gives nil.
func (k *Keeper) take(f *film, n int64) []byte {
	if !k.has(f, n) {
		return nil
	}
	data, err := os.ReadFile(k.path(f, n))
	if err == nil {
		data, err = k.lock.Open(data[:0], nil, data, f.bound(n))
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	if err != nil || int64(len(data)) != f.length(n) {
		k.drop(f, n) // it is fetched again
		return nil
	}
	if _, ok := f.parts[n]; ok {
		f.parts[n] = time.Now()
	}
	return data
}

// put keeps a part. If that fails, the music still plays.
func (k *Keeper) put(f *film, n int64, data []byte) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if _, here := f.parts[n]; here || k.closed || k.films[f.name] != f || int64(len(data)) != f.length(n) {
		return
	}
	f.parts[n] = time.Now()
	k.bytes += int64(len(data))
	k.tidy()
	if _, still := f.parts[n]; !still {
		return // there is no room for it
	}
	err := os.MkdirAll(k.dir, 0o700)
	if err == nil {
		err = os.WriteFile(k.path(f, n), k.lock.Seal(nil, nil, data, f.bound(n)), 0o600)
	}
	if err != nil {
		k.drop(f, n)
	}
}

// drop needs the lock.
func (k *Keeper) drop(f *film, n int64) {
	if _, ok := f.parts[n]; !ok {
		return
	}
	delete(f.parts, n)
	k.bytes -= f.length(n)
	_ = os.Remove(k.path(f, n)) // the next start deletes the folder anyway
}

// forget drops everything of one film.
func (k *Keeper) forget(f *film) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.lose(f)
}

func (k *Keeper) lose(f *film) { // needs the lock
	for n := range f.parts {
		k.drop(f, n)
	}
	if k.films[f.name] == f {
		delete(k.films, f.name)
	}
}

// room is how much may be kept: never more than a tenth of what is free, so
// that a full phone doesn't get fuller.
func (k *Keeper) room() int64 {
	if k.free != nil {
		if free := k.free(k.dir); free >= 0 {
			return min(mostKept, (free+k.bytes)/10)
		}
	}
	return mostKept / 8
}

// tidy drops what is old, and then what was played longest ago. It needs the
// lock.
func (k *Keeper) tidy() {
	for _, f := range k.films {
		if time.Since(f.used) > keepFor {
			k.lose(f)
		}
	}
	room := k.room()
	if k.bytes <= room {
		return
	}
	for k.bytes > room-room/10 { // a bit more, so this isn't needed for each part
		var oldest *film
		var which int64
		var when time.Time
		for _, f := range k.films {
			for n, used := range f.parts {
				if oldest == nil || used.Before(when) {
					oldest, which, when = f, n, used
				}
			}
		}
		if oldest == nil {
			return
		}
		k.drop(oldest, which)
	}
}

// reader plays a film from its parts.
type reader struct {
	f     *film
	ctx   context.Context
	size  int64
	eager bool // a song, which is small enough to fetch at once

	at, played int64
	n          int64
	held       []byte
}

func (r *reader) Seek(offset int64, whence int) (int64, error) {
	switch whence {
	case io.SeekCurrent:
		offset += r.at
	case io.SeekEnd:
		offset += r.size
	}
	if offset < 0 {
		return 0, errors.New("before the start")
	}
	r.at = offset
	return offset, nil
}

func (r *reader) Read(p []byte) (int, error) {
	if r.at >= r.size {
		return 0, io.EOF
	}
	if n := r.at / partSize; r.held == nil || r.n != n {
		reach := int64(little)
		if r.eager || r.played >= serious {
			reach = ahead
		}
		r.f.playing(r.at, reach)
		data, err := r.f.get(r.ctx, n)
		if err != nil {
			return 0, err
		}
		r.held, r.n = data, n
	}
	got := copy(p, r.held[r.at%partSize:])
	r.at += int64(got)
	r.played += int64(got)
	return got, nil
}

// catcher takes an answer that would otherwise go to the page.
type catcher struct {
	header http.Header
	code   int
	data   []byte
	most   int
}

func (c *catcher) Header() http.Header { return c.header }

func (c *catcher) WriteHeader(code int) {
	if c.code == 0 && code >= 200 {
		c.code = code
	}
}

func (c *catcher) Write(p []byte) (int, error) {
	c.WriteHeader(http.StatusOK)
	if c.code != http.StatusPartialContent || len(c.data)+len(p) > c.most {
		return 0, errors.New("not needed") // such as a whole film
	}
	c.data = append(c.data, p...)
	return len(p), nil
}

// part checks that the answer is what was asked for.
func (c *catcher) part(from, to int64) (*part, error) {
	if c.code != http.StatusPartialContent {
		return nil, refused{c.code}
	}
	var start, end, size int64
	if _, err := fmt.Sscanf(c.header.Get("Content-Range"), "bytes %d-%d/%d", &start, &end, &size); err != nil ||
		start != from || size < 1 || end != min(to, size)-1 || int64(len(c.data)) != end-start+1 {
		return nil, errors.New("only some of it arrived")
	}
	return &part{code: c.code, header: c.header, size: size, data: c.data}, nil
}

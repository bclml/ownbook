package box

import (
	"context"
	"errors"
	"io"
	"net/http"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/bclml/yourbook/src/backup"
	"github.com/bclml/yourbook/src/talk"
)

// KeepShared copies a friend's photo or video into this person's own library,
// if the friend allowed that. To pass on something that is free to share,
// people keep it first and post it from there, so each copy helps to carry the
// load.
func (b *Box) KeepShared(ctx context.Context, author talk.PersonID, post, message string, n int) (string, error) {
	kind, from, err := b.talk.MayKeep(author, post, message, n)
	if err != nil {
		return "", err
	}
	b.storing.RLock()
	defer b.storing.RUnlock()
	store, err := b.mainStore()
	if err != nil {
		return "", err
	}
	name := from + " " + time.Now().Format("2006-01-02 150405")
	if kind == talk.Video {
		name += ".mp4"
	} else {
		name += ".jpg"
	}
	name = path.Base(strings.ReplaceAll(name, `\`, "/"))
	out, in := io.Pipe()
	done := make(chan error, 1)
	go func() {
		w := &intoPipe{w: in, header: http.Header{}}
		r, err := http.NewRequestWithContext(ctx, http.MethodGet, "/", nil)
		if err == nil {
			if message != "" {
				err = b.talk.ServeMessageMedia(w, r, author, message, n)
			} else {
				err = b.talk.ServeMedia(w, r, author, post, n)
			}
		}
		if err == nil && w.short() {
			err = errors.New("the connection to your friend's box stopped")
		}
		in.CloseWithError(err)
		done <- err
	}()
	f := backup.File{Path: name, Size: -1, Modified: time.Now().UTC()}
	_, err = backup.Fill(ctx, &f, out, store)
	out.Close()
	if err = errors.Join(err, <-done); err != nil {
		return "", err
	}
	if f.Size == 0 {
		return "", errors.New("nothing arrived")
	}
	snap := backup.Snapshot{Source: "shared", Import: "Shared with me", Time: time.Now().UTC(), Files: []backup.File{f}}
	if _, err := store.Save(snap); err != nil {
		return "", err
	}
	l, err := b.Library()
	if err != nil {
		return "", err
	}
	return l.IDOf(f), nil
}

// intoPipe collects what would go to a browser.
type intoPipe struct {
	w      io.Writer
	header http.Header
	want   string
	n      int64
	bad    bool // it was an answer about a problem
}

func (p *intoPipe) Header() http.Header { return p.header }
func (p *intoPipe) WriteHeader(code int) {
	p.want, p.bad = p.header.Get("Content-Length"), code != http.StatusOK
}
func (p *intoPipe) Write(b []byte) (int, error) {
	n, err := p.w.Write(b)
	p.n += int64(n)
	return n, err
}

// short reports that less arrived than was promised, or something else.
func (p *intoPipe) short() bool { return p.bad || p.want != "" && p.want != strconv.FormatInt(p.n, 10) }

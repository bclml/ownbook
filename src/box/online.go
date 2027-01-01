package box

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/bclml/yourbook/src/backup"
	"github.com/bclml/yourbook/src/media"
	"github.com/bclml/yourbook/src/online"
	"github.com/bclml/yourbook/src/talk"
)

const (
	copyEvery = 24 * time.Hour
	copyTurn  = time.Hour // then other backups get a turn
	retryCopy = time.Hour
)

// Online is this person's accounts on other sites.
func (b *Box) Online() *online.Service { return b.online }

// webClient reaches other sites. Redirects may not leave https.
func webClient() *http.Client {
	return &http.Client{CheckRedirect: func(r *http.Request, via []*http.Request) error {
		if r.URL.Scheme != "https" || len(via) > 5 {
			return errors.New("the site sent us somewhere unsafe")
		}
		return nil
	}}
}

// CopyOnline backs up one account's files. It returns true if there is more.
func (b *Box) CopyOnline(ctx context.Context, id string) (more bool, err error) {
	files := 0
	err = b.exclusive(func() error {
		store, err := b.mainStore()
		if err != nil {
			return err
		}
		source, err := b.online.SourceOf(id)
		if err != nil {
			return err
		}
		var before *backup.Snapshot
		all, _, err := store.Heads()
		if err != nil {
			return err
		}
		for _, h := range slices.Backward(all) {
			if h.Source != source {
				continue
			}
			if snap, err := store.Snapshot(h.ID); err == nil {
				before = &snap
				break
			}
		}
		var snap backup.Snapshot
		var changed bool
		snap, changed, more, err = b.online.Copy(ctx, id, before, store, time.Now().Add(copyTurn))
		if err != nil {
			return err
		}
		files = len(snap.Files)
		more = more && changed // a round that brought nothing would go on forever
		if changed {
			if _, err := store.Save(snap); err != nil {
				more = false
				return err
			}
		}
		if n := len(snap.Problems); n > 0 {
			return fmt.Errorf("%d files could not be copied, such as %s: %s", n, snap.Problems[0].Path, snap.Problems[0].Reason)
		}
		return nil
	})
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	if !more || err != nil {
		err = errors.Join(err, b.online.Note(id, files, err))
	}
	return more, err
}

// onlineLoop copies each account once a day.
func (b *Box) onlineLoop(ctx context.Context) {
	tried := map[string]time.Time{}
	tick := time.NewTicker(time.Minute)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		if _, err := b.mainStore(); err != nil {
			continue
		}
		for _, a := range b.online.Due(copyEvery) {
			if time.Since(tried[a.ID]) < retryCopy || b.Status().Busy {
				continue
			}
			more, err := b.CopyOnline(ctx, a.ID)
			if !more {
				tried[a.ID] = time.Now()
			}
			if err != nil && ctx.Err() == nil {
				b.log.Warn("copy from an online account", "site", a.Site, "error", err)
			}
		}
	}
}

// PublishAlso posts to friends, and to other sites the person chose for this
// post. Nothing is posted anywhere if one of the sites would refuse it.
func (b *Box) PublishAlso(ctx context.Context, body string, items, accounts []string, allow talk.Allow, more talk.Extra) (talk.Post, []online.Sent, error) {
	body = strings.TrimSpace(body)
	out := online.Outgoing{Body: body}
	if len(accounts) > 0 && (more.Story || len(more.Poll) > 0) {
		return talk.Post{}, nil, errors.New("stories and polls are only for friends here; leave the other sites out")
	}
	if len(accounts) > 0 {
		if b.isYoung() {
			return talk.Post{}, nil, errYoung
		}
		kinds, err := b.kindsOf(items)
		if err != nil {
			return talk.Post{}, nil, err
		}
		for i, kind := range kinds {
			if kind != talk.Medium(media.Photo) {
				return talk.Post{}, nil, errors.New("other sites only get text and photos from here; leave the videos out, or post them there yourself")
			}
			in, err := b.forFriends(items[i])
			if err != nil {
				return talk.Post{}, nil, err
			}
			photo, err := io.ReadAll(io.LimitReader(in, 20<<20))
			if err = errors.Join(err, in.Close()); err != nil {
				return talk.Post{}, nil, err
			}
			out.Photos = append(out.Photos, photo)
		}
		if err := b.online.Check(accounts, body, len(out.Photos)); err != nil {
			return talk.Post{}, nil, err
		}
	}
	p, err := b.publish(body, items, allow, more)
	if err != nil || len(accounts) == 0 {
		return p, nil, err
	}
	sent := b.online.Post(ctx, accounts, out)
	if err := b.online.Remember(p.ID, sent); err != nil {
		b.log.Warn("remember posts on other sites", "error", err)
	}
	return p, sent, nil
}

var errYoung = errors.New("a young person's posts stay between friends, where nobody can save or share them")

func (b *Box) isYoung() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.young
}

// ForElsewhere opens one of this person's own photos or videos to share with
// another app.
func (b *Box) ForElsewhere(id string) (io.ReadSeekCloser, error) {
	if b.isYoung() {
		return nil, errYoung
	}
	return b.forFriends(id)
}

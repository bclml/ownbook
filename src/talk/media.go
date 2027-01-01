package talk

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/bclml/ownbook/src/share"
)

// Photos and videos in posts are only for looking at. A friend's box fetches
// them from the author's box every time and never keeps them, so there is
// nothing to pass on, and taking a post back works at once.

const stalled = time.Minute

func (s *Service) sendMedia(w http.ResponseWriter, r *http.Request, _ PersonID) {
	n, err := strconv.Atoi(r.URL.Query().Get("n"))
	if err == nil {
		err = s.serveOwn(w, r, r.URL.Query().Get("post"), n)
	}
	if err != nil {
		http.Error(w, "not available", http.StatusNotFound)
	}
}

func (s *Service) serveOwn(w http.ResponseWriter, r *http.Request, post string, n int) error {
	s.mu.Lock()
	p := s.posts[messageKey{s.me, post}]
	s.mu.Unlock()
	if p.Removed || n < 0 || n >= len(p.Items) || len(p.Items) != len(p.Media) {
		return errors.New("no such photo or video")
	}
	content, err := s.library(p.Items[n])
	if err != nil {
		return err
	}
	defer content.Close()
	w.Header().Set("Content-Type", p.Media[n].contentType())
	http.ServeContent(steady{w}, r, "", time.Time{}, content)
	return nil
}

// steady lets a long video take its time, but gives up on a viewer who stopped
// receiving.
type steady struct{ http.ResponseWriter }

func (s steady) Write(p []byte) (int, error) {
	http.NewResponseController(s.ResponseWriter).SetWriteDeadline(time.Now().Add(stalled))
	return s.ResponseWriter.Write(p)
}

// ServeMedia shows a photo or video from a post to the person at this box.
func (s *Service) ServeMedia(w http.ResponseWriter, r *http.Request, author PersonID, post string, n int) error {
	if author == s.me {
		return s.serveOwn(w, r, post, n)
	}
	s.mu.Lock()
	p := s.posts[messageKey{author, post}]
	s.mu.Unlock()
	if p.Removed || n < 0 || n >= len(p.Media) {
		return errors.New("no such photo or video")
	}
	friends, err := s.friends()
	if err != nil {
		return err
	}
	c, ok := friends[author]
	if !ok {
		return errors.New("you are not friends")
	}
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	query := url.Values{"post": {post}, "n": {strconv.Itoa(n)}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://box/media?"+query.Encode(), nil)
	if err != nil {
		return err
	}
	if part := r.Header.Get("Range"); part != "" {
		req.Header.Set("Range", part)
	}
	res, err := s.transport(c, share.Photos).RoundTrip(req)
	if err != nil {
		return errors.New("your friend's box can't be reached right now")
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK && res.StatusCode != http.StatusPartialContent {
		return fmt.Errorf("your friend's box answered %s", res.Status)
	}
	// Whatever a friend's box sends, the browser treats it only as the photo or
	// video the post promised.
	for _, name := range []string{"Content-Length", "Content-Range", "Accept-Ranges"} {
		if v := res.Header.Get(name); v != "" {
			w.Header().Set(name, v)
		}
	}
	w.Header().Set("Content-Type", p.Media[n].contentType())
	w.WriteHeader(res.StatusCode)
	quiet := time.AfterFunc(stalled, cancel)
	defer quiet.Stop()
	io.Copy(w, tick{res.Body, quiet})
	return nil
}

// tick puts off giving up each time something arrives.
type tick struct {
	io.Reader
	quiet *time.Timer
}

func (t tick) Read(p []byte) (int, error) {
	n, err := t.Reader.Read(p)
	t.quiet.Reset(stalled)
	return n, err
}

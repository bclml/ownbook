package talk

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"time"

	"github.com/bclml/yourbook/src/share"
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
	if p.Removed || p.over() {
		return errors.New("no such photo or video")
	}
	return s.show(w, r, p.Media, p.Items, n)
}

// sendMessageMedia only answers the people the message was sent to.
func (s *Service) sendMessageMedia(w http.ResponseWriter, r *http.Request, from PersonID) {
	m, ok := s.message(s.me, r.URL.Query().Get("message"))
	n, err := strconv.Atoi(r.URL.Query().Get("n"))
	if err != nil || !ok || !slices.Contains(m.To, from) || s.show(w, r, m.Media, m.Items, n) != nil {
		http.Error(w, "not available", http.StatusNotFound)
	}
}

func (s *Service) message(from PersonID, id string) (Message, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := slices.IndexFunc(s.messages, func(m Message) bool { return m.From == from && m.ID == id })
	if i < 0 {
		return Message{}, false
	}
	return s.messages[i], true
}

func (s *Service) show(w http.ResponseWriter, r *http.Request, media []Medium, items []string, n int) error {
	if n < 0 || n >= len(items) || len(items) != len(media) {
		return errors.New("no such photo or video")
	}
	content, err := s.library(items[n])
	if err != nil {
		return err
	}
	defer content.Close()
	w.Header().Set("Content-Type", media[n].contentType())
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
	return s.fetch(w, r, author, share.Photos, "/media", url.Values{"post": {post}, "n": {strconv.Itoa(n)}}, p.Media[n].only)
}

// ServeMessageMedia shows a photo or video from a chat message.
func (s *Service) ServeMessageMedia(w http.ResponseWriter, r *http.Request, from PersonID, id string, n int) error {
	m, ok := s.message(from, id)
	if !ok || n < 0 || n >= len(m.Media) {
		return errors.New("no such photo or video")
	}
	if from == s.me {
		return s.show(w, r, m.Media, m.Items, n)
	}
	return s.fetch(w, r, from, share.Messages, "/media", url.Values{"message": {id}, "n": {strconv.Itoa(n)}}, m.Media[n].only)
}

// only makes a browser treat whatever arrives as this kind.
func (m Medium) only(h http.Header) { h.Set("Content-Type", m.contentType()) }

// fetch passes on a photo, video or file from its author's box. As sets what
// the browser may do with it.
func (s *Service) fetch(w http.ResponseWriter, r *http.Request, author PersonID, f share.Feature, path string, query url.Values, as func(http.Header)) error {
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
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://box"+path+"?"+query.Encode(), nil)
	if err != nil {
		return err
	}
	if part := r.Header.Get("Range"); part != "" {
		req.Header.Set("Range", part)
	}
	res, err := s.transport(c, f).RoundTrip(req)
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
	as(w.Header())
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

// MayKeep reports what a photo or video is, and who it is from, if its owner
// lets others save it.
func (s *Service) MayKeep(author PersonID, post, message string, n int) (kind Medium, from string, err error) {
	friends, err := s.friends()
	if err != nil {
		return "", "", err
	}
	c, ok := friends[author]
	var media []Medium
	var allow Allow
	if message != "" {
		m, found := s.message(author, message)
		media, allow, ok = m.Media, m.Allow, ok && found
	} else {
		s.mu.Lock()
		p := s.posts[messageKey{author, post}]
		s.mu.Unlock()
		media, allow = p.Media, p.Allow
	}
	if !ok || n < 0 || n >= len(media) {
		return "", "", errors.New("no such photo or video")
	}
	if allow != MaySave && allow != MayShare {
		return "", "", errors.New("this is only for looking at")
	}
	return media[n], c.Name(), nil
}

// Me is the person this belongs to.
func (s *Service) Me() PersonID { return s.me }

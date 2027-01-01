package podcast

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"slices"
	"time"

	"github.com/bclml/yourbook/src/store"
)

// Fetch downloads an episode. Only one comes at a time, so it waits for its turn.
func (s *Service) Fetch(ctx context.Context, show, episode string) error {
	s.fetching.Lock()
	defer s.fetching.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	address := ""
	if o := s.show(show); o != nil {
		for _, e := range o.Episodes {
			if e.ID == episode {
				if e.Here {
					s.mu.Unlock()
					return nil // it came while this waited
				}
				address = e.URL
			}
		}
	}
	if address != "" {
		s.busy = episode
	}
	s.mu.Unlock()
	if address == "" {
		return errors.New("that episode is gone")
	}
	err := s.fetch(ctx, address, s.file(show, episode))
	s.mu.Lock()
	defer s.mu.Unlock()
	s.busy = ""
	o := s.show(show)
	if o == nil {
		return errors.Join(err, s.drop(show, episode))
	}
	if err != nil {
		o.Problem = err.Error()
		s.later[episode] = time.Now().Add(time.Hour)
		return err
	}
	for i := range o.Episodes {
		if o.Episodes[i].ID == episode {
			o.Episodes[i].Here = true
		}
	}
	return s.save()
}

func (s *Service) fetch(ctx context.Context, address, path string) error {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Hour)
	defer cancel()
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return err
	}
	res, err := s.get(ctx, address)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	out, err := os.Create(path + ".part")
	if err != nil {
		return err
	}
	n, err := io.Copy(out, io.LimitReader(res.Body, maxEpisode))
	if err == nil && (n == 0 || res.ContentLength > 0 && n != res.ContentLength) {
		err = errors.New("the download stopped early")
	}
	if err = errors.Join(err, out.Close()); err != nil {
		return errors.Join(err, os.Remove(path+".part"))
	}
	return store.Again(func() error { return os.Rename(path+".part", path) })
}

func (s *Service) drop(show, episode string) error {
	if err := os.Remove(s.file(show, episode)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// Mark remembers how far someone listened. A finished episode gives its room
// back.
func (s *Service) Mark(show, episode string, at int, done, forget bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	o := s.show(show)
	if o == nil {
		return errors.New("you don't follow that one")
	}
	for i := range o.Episodes {
		e := &o.Episodes[i]
		if e.ID != episode {
			continue
		}
		e.At, e.Done = max(0, at), done
		if forget || done {
			err := s.drop(show, episode)
			if err != nil && forget {
				return err
			}
			e.Here = err != nil // while it is still open, it can't go
		}
	}
	return s.save()
}

// Change sets how many new episodes are downloaded, or stops following with -1.
func (s *Service) Change(show string, keep int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	o := s.show(show)
	if o == nil {
		return errors.New("you don't follow that one")
	}
	if keep < 0 {
		var errs []error
		for _, e := range o.Episodes {
			if e.Here {
				errs = append(errs, s.drop(show, e.ID))
			}
		}
		s.shows = slices.DeleteFunc(s.shows, func(o Show) bool { return o.ID == show })
		return errors.Join(append(errs, s.save())...)
	}
	o.Keep = min(keep, 20)
	s.nudge()
	return s.save()
}

// Serve plays an episode, from here or from the maker's server.
func (s *Service) Serve(w http.ResponseWriter, r *http.Request, show, episode string) error {
	s.mu.Lock()
	var e Episode
	if o := s.show(show); o != nil {
		for _, one := range o.Episodes {
			if one.ID == episode {
				e = one
			}
		}
	}
	s.mu.Unlock()
	if e.ID == "" {
		return errors.New("that episode is gone")
	}
	w.Header().Set("Content-Type", e.Kind)
	// A file that got lost is no reason to be silent: its maker has it too.
	if in, err := os.Open(s.file(show, episode)); err == nil && e.Here {
		defer in.Close()
		http.ServeContent(w, r, "", e.Date, in)
		return nil
	}
	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, e.URL, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "YourBook")
	if part := r.Header.Get("Range"); part != "" {
		req.Header.Set("Range", part)
	}
	res, err := s.client.Do(req)
	if err != nil {
		return errors.New("the podcast's server can't be reached")
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK && res.StatusCode != http.StatusPartialContent {
		return fmt.Errorf("the podcast's server refused (%d)", res.StatusCode)
	}
	for _, h := range []string{"Content-Length", "Content-Range", "Accept-Ranges"} {
		if v := res.Header.Get(h); v != "" {
			w.Header().Set(h, v)
		}
	}
	w.WriteHeader(res.StatusCode)
	_, _ = io.Copy(w, res.Body) // the listener can stop at any time
	return nil
}

package watch

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/bclml/yourbook/src/channel"
)

// reader plays a video from its pieces.
type reader struct {
	v    *video
	ctx  context.Context
	at   int64
	n    int64
	held []byte // piece n, unlocked
}

func (r *reader) Seek(offset int64, whence int) (int64, error) {
	switch whence {
	case io.SeekCurrent:
		offset += r.at
	case io.SeekEnd:
		offset += r.v.size
	}
	if offset < 0 {
		return 0, errors.New("before the start")
	}
	r.at = offset
	return offset, nil
}

func (r *reader) Read(p []byte) (int, error) {
	if r.at >= r.v.size {
		return 0, io.EOF
	}
	n := r.at / channel.PieceSize
	if r.held == nil || r.n != n {
		data, err := r.v.piece(r.ctx, n)
		if err != nil {
			return 0, err
		}
		if err := channel.Keystream(r.v.key, n*channel.PieceSize, data); err != nil {
			return 0, err
		}
		r.held, r.n = data, n
		// The next ones are fetched meanwhile, so it doesn't stall.
		for next := n + 1; next <= n+2 && next < int64(len(r.v.sums)); next++ {
			go r.v.piece(r.ctx, next)
		}
	}
	got := copy(p, r.held[r.at%channel.PieceSize:])
	r.at += int64(got)
	return got, nil
}

// Play sends a video to this person's browser.
func (s *Service) Play(w http.ResponseWriter, r *http.Request, channelID, videoID string) error {
	v, err := s.start(r.Context(), channelID, videoID)
	if errors.Is(err, errDirect) {
		return s.direct(w, r, channelID, "/api/watch?id="+url.QueryEscape(videoID), "video/")
	}
	if err != nil {
		return err
	}
	if v.info.Type != "video/mp4" && v.info.Type != "video/webm" {
		return errors.New("that is not a video")
	}
	w.Header().Set("Content-Type", v.info.Type)
	http.ServeContent(w, r, "", time.Time{}, &reader{v: v, ctx: r.Context()})
	return nil
}

// Ad sends a sponsor's clip, which always comes from the channel.
func (s *Service) Ad(w http.ResponseWriter, r *http.Request, channelID, ad string) error {
	return s.direct(w, r, channelID, "/api/watch?id="+url.QueryEscape(ad), "video/")
}

// Thumb sends a video's picture.
func (s *Service) Thumb(w http.ResponseWriter, r *http.Request, channelID, videoID string) error {
	return s.direct(w, r, channelID, "/api/thumb?id="+url.QueryEscape(videoID), "image/jpeg")
}

// direct passes something on from the channel, if it is of the expected kind.
func (s *Service) direct(w http.ResponseWriter, r *http.Request, channelID, path, kind string) error {
	f, err := s.followed(channelID)
	if err != nil {
		return err
	}
	client, base, err := s.reach(f)
	if err != nil {
		return err
	}
	long := *client
	long.Timeout = 0
	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, base+path, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+f.Secret)
	if part := r.Header.Get("Range"); part != "" {
		req.Header.Set("Range", part)
	}
	res, err := long.Do(req)
	if err != nil {
		return errors.New("that channel can't be reached right now")
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK && res.StatusCode != http.StatusPartialContent || !strings.HasPrefix(res.Header.Get("Content-Type"), kind) {
		return errors.New("the channel doesn't show this to you")
	}
	for _, name := range []string{"Content-Type", "Content-Length", "Content-Range", "Accept-Ranges"} {
		if h := res.Header.Get(name); h != "" {
			w.Header().Set(name, h)
		}
	}
	w.WriteHeader(res.StatusCode)
	io.Copy(w, res.Body)
	return nil
}

// Seen reports what was watched to the channel, with how much friends helped.
func (s *Service) Seen(ctx context.Context, channelID string, in channel.Seen) error {
	s.mu.Lock()
	v := s.open[channelID+in.Video]
	s.mu.Unlock()
	if v != nil {
		v.mu.Lock()
		in.Spread, v.helped = v.helped, 0
		v.mu.Unlock()
	}
	var out struct{}
	return s.Tell(ctx, channelID, "/api/seen", in, &out)
}

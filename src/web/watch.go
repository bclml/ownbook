package web

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/bclml/yourbook/src/box"
	"github.com/bclml/yourbook/src/channel"
	"github.com/bclml/yourbook/src/talk"
	"github.com/bclml/yourbook/src/watch"
)

type watchRequest struct {
	Address string `json:"address"`
	Channel string `json:"channel"`
	Video   string `json:"video"`
	List    string `json:"list"`
	Days    int    `json:"days"`
	Body    string `json:"body"`
	Code    string `json:"code"`
	Item    string `json:"item"`
}

type watching struct {
	watch.View
	Own bool `json:"own"` // this person has a channel on this box
}

// studioPath is where the page's own studio talks to the channel on this box.
const studioPath = "/api/channel/"

// watching adds creators' channels, both for viewers and for creators.
func (s *Server) watching(mux *http.ServeMux) {
	mux.Handle("GET /studio/", http.StripPrefix("/studio", channel.Site()))
	mux.HandleFunc(studioPath, func(w http.ResponseWriter, r *http.Request) {
		b, err := s.house.Box(signedIn(r.Context()))
		if err != nil {
			answer(w, http.StatusUnauthorized, map[string]string{"error": "sign in first"})
			return
		}
		c := b.Channel()
		if c == nil {
			answer(w, http.StatusNotFound, map[string]string{"error": "you have no channel on this box"})
			return
		}
		http.StripPrefix(strings.TrimSuffix(studioPath, "/"), c.Studio()).ServeHTTP(w, r)
	})

	read := func(path string, do func(*box.Box, http.ResponseWriter, *http.Request) error) {
		mux.HandleFunc("GET /api/"+path, func(w http.ResponseWriter, r *http.Request) {
			b, err := s.house.Box(signedIn(r.Context()))
			if err == nil {
				err = do(b, w, r)
			}
			if err != nil {
				answer(w, http.StatusUnprocessableEntity, map[string]string{"error": err.Error()})
			}
		})
	}
	read("watch-list", func(b *box.Box, w http.ResponseWriter, _ *http.Request) error {
		answer(w, http.StatusOK, watching{b.Watch().View(), b.Channel() != nil})
		return nil
	})
	read("watch-video", func(b *box.Box, w http.ResponseWriter, r *http.Request) error {
		q := r.URL.Query()
		if ad := q.Get("ad"); ad != "" {
			return b.Watch().Ad(w, r, q.Get("channel"), ad)
		}
		return b.Watch().Play(w, r, q.Get("channel"), q.Get("video"))
	})
	read("watch-thumb", func(b *box.Box, w http.ResponseWriter, r *http.Request) error {
		return b.Watch().Thumb(w, r, r.URL.Query().Get("channel"), r.URL.Query().Get("video"))
	})

	act(s, mux, "watch-ad", func(ctx context.Context, b *box.Box, in watchRequest) (*channel.Ad, error) {
		var ad *channel.Ad
		err := b.Watch().Tell(ctx, in.Channel, "/api/ad?video="+safe(in.Video), nil, &ad)
		return ad, err
	})
	act(s, mux, "watch-seen", func(ctx context.Context, b *box.Box, in struct {
		Channel string `json:"channel"`
		channel.Seen
	}) (none, error) {
		return none{}, b.Watch().Seen(ctx, in.Channel, in.Seen)
	})
	act(s, mux, "watch-follow", func(ctx context.Context, b *box.Box, in watchRequest) (named, error) {
		id, err := b.Watch().Follow(ctx, in.Address, false)
		if err != nil {
			return named{}, err
		}
		return named{ID: id}, b.Watch().Refresh(ctx, id)
	})
	act(s, mux, "watch-open", func(ctx context.Context, b *box.Box, in talk.Link) (none, error) {
		return none{}, b.OpenShared(ctx, in)
	})
	act(s, mux, "watch-page", func(_ context.Context, b *box.Box, in watchRequest) (map[string]string, error) {
		address, err := b.Watch().Page(in.Channel, in.Video)
		return map[string]string{"url": address}, err
	})
	act(s, mux, "watch-code", func(ctx context.Context, b *box.Box, in watchRequest) (none, error) {
		var ignored none
		if err := b.Watch().Tell(ctx, in.Channel, "/api/ticket", map[string]string{"code": in.Code}, &ignored); err != nil {
			return none{}, err
		}
		return none{}, b.Watch().Refresh(ctx, in.Channel)
	})
	act(s, mux, "watch-report", func(ctx context.Context, b *box.Box, in watchRequest) (none, error) {
		var ignored none
		return none{}, b.Watch().Tell(ctx, in.Channel, "/api/report", map[string]string{"video": in.Video, "why": in.Body}, &ignored)
	})
	act(s, mux, "watch-share", func(_ context.Context, b *box.Box, in watchRequest) (talk.Post, error) {
		return b.ShareVideo(in.Channel, in.Video, strings.TrimSpace(in.Body))
	})
	act(s, mux, "watch-settings", func(_ context.Context, b *box.Box, in watch.Settings) (none, error) { return none{}, b.Watch().Set(in) })
	for path, do := range map[string]func(context.Context, *watch.Service, watchRequest) error{
		"watch-unfollow": func(_ context.Context, w *watch.Service, in watchRequest) error { return w.Unfollow(in.Channel) },
		"watch-refresh":  func(ctx context.Context, w *watch.Service, in watchRequest) error { return w.Refresh(ctx, in.Channel) },
		"watch-keep":     func(_ context.Context, w *watch.Service, in watchRequest) error { return w.Keep(in.List, in.Days) },
	} {
		act(s, mux, path, func(ctx context.Context, b *box.Box, in watchRequest) (none, error) {
			return none{}, do(ctx, b.Watch(), in)
		})
	}
	act(s, mux, "channel-start", func(_ context.Context, b *box.Box, _ none) (none, error) { return none{}, b.StartChannel() })
	act(s, mux, "channel-add", func(_ context.Context, b *box.Box, in watchRequest) (channel.Video, error) {
		if in.Item == "" {
			return channel.Video{}, errors.New("choose a video")
		}
		v, err := b.AddToChannel(in.Item)
		v.Key = nil
		return v, err
	})
}

// safe keeps only what an ID can hold.
func safe(id string) string {
	return strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' || r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z' {
			return r
		}
		return -1
	}, id)
}

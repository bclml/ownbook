package watch

import (
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"github.com/bclml/yourbook/src/channel"
	"github.com/bclml/yourbook/src/netinfo"
	"github.com/bclml/yourbook/src/share"
)

// limit spreads what is sent to friends over time, so that it doesn't use up
// the whole connection.
type limit struct {
	mu    sync.Mutex
	rate  float64 // bytes per second, 0 for no limit
	ready time.Time
}

func (l *limit) set(megabits int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.rate = float64(megabits) * 1e6 / 8
}

// take says how long to wait before sending n bytes.
func (l *limit) take(n int) time.Duration {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.rate == 0 {
		return 0
	}
	now := time.Now()
	if l.ready.Before(now) {
		l.ready = now
	}
	wait := l.ready.Sub(now)
	l.ready = l.ready.Add(time.Duration(float64(n) / l.rate * float64(time.Second)))
	return wait
}

// serve answers friends: with pieces of videos kept here, and with this
// person's own channel.
func (s *Service) serve() error {
	l, err := s.node.Listen(share.Watch)
	if err != nil {
		return err
	}
	mux := http.NewServeMux()
	// kept finds a whole or partial copy that may be passed on.
	kept := func(r *http.Request) (Copy, bool) {
		list := r.URL.Query().Get("list")
		s.mu.Lock()
		defer s.mu.Unlock()
		c := s.s.Copies[list]
		if c == nil || !s.s.Settings.Help || netinfo.Metered() || !validName(list) {
			return Copy{}, false
		}
		return *c, true
	}
	mux.HandleFunc("GET /have", func(w http.ResponseWriter, r *http.Request) {
		if _, ok := kept(r); !ok {
			http.NotFound(w, r)
		}
	})
	send := func(w http.ResponseWriter, r *http.Request, name string) {
		c, ok := kept(r)
		if !ok {
			http.NotFound(w, r)
			return
		}
		data, err := os.ReadFile(filepath.Join(s.folder(c.List), name))
		if err != nil {
			http.NotFound(w, r)
			return
		}
		wait := s.speed.take(len(data))
		if wait > 5*time.Second {
			http.Error(w, "busy", http.StatusServiceUnavailable)
			return
		}
		select {
		case <-time.After(wait):
		case <-r.Context().Done():
			return
		}
		w.Write(data)
	}
	mux.HandleFunc("GET /list", func(w http.ResponseWriter, r *http.Request) { send(w, r, "list") })
	mux.HandleFunc("GET /piece", func(w http.ResponseWriter, r *http.Request) {
		n, err := strconv.ParseUint(r.URL.Query().Get("n"), 10, 32)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		send(w, r, strconv.FormatUint(n, 10))
	})
	mux.HandleFunc("GET /key", func(w http.ResponseWriter, r *http.Request) {
		if c, ok := kept(r); ok && len(c.Key) == 32 {
			w.Write(c.Key)
			return
		}
		http.NotFound(w, r)
	})
	mux.HandleFunc("/channel/", func(w http.ResponseWriter, r *http.Request) {
		var c *channel.Channel
		if c = s.own(); c == nil {
			http.NotFound(w, r)
			return
		}
		http.StripPrefix("/channel", c.Viewers()).ServeHTTP(w, r)
	})
	s.server = &http.Server{
		ReadHeaderTimeout: 15 * time.Second, IdleTimeout: time.Minute, MaxHeaderBytes: 8 << 10,
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			at, err := netip.ParseAddrPort(r.RemoteAddr)
			if err == nil {
				if _, ok := s.node.FriendAt(at.Addr(), share.Watch); ok {
					mux.ServeHTTP(w, r)
					return
				}
			}
			http.Error(w, "not shared with you", http.StatusForbidden)
		}),
	}
	go s.server.Serve(l)
	return nil
}

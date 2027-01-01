package channel

import (
	"bytes"
	"crypto/subtle"
	"embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

//go:embed site
var site embed.FS

// Site is the pages themselves: watch.js for viewers, studio.js for creators.
func Site() http.Handler {
	files, err := fs.Sub(site, "site")
	if err != nil {
		panic(err) // they are part of the program
	}
	return headers(http.FileServerFS(files))
}

const viewerCookie = "ownbook-viewer"

// limiter slows down anyone who tries many things in a minute.
type limiter struct {
	mu     sync.Mutex
	minute int64
	tries  map[string]int
}

func (l *limiter) ok(who string, most int) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if now := time.Now().Unix() / 60; now != l.minute || len(l.tries) > 100_000 {
		l.minute, l.tries = now, map[string]int{}
	}
	l.tries[who]++
	return l.tries[who] <= most
}

// viewerOf finds who is asking. Boxes send the secret in a header, and browsers
// in a cookie.
func viewerOf(r *http.Request) string {
	if s, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer "); ok {
		return s
	}
	if k, err := r.Cookie(viewerCookie); err == nil {
		return k.Value
	}
	return ""
}

func (c *Channel) setViewer(w http.ResponseWriter, viewer string) {
	http.SetCookie(w, &http.Cookie{
		Name: viewerCookie, Value: viewer, Path: "/", HttpOnly: true, Secure: true,
		SameSite: http.SameSiteLaxMode, MaxAge: 400 * 24 * 3600,
	})
}

func tell(w http.ResponseWriter, v any, err error) {
	w.Header().Set("Content-Type", "application/json")
	if err != nil {
		w.WriteHeader(http.StatusUnprocessableEntity)
		v = map[string]string{"error": err.Error()}
	}
	json.NewEncoder(w).Encode(v)
}

// hear adds an action that takes JSON.
func hear[In, Out any](mux *http.ServeMux, path string, do func(*http.Request, In) (Out, error)) {
	mux.HandleFunc("POST "+path, func(w http.ResponseWriter, r *http.Request) {
		var in In
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&in); err != nil {
			tell(w, nil, errors.New("the request was not understood"))
			return
		}
		out, err := do(r, in)
		tell(w, out, err)
	})
}

type nothing struct{}

// Viewers answers everyone who watches: browsers, and other people's boxes.
func (c *Channel) Viewers() http.Handler {
	mux := http.NewServeMux()
	mux.Handle("GET /", Site())

	signed := func(path, purpose string, make func(*http.Request) (any, error)) {
		mux.HandleFunc("GET "+path, func(w http.ResponseWriter, r *http.Request) {
			v, err := make(r)
			if err != nil {
				tell(w, nil, err)
				return
			}
			c.mu.Lock()
			s, err := c.sign(purpose, v)
			c.mu.Unlock()
			tell(w, s, err)
		})
	}
	signed("/api/channel", "listing", func(*http.Request) (any, error) { return c.Listing(), nil })
	signed("/api/terms", "terms", func(*http.Request) (any, error) { return c.Terms(), nil })
	mux.HandleFunc("GET /api/tally", func(w http.ResponseWriter, r *http.Request) {
		s, err := c.Tally(r.URL.Query().Get("network"))
		tell(w, s, err)
	})
	mux.HandleFunc("GET /api/me", func(w http.ResponseWriter, r *http.Request) {
		viewer := viewerOf(r)
		if !viewerOK(viewer) {
			viewer = NewViewer()
			c.setViewer(w, viewer)
		}
		tell(w, struct {
			Mine
			Secret string `json:"secret"`
		}{c.Mine(viewer), viewer}, nil)
	})
	// Another browser of the same person, or the browser of a box.
	mux.HandleFunc("POST /api/me", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Secret string `json:"secret"`
		}
		err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&in)
		in.Secret = strings.TrimSpace(in.Secret)
		if err != nil || !viewerOK(in.Secret) || strings.ContainsAny(in.Secret, "\"; ,\\\r\n") {
			tell(w, nil, errors.New("that key is not complete"))
			return
		}
		c.setViewer(w, in.Secret)
		tell(w, nothing{}, nil)
	})
	hear(mux, "/api/buy", func(r *http.Request, in struct {
		What string `json:"what"`
		Code string `json:"code"`
	}) (map[string]string, error) {
		if !c.limit.ok("buy "+from(r), 20) {
			return nil, errors.New("wait a minute and try again")
		}
		page, err := c.Buy(r.Context(), viewerOf(r), in.What, in.Code)
		return map[string]string{"url": page}, err
	})
	hear(mux, "/api/cancel", func(r *http.Request, in struct {
		Tier string `json:"tier"`
	}) (nothing, error) {
		return nothing{}, c.Cancel(r.Context(), viewerOf(r), in.Tier)
	})
	hear(mux, "/api/ticket", func(r *http.Request, in struct {
		Code string `json:"code"`
	}) (nothing, error) {
		if !c.limit.ok("ticket "+from(r), 10) {
			return nothing{}, errors.New("wait a minute and try again")
		}
		return nothing{}, c.UseTicket(viewerOf(r), in.Code)
	})
	hear(mux, "/api/seen", func(r *http.Request, in Seen) (nothing, error) {
		if !c.limit.ok("seen "+from(r), 600) { // a hundred people in one house
			return nothing{}, errors.New("wait a minute and try again")
		}
		return nothing{}, c.Saw(viewerOf(r), in)
	})
	hear(mux, "/api/report", func(r *http.Request, in Report) (nothing, error) {
		if !c.limit.ok("report "+from(r), 5) {
			return nothing{}, errors.New("wait a minute and try again")
		}
		return nothing{}, c.Report(in)
	})
	hear(mux, "/api/pass-for", func(r *http.Request, in struct {
		Member string `json:"member"`
	}) (map[string]string, error) {
		pass, address, err := c.PassFor(viewerOf(r), in.Member)
		if err != nil {
			return nil, err
		}
		data, err := json.Marshal(pass)
		return map[string]string{"url": address, "network": c.ID(), "pass": base64.RawURLEncoding.EncodeToString(data)}, err
	})
	hear(mux, "/api/pass", func(r *http.Request, in struct {
		Network string `json:"network"`
		Pass    string `json:"pass"`
	}) (nothing, error) {
		var pass Signed
		data, err := base64.RawURLEncoding.DecodeString(in.Pass)
		if err != nil || json.Unmarshal(data, &pass) != nil {
			return nothing{}, errors.New("that pass is not complete")
		}
		return nothing{}, c.UsePass(viewerOf(r), in.Network, pass)
	})
	mux.HandleFunc("GET /paid", func(w http.ResponseWriter, r *http.Request) {
		where := c.base + "/?paid=yes"
		if err := c.Paid(r.Context(), r.URL.Query().Get("session")); err != nil {
			where = c.base + "/?paid=wait" // it is also checked every few minutes
		}
		http.Redirect(w, r, where, http.StatusSeeOther)
	})
	mux.HandleFunc("GET /c/{code}", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("code")
		if c.limit.ok("scan "+from(r), 10) { // each one is saved
			c.scanned(id)
		}
		http.Redirect(w, r, c.base+"/?code="+url.QueryEscape(id), http.StatusSeeOther)
	})
	signed("/api/code", "code", func(r *http.Request) (any, error) { return c.offer(r.URL.Query().Get("id")) })

	mux.HandleFunc("GET /api/watch", c.watch)
	mux.HandleFunc("GET /api/thumb", func(w http.ResponseWriter, r *http.Request) {
		v, err := c.video(r.URL.Query().Get("id"))
		if err != nil || !v.Thumb || v.Hidden {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "image/jpeg")
		w.Header().Set("Cache-Control", "public, max-age=3600")
		http.ServeFile(w, r, c.file(v.ID, ".jpg"))
	})
	mux.HandleFunc("GET /api/ad", func(w http.ResponseWriter, r *http.Request) {
		tell(w, c.adFor(viewerOf(r), r.URL.Query().Get("video")), nil)
	})
	c.forBoxes(mux)
	return headers(http.NewCrossOriginProtection().Handler(mux))
}

// from says whose tries to count together.
func from(r *http.Request) string {
	at, err := netip.ParseAddrPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	ip := at.Addr().Unmap()
	if ip.IsLoopback() { // a web server on this machine says who it is for
		list := strings.Split(strings.Join(r.Header.Values("X-Forwarded-For"), ","), ",")
		// Only the last one was added by that server. Anyone can send the rest.
		if real, err := netip.ParseAddr(strings.TrimSpace(list[len(list)-1])); err == nil {
			ip = real.Unmap()
		}
	}
	if ip.Is6() { // one home has this many addresses
		if p, err := ip.WithZone("").Prefix(64); err == nil {
			return p.String()
		}
	}
	return ip.String()
}

func headers(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; connect-src 'self'; img-src 'self' blob:; media-src 'self' blob:; form-action 'none'; base-uri 'none'; frame-ancestors 'none'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Cache-Control", "no-store")
		next.ServeHTTP(w, r)
	})
}

// forBoxes adds what viewers' boxes use to keep and pass on videos.
func (c *Channel) forBoxes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/pieces", func(w http.ResponseWriter, r *http.Request) {
		v, err := c.video(r.URL.Query().Get("id"))
		if err != nil || !v.Ready || v.Hidden || v.Spread == SpreadNever {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		http.ServeFile(w, r, c.file(v.ID, ".pieces"))
	})
	// A locked piece is of no use without the key, so anyone may have it.
	mux.HandleFunc("GET /api/piece", func(w http.ResponseWriter, r *http.Request) {
		v, err := c.video(r.URL.Query().Get("id"))
		n, numberErr := strconv.ParseInt(r.URL.Query().Get("n"), 10, 64)
		if err != nil || numberErr != nil || !v.Ready || v.Hidden || v.Spread == SpreadNever {
			http.NotFound(w, r)
			return
		}
		piece, err := c.piece(v.ID, n)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		io.Copy(w, bytes.NewReader(piece))
		c.sent(v.ID, int64(len(piece)))
	})
	mux.HandleFunc("GET /api/key", func(w http.ResponseWriter, r *http.Request) {
		c.mu.Lock()
		defer c.mu.Unlock()
		v := c.s.Videos[r.URL.Query().Get("id")]
		if v == nil || !v.Ready || v.Hidden || v.Spread == SpreadNever {
			tell(w, nil, errors.New("no such video"))
			return
		}
		if _, ok := c.may(viewerOf(r), v); !ok {
			tell(w, nil, errors.New("buy this video or subscribe to watch it"))
			return
		}
		tell(w, map[string][]byte{"key": v.Key}, nil)
	})
}

// watch sends a video to someone who may watch it.
func (c *Channel) watch(w http.ResponseWriter, r *http.Request) {
	c.mu.Lock()
	v := c.s.Videos[r.URL.Query().Get("id")]
	ok := v != nil && v.Ready && !v.Hidden
	var video Video
	if ok {
		_, ok = c.may(viewerOf(r), v)
		video = *v
	}
	c.mu.Unlock()
	if !ok {
		http.Error(w, "buy this video or subscribe to watch it", http.StatusForbidden)
		return
	}
	c.send(w, r, video)
}

func (c *Channel) send(w http.ResponseWriter, r *http.Request, v Video) {
	content, err := c.open(v)
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	defer content.Close()
	w.Header().Set("Content-Type", v.Type)
	counted := &counter{ResponseWriter: w}
	http.ServeContent(counted, r, "", time.Time{}, content)
	c.sent(v.ID, counted.n)
}

type counter struct {
	http.ResponseWriter
	n int64
}

func (c *counter) Write(p []byte) (int, error) {
	// A viewer may take their time, but not stop receiving altogether.
	http.NewResponseController(c.ResponseWriter).SetWriteDeadline(time.Now().Add(time.Minute))
	n, err := c.ResponseWriter.Write(p)
	c.n += int64(n)
	return n, err
}

// Unwrap lets the server find the original.
func (c *counter) Unwrap() http.ResponseWriter { return c.ResponseWriter }

// Ad is a sponsor's clip before a video.
type Ad struct {
	ID      string `json:"id"`
	Sponsor string `json:"sponsor"`
	Title   string `json:"title"`
	Link    string `json:"link"`
}

// adFor picks an ad for a video, if the viewer should see one.
func (c *Channel) adFor(viewer, video string) *Ad {
	c.mu.Lock()
	defer c.mu.Unlock()
	v := c.s.Videos[video]
	if v == nil || !v.Ads {
		return nil
	}
	if g, _ := c.may(viewer, v); c.noAds(g) {
		return nil
	}
	ads := []*Video{}
	for _, id := range sortedKeys(c.s.Videos) {
		if a := c.s.Videos[id]; a.Sponsor != "" && a.Ready && !a.Hidden {
			ads = append(ads, a)
		}
	}
	if len(ads) == 0 {
		return nil
	}
	a := ads[time.Now().UnixNano()/1000%int64(len(ads))]
	return &Ad{a.ID, a.Sponsor, a.Title, a.Link}
}

func (c *Channel) scanned(id string) {
	c.change(func(s *state) error {
		i := slices.IndexFunc(s.Codes, func(o Code) bool { return o.ID == id })
		if i < 0 {
			return errors.New("no such code")
		}
		s.Codes[i].Scans++
		return nil
	})
}

// Offer is what a code gives.
type Offer struct {
	ID       string `json:"id"`
	Discount int    `json:"discount"`
	Trial    int    `json:"trial"`
}

func (c *Channel) offer(id string) (Offer, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, o := range c.s.Codes {
		if o.ID == id && o.usable() {
			return Offer{o.ID, o.Discount, o.Trial}, nil
		}
	}
	return Offer{}, errors.New("this offer has ended")
}

// Report notes that a viewer says something is wrong.
func (c *Channel) Report(in Report) error {
	why, err := text("the reason", in.Why, 2000, true)
	if err != nil {
		return err
	}
	return c.change(func(s *state) error {
		if s.Videos[in.Video] == nil {
			return errors.New("no such video")
		}
		if len(s.Reports) >= 1000 {
			return errors.New("there are too many reports to read already")
		}
		s.Reports = append(s.Reports, Report{ID: NewViewer()[:16], Video: in.Video, Why: why, At: time.Now().UTC()})
		return nil
	})
}

func same(a, b string) bool { return a != "" && subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1 }

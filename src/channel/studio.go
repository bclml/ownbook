package channel

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"slices"
	"strconv"

	"github.com/bclml/yourbook/src/qr"
)

const studioCookie = "ownbook-studio"

// Overview is what the studio shows the creator.
type Overview struct {
	Settings
	ID       string   `json:"id"`
	URL      string   `json:"url"`
	Payments bool     `json:"payments"` // a key is set; it is never shown again
	Videos   []Video  `json:"videos"`
	Codes    []Code   `json:"codes"`
	Tickets  []Ticket `json:"tickets"`
	Reports  []Report `json:"reports"`
	Networks []Joined `json:"networks"`
	Members  []Member `json:"members"`
	Terms    Terms    `json:"terms"`
}

// Overview describes the channel to its creator.
func (c *Channel) Overview() Overview {
	terms := c.Terms()
	c.mu.Lock()
	defer c.mu.Unlock()
	o := Overview{
		Settings: Settings{c.s.Name, c.s.About, c.s.Currency, c.s.Grace, append([]Tier{}, c.s.Tiers...)},
		ID:       c.ID(), URL: c.base, Payments: c.s.Stripe != "", Videos: []Video{}, Terms: terms,
		Codes: append([]Code{}, c.s.Codes...), Tickets: append([]Ticket{}, c.s.Tickets...), Reports: append([]Report{}, c.s.Reports...),
		Networks: append([]Joined{}, c.s.Networks...), Members: append([]Member{}, c.s.Members...),
	}
	for _, v := range c.s.Videos {
		shown := *v
		shown.Key = nil
		o.Videos = append(o.Videos, shown)
	}
	slices.SortFunc(o.Videos, func(a, b Video) int { return b.Added.Compare(a.Added) })
	return o
}

// NewStudioKey makes the key that opens the studio on a server. The last one
// stops working.
func (c *Channel) NewStudioKey() (string, error) {
	key := NewViewer()
	return key, c.change(func(s *state) error { s.StudioKey = hash(key); return nil })
}

// HasStudioKey reports whether a key was ever made.
func (c *Channel) HasStudioKey() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.s.StudioKey != ""
}

func (c *Channel) opens(key string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return same(c.s.StudioKey, hash(key))
}

// PublicStudio is the studio on a server, which needs the key.
func (c *Channel) PublicStudio() http.Handler {
	inside := c.Studio()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/open" && r.Method == http.MethodPost {
			key := r.Header.Get("X-Studio-Key")
			if !c.limit.ok("studio "+from(r), 10) || !c.opens(key) {
				tell(w, nil, errors.New("that key doesn't open this studio"))
				return
			}
			http.SetCookie(w, &http.Cookie{
				Name: studioCookie, Value: key, Path: "/", HttpOnly: true, Secure: true,
				SameSite: http.SameSiteStrictMode, MaxAge: 30 * 24 * 3600,
			})
			tell(w, nothing{}, nil)
			return
		}
		k, err := r.Cookie(studioCookie)
		if err != nil || !c.opens(k.Value) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnauthorized)
			io.WriteString(w, `{"error":"open the studio with your key"}`)
			return
		}
		inside.ServeHTTP(w, r)
	})
}

// Studio answers the creator. Whoever reaches it may change everything, so the
// caller must have checked that it is the creator.
func (c *Channel) Studio() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /overview", func(w http.ResponseWriter, r *http.Request) { tell(w, c.Overview(), nil) })
	mux.HandleFunc("GET /numbers", func(w http.ResponseWriter, r *http.Request) {
		n, err := c.Numbers()
		tell(w, struct {
			Numbers
			Shares map[string][]Share `json:"shares"`
		}{n, c.Shares()}, err)
	})
	mux.HandleFunc("GET /csv", func(w http.ResponseWriter, r *http.Request) {
		which := r.URL.Query().Get("which")
		var b bytes.Buffer
		if err := c.CSV(&b, which); err != nil {
			tell(w, nil, err)
			return
		}
		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		w.Header().Set("Content-Disposition", `attachment; filename="yourbook-`+which+`.csv"`)
		w.Write(b.Bytes())
	})
	mux.HandleFunc("GET /qr", func(w http.ResponseWriter, r *http.Request) {
		address, err := c.CodeURL(r.URL.Query().Get("id"))
		if err != nil {
			tell(w, nil, err)
			return
		}
		picture, err := qr.SVG(address)
		if err != nil {
			tell(w, nil, err)
			return
		}
		w.Header().Set("Content-Type", "image/svg+xml")
		if r.URL.Query().Has("save") {
			w.Header().Set("Content-Disposition", `attachment; filename="yourbook-code.svg"`)
		}
		w.Write(picture)
	})
	mux.HandleFunc("GET /preview", func(w http.ResponseWriter, r *http.Request) {
		v, err := c.video(r.URL.Query().Get("id"))
		if err != nil || !v.Ready {
			http.NotFound(w, r)
			return
		}
		content, err := c.open(v)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		defer content.Close()
		w.Header().Set("Content-Type", v.Type)
		http.ServeContent(w, r, "", v.Added, content)
	})
	mux.HandleFunc("POST /part", func(w http.ResponseWriter, r *http.Request) {
		at, err := strconv.ParseInt(r.URL.Query().Get("at"), 10, 64)
		if err != nil {
			tell(w, nil, errors.New("the request was not understood"))
			return
		}
		var in io.Reader
		if at >= 0 { // -1 only asks how much is there
			in = http.MaxBytesReader(w, r.Body, 32<<20)
		}
		have, err := c.PutPart(r.URL.Query().Get("id"), at, in)
		tell(w, map[string]int64{"have": have}, err)
	})
	mux.HandleFunc("POST /thumb", func(w http.ResponseWriter, r *http.Request) {
		seconds, err := strconv.Atoi(r.URL.Query().Get("seconds"))
		if err != nil {
			tell(w, nil, errors.New("the request was not understood"))
			return
		}
		picture, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxThumb))
		if err == nil {
			err = c.SetThumb(r.URL.Query().Get("id"), seconds, picture)
		}
		tell(w, nothing{}, err)
	})

	type named struct {
		ID string `json:"id"`
	}
	type address struct {
		URL string `json:"url"`
	}
	hear(mux, "/settings", func(_ *http.Request, in Settings) (nothing, error) { return nothing{}, c.SetSettings(in) })
	hear(mux, "/stripe", func(r *http.Request, in struct {
		Key string `json:"key"`
	}) (nothing, error) {
		return nothing{}, c.SetStripe(r.Context(), in.Key)
	})
	hear(mux, "/video", func(_ *http.Request, in struct {
		ID string `json:"id"`
		Details
	}) (Video, error) {
		v, err := c.SaveVideo(in.ID, in.Details)
		v.Key = nil
		return v, err
	})
	hear(mux, "/finish", func(_ *http.Request, in named) (nothing, error) { return nothing{}, c.Finish(in.ID) })
	hear(mux, "/remove", func(_ *http.Request, in named) (nothing, error) { return nothing{}, c.RemoveVideo(in.ID) })
	hear(mux, "/code", func(_ *http.Request, in Code) (Code, error) { return c.SaveCode(in) })
	hear(mux, "/ticket", func(_ *http.Request, in Ticket) (Ticket, error) { return c.NewTicket(in.What, in.Days, in.Note) })
	hear(mux, "/report-done", func(_ *http.Request, in named) (nothing, error) {
		return nothing{}, c.change(func(s *state) error {
			s.Reports = slices.DeleteFunc(s.Reports, func(o Report) bool { return o.ID == in.ID })
			return nil
		})
	})
	hear(mux, "/network-join", func(r *http.Request, in address) (nothing, error) {
		return nothing{}, c.JoinNetwork(r.Context(), in.URL)
	})
	hear(mux, "/network-leave", func(_ *http.Request, in named) (nothing, error) { return nothing{}, c.LeaveNetwork(in.ID) })
	hear(mux, "/network-agree", func(r *http.Request, in named) (nothing, error) { return nothing{}, c.Agree(r.Context(), in.ID) })
	hear(mux, "/member-add", func(r *http.Request, in address) (nothing, error) {
		if err := c.AddMember(r.Context(), in.URL); err != nil {
			return nothing{}, err
		}
		c.askMembers(r.Context())
		return nothing{}, nil
	})
	hear(mux, "/member-remove", func(_ *http.Request, in named) (nothing, error) { return nothing{}, c.RemoveMember(in.ID) })
	hear(mux, "/member-look", func(r *http.Request, _ nothing) (nothing, error) { c.askMembers(r.Context()); return nothing{}, nil })
	hear(mux, "/split", func(_ *http.Request, in Split) (nothing, error) { return nothing{}, c.Propose(in) })
	return headers(http.NewCrossOriginProtection().Handler(mux))
}

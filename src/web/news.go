package web

import (
	"cmp"
	"net/http"
	"strconv"
	"time"

	"github.com/bclml/yourbook/src/house"
	"github.com/bclml/yourbook/src/qr"
	"github.com/bclml/yourbook/src/talk"
)

// news is what the phone app shows as notifications. It says who, never what,
// because a locked phone shows notifications to anyone.
type news struct {
	Calls    []caller `json:"calls"`
	Messages int      `json:"messages"` // since the time asked about
	From     string   `json:"from,omitempty"`
	Latest   int64    `json:"latest"` // milliseconds; ask from here the next time
}

type caller struct {
	Room string `json:"room"`
	Name string `json:"name"`
}

func (s *Server) news(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/news", func(w http.ResponseWriter, r *http.Request) {
		p, err := s.page(r.Context())
		if err != nil || !p.Ready {
			answer(w, http.StatusUnprocessableEntity, map[string]string{"error": errNotSignedIn.Error()})
			return
		}
		names := map[string]string{}
		for _, f := range p.Friends {
			names[f.ID] = f.Name
		}
		after, _ := strconv.ParseInt(r.URL.Query().Get("after"), 10, 64)
		out := news{Calls: []caller{}, Latest: after}
		for _, c := range p.Calls {
			out.Calls = append(out.Calls, caller{c.Room, cmp.Or(names[string(c.From)], "A friend")})
		}
		if l := p.Line; l != nil && l.In && l.State == "ringing" {
			out.Calls = append(out.Calls, caller{l.ID, cmp.Or(l.Name, l.Number)})
		}
		for _, list := range [][]talk.Message{p.Chat, p.Mail} {
			for _, m := range list {
				at := m.Sent.UnixMilli()
				if m.From == p.Me || at <= after || m.Sent.After(time.Now().Add(time.Hour)) {
					continue
				}
				out.Messages++
				if at > out.Latest {
					out.Latest, out.From = at, cmp.Or(names[string(m.From)], "A friend")
				}
			}
		}
		for _, plea := range p.Pleas { // it matters that they look soon
			if ms := plea.At.UnixMilli(); ms > after {
				out.Messages++
				if ms > out.Latest {
					out.Latest, out.From = ms, plea.Name
				}
			}
		}
		for _, j := range p.Joiners {
			if ms := j.At.UnixMilli(); ms > after {
				out.Messages++
				if ms > out.Latest {
					out.Latest, out.From = ms, j.Name
				}
			}
		}
		// What came over the radio for them alone.
		if b, err := s.house.Box(signedIn(r.Context())); err == nil && s.house.May(p.Person, house.Radio) {
			if n, name, at := b.Radio().Newest(time.UnixMilli(after)); n > 0 {
				out.Messages += n
				if ms := at.UnixMilli(); ms > out.Latest {
					out.Latest, out.From = ms, name
				}
			}
		}
		answer(w, http.StatusOK, out)
	})
}

// seenCode is one picture from a camera.
type seenCode struct {
	Width int    `json:"width"`
	Gray  []byte `json:"gray"` // one byte per dot
}

func readCode(_ http.ResponseWriter, _ *http.Request, in seenCode) (codeText, error) {
	text, err := qr.Read(in.Gray, in.Width)
	if err == qr.ErrNone {
		return codeText{}, nil
	}
	return codeText{Code: text}, err
}

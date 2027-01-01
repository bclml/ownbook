package web

import (
	"context"
	"io"
	"net/http"
	"time"

	"github.com/bclml/yourbook/src/box"
	"github.com/bclml/yourbook/src/groups"
	"github.com/bclml/yourbook/src/talk"
	"github.com/bclml/yourbook/src/voice"
)

// roomLink tells the page whether to use less sound data, because a friend is
// connected over radios.
type roomLink struct {
	Slow bool `json:"slow"`
}

type groupRequest struct {
	Group   string          `json:"group"`
	Channel string          `json:"channel"`
	Name    string          `json:"name"`
	Voice   bool            `json:"voice"`
	On      bool            `json:"on"`
	Body    string          `json:"body"`
	People  []talk.PersonID `json:"people"`
	Who     talk.PersonID   `json:"who"`
}

// groups adds the actions for groups, calls and voice rooms.
func (s *Server) groups(mux *http.ServeMux) {
	act(s, mux, "group-new", func(_ context.Context, b *box.Box, in groupRequest) (groups.Group, error) {
		return b.Groups().Create(in.Name)
	})
	for path, do := range map[string]func(*groups.Service, groupRequest) error{
		"group-invite":      func(g *groups.Service, in groupRequest) error { return g.Invite(in.Group, in.People) },
		"group-expel":       func(g *groups.Service, in groupRequest) error { return g.Expel(in.Group, in.Who) },
		"group-channel":     func(g *groups.Service, in groupRequest) error { return g.AddChannel(in.Group, in.Name, in.Voice) },
		"group-channel-del": func(g *groups.Service, in groupRequest) error { return g.RemoveChannel(in.Group, in.Channel) },
		"group-helper":      func(g *groups.Service, in groupRequest) error { return g.SetHelper(in.Group, in.Who, in.On) },
		"group-close":       func(g *groups.Service, in groupRequest) error { return g.Shut(in.Group) },
		"group-leave":       func(g *groups.Service, in groupRequest) error { return g.Leave(in.Group) },
		"group-say":         func(g *groups.Service, in groupRequest) error { return g.Say(in.Group, in.Channel, in.Body) },
	} {
		act(s, mux, path, func(_ context.Context, b *box.Box, in groupRequest) (none, error) { return none{}, do(b.Groups(), in) })
	}

	mux.HandleFunc("GET /api/talk-key", s.talkKey)

	type roomName struct {
		Room string `json:"room"`
	}
	act(s, mux, "call", func(_ context.Context, b *box.Box, in groupRequest) (roomName, error) {
		room, err := b.Voice().Ring(in.Who)
		return roomName{room}, err
	})
	act(s, mux, "call-decline", func(_ context.Context, b *box.Box, in roomName) (none, error) {
		return none{}, b.Voice().Decline(in.Room)
	})
	act(s, mux, "voice-enter", func(_ context.Context, b *box.Box, in groupRequest) (roomLink, error) {
		return roomLink{b.SlowLink()}, b.EnterRoom(in.Group, in.Channel)
	})
	act(s, mux, "voice-inside", func(_ context.Context, b *box.Box, in groupRequest) (map[string][]voice.Person, error) {
		host, err := b.Groups().Host(in.Group)
		if err != nil {
			return nil, err
		}
		return b.Voice().Inside(host, in.Group)
	})
	act(s, mux, "voice-leave", func(_ context.Context, b *box.Box, _ none) (none, error) {
		b.LeaveRoom()
		return none{}, nil
	})
	// Sound goes as plain bytes, both ways.
	mux.HandleFunc("POST /api/voice-say", func(w http.ResponseWriter, r *http.Request) {
		b, err := s.house.Box(signedIn(r.Context()))
		if err == nil {
			visit, visitErr := b.Visit()
			if err = visitErr; err == nil {
				var sound []byte
				if sound, err = io.ReadAll(http.MaxBytesReader(w, r.Body, 4096)); err == nil {
					visit.Say(sound)
				}
			}
		}
		if err != nil {
			answer(w, http.StatusUnprocessableEntity, map[string]string{"error": err.Error()})
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	// A picture starts with a byte that says whether it is a whole one.
	mux.HandleFunc("POST /api/voice-show", func(w http.ResponseWriter, r *http.Request) {
		b, err := s.house.Box(signedIn(r.Context()))
		if err == nil {
			visit, visitErr := b.Visit()
			if err = visitErr; err == nil {
				var picture []byte
				if picture, err = io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20)); err == nil && len(picture) > 0 {
					visit.Show(picture[0] == 1, picture[1:])
				}
			}
		}
		if err != nil {
			answer(w, http.StatusUnprocessableEntity, map[string]string{"error": err.Error()})
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("GET /api/voice-hear", func(w http.ResponseWriter, r *http.Request) {
		b, err := s.house.Box(signedIn(r.Context()))
		if err != nil {
			answer(w, http.StatusUnprocessableEntity, map[string]string{"error": err.Error()})
			return
		}
		visit, err := b.Visit()
		if err != nil {
			answer(w, http.StatusUnprocessableEntity, map[string]string{"error": err.Error()})
			return
		}
		// Closing the page hangs up.
		defer visit.Leave()
		w.Header().Set("Content-Type", "application/octet-stream")
		w.WriteHeader(http.StatusOK)
		control := http.NewResponseController(w)
		control.Flush()
		alive := time.NewTicker(5 * time.Second)
		defer alive.Stop()
		pass := func(piece []byte) bool {
			_, err := w.Write(append([]byte{byte(len(piece) >> 8), byte(len(piece))}, piece...))
			return err == nil && control.Flush() == nil
		}
		for {
			var piece []byte
			select { // sound goes first
			case got, ok := <-visit.Hear():
				if !ok {
					return
				}
				piece = got
			default:
			}
			if piece != nil {
				if !pass(piece) {
					return
				}
				continue
			}
			piece = []byte{2}
			select {
			case <-r.Context().Done():
				return
			case <-s.ctx.Done():
				return
			case got, ok := <-visit.Hear():
				if !ok {
					return
				}
				piece = got
			case piece = <-visit.See():
			case <-alive.C: // finds out whether the page is still there
			}
			if !pass(piece) {
				return
			}
		}
	})
}

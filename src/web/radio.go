package web

import (
	"context"
	"errors"
	"net/http"

	"github.com/bclml/yourbook/src/box"
	"github.com/bclml/yourbook/src/meshcore"
	"github.com/bclml/yourbook/src/neighbour"
)

// radioState is everything in the Radio room.
type radioState struct {
	Radio meshcore.State `json:"radio"`
	meshcore.View
}

// radioSetup is for whoever runs the box.
type radioSetup struct {
	Radio   meshcore.State    `json:"radio"`
	Ports   []meshcore.Port   `json:"ports"`
	Regions []meshcore.Region `json:"regions"`
	Link    neighbour.State   `json:"link"`
}

type radioRequest struct {
	Name   string `json:"name"`
	Chat   string `json:"chat"`
	Body   string `json:"body"`
	Key    string `json:"key"`
	On     bool   `json:"on"`
	Port   string `json:"port"`
	Region string `json:"region"`
	Code   string `json:"code"`
}

// nodeActions are what someone does on the air, over the box's radio or the
// phone's own, see pocket.go.
var nodeActions = map[string]func(*meshcore.Node, radioRequest) error{
	"name":  func(n *meshcore.Node, in radioRequest) error { return n.SetName(in.Name) },
	"hello": func(n *meshcore.Node, _ radioRequest) error { return n.Hello() },
	"say":   func(n *meshcore.Node, in radioRequest) error { return n.Say(in.Chat, in.Body) },
	"block": func(n *meshcore.Node, in radioRequest) error { return n.Block(in.Chat, in.On) },
	"join":  func(n *meshcore.Node, in radioRequest) error { return n.Join(in.Name, in.Key) },
	"drop":  func(n *meshcore.Node, in radioRequest) error { return n.Drop(in.Chat) },
	"seen":  func(n *meshcore.Node, _ radioRequest) error { return n.Seen() },
}

// radio adds messages over a MeshCore radio that is connected to the box.
func (s *Server) radio(mux *http.ServeMux) {
	act(s, mux, "radio", func(_ context.Context, b *box.Box, _ none) (radioState, error) {
		return radioState{s.house.Air().State(), b.Radio().View()}, nil
	})
	for path, do := range nodeActions {
		act(s, mux, "radio-"+path, func(_ context.Context, b *box.Box, in radioRequest) (none, error) {
			return none{}, do(b.Radio(), in)
		})
	}
	act(s, mux, "radio-setup", func(ctx context.Context, _ *box.Box, _ none) (radioSetup, error) {
		if !s.runner(ctx) {
			return radioSetup{}, errNotRunner
		}
		return radioSetup{s.house.Air().State(), append(meshcore.Near(ctx), meshcore.Ports()...), meshcore.Regions, s.house.Neighbours().State()}, nil
	})
	act(s, mux, "radio-use", func(ctx context.Context, _ *box.Box, in radioRequest) (none, error) {
		if !s.runner(ctx) {
			return none{}, errNotRunner
		}
		return none{}, s.house.Air().Use(in.Port, in.Region)
	})
	// The text of the QR code that links a HopCell radio.
	act(s, mux, "radio-pair", func(ctx context.Context, _ *box.Box, _ none) (codeText, error) {
		if !s.runner(ctx) {
			return codeText{}, errNotRunner
		}
		code, err := s.house.Neighbours().Pair()
		return codeText{Code: code}, err
	})
	// The same with a code that was typed. Without a code it lets go of the radio.
	act(s, mux, "radio-link", func(ctx context.Context, _ *box.Box, in radioRequest) (none, error) {
		if !s.runner(ctx) {
			return none{}, errNotRunner
		}
		return none{}, s.house.Neighbours().Use(in.Code, in.Port)
	})
}

var errNotRunner = errors.New("only the person who runs this box can do that")

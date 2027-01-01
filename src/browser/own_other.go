//go:build !windows

package browser

import (
	"context"
	"encoding/json"
	"errors"
)

// Only Windows has a web engine that a program can use without extra parts. So
// elsewhere, a browser that is on the computer already opens as YourBook's window.
type shell struct{}

func own() bool { return false }

func openOwn(string, string, Sink) (*Window, error) { return nil, errors.New("not here") }

func (*shell) ask(context.Context, string, string, any) (json.RawMessage, error) {
	return nil, errors.New("not here")
}

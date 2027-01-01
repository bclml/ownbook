package linked

import (
	"context"
	"net/http"

	"github.com/bclml/yourbook/src/backup"
	"github.com/bclml/yourbook/src/box"
	"github.com/bclml/yourbook/src/same"
)

// This file is for what this computer does together with the box: the folder
// that is the same everywhere, and whether this computer helps the box.

// Join lets this computer take part in something, such as box.SameFolder.
// Session is the person's sign-in.
func (a *Agent) Join(ctx context.Context, person string, session http.Header, what string, on bool) error {
	if on {
		if err := a.ready(ctx, person, session); err != nil {
			return err
		}
	}
	return a.remote.Call(ctx, "together", session, map[string]any{"what": what, "on": on}, nil)
}

// SameHost is the person's box, for the folder on this computer.
func (a *Agent) SameHost(person string) (same.Host, error) {
	return boxHost{a.pieces(a.pass(person), nil), person}, nil
}

type boxHost struct {
	*pieces
	person string
}

func (h boxHost) News(ctx context.Context, epoch string, since int64) (n same.News, err error) {
	err = h.agent.remote.Call(ctx, "upload/folder-news", h.pass, map[string]any{"epoch": epoch, "since": since}, &n)
	return n, err
}

func (h boxHost) PutChanges(ctx context.Context, changes []same.Change) (d same.Done, err error) {
	err = h.agent.remote.Call(ctx, "upload/folder-put", h.pass, changes, &d)
	return d, err
}

func (h boxHost) Get(ctx context.Context, id backup.PieceID) ([]byte, error) {
	return h.agent.fetch(ctx, "upload/folder-piece", h.pass, id)
}

func (a *Agent) fetch(ctx context.Context, path string, pass http.Header, id backup.PieceID) ([]byte, error) {
	var out struct{ Data []byte }
	err := a.remote.Call(ctx, path, pass, map[string]string{"id": string(id)}, &out)
	return out.Data, err
}

// SetHelping makes this computer help the box, or stops that, see helping.go.
func (a *Agent) SetHelping(ctx context.Context, person string, session http.Header, on bool) error {
	if err := a.Join(ctx, person, session, box.BigJobs, on); err != nil {
		return err
	}
	return a.change(person, func(p *Plan) { p.Helping = on })
}

// Helping reports whether this computer helps someone's box.
func (a *Agent) Helping(person string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	p := a.plans[person]
	return p != nil && p.Helping
}

func (a *Agent) helpers() (out []string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for person, p := range a.plans {
		if p.Helping {
			out = append(out, person)
		}
	}
	return out
}

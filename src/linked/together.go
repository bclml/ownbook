package linked

import (
	"context"
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/bclml/ownbook/src/backup"
	"github.com/bclml/ownbook/src/box"
	"github.com/bclml/ownbook/src/convert"
	"github.com/bclml/ownbook/src/same"
)

// This file is for what this computer does together with the box: the folder
// that is the same everywhere, and making smaller videos for a slow box.

const jobsEvery = 10 * time.Minute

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

// SetHelping makes this computer do big jobs for the box, or stops that.
func (a *Agent) SetHelping(ctx context.Context, person string, session http.Header, on bool) error {
	if on && !convert.Quick(ctx) {
		return errors.New("this computer can't do that quickly: it needs the free program FFmpeg and a graphics chip that works with video")
	}
	if err := a.Join(ctx, person, session, box.BigJobs, on); err != nil {
		return err
	}
	return a.change(person, func(p *Plan) { p.Helping = on })
}

// Helping reports whether this computer does big jobs for someone.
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

func (a *Agent) jobs() {
	for {
		select {
		case <-a.ctx.Done():
			return
		case <-time.After(jobsEvery):
		}
		for _, person := range a.helpers() {
			for a.ctx.Err() == nil && (a.Idle == nil || a.Idle()) {
				more, err := a.job(person)
				if err != nil || !more {
					break
				}
			}
		}
	}
}

// job makes one smaller video.
func (a *Agent) job(person string) (more bool, err error) {
	ctx, pass := a.ctx, a.pass(person)
	var next struct{ Job *box.Job }
	if err := a.remote.Call(ctx, "upload/job-next", pass, struct{}{}, &next); err != nil || next.Job == nil {
		return false, err
	}
	job := next.Job
	get := func(id backup.PieceID) ([]byte, error) { return a.fetch(ctx, "upload/job-piece", pass, id) }
	answer := struct {
		ID   string       `json:"id"`
		File *backup.File `json:"file"`
	}{ID: job.ID}
	out, clean, err := convert.Change(ctx, func() (io.ReadSeekCloser, error) { return noClose{backup.OpenWith(get, job.File)}, nil }, "mp4")
	if err != nil {
		// The network may have failed in the middle, so make sure that the box
		// is still there before giving up on this video for good.
		if ctx.Err() != nil || errors.Is(err, convert.ErrMissing) || len(job.File.Pieces) == 0 {
			return false, err
		}
		if _, lost := get(job.File.Pieces[len(job.File.Pieces)-1]); lost != nil {
			return false, lost
		}
	} else {
		defer clean()
		f := backup.File{Path: job.ID + ".mp4", Size: -1, Modified: time.Now().UTC()}
		if _, err := backup.Fill(ctx, &f, out, a.pieces(pass, nil)); err != nil {
			return false, err
		}
		answer.File = &f
	}
	return true, a.remote.Call(ctx, "upload/job-done", pass, answer, nil)
}

type noClose struct{ *backup.Reader }

func (noClose) Close() error { return nil }

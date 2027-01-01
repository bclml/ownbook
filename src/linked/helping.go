package linked

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/bclml/yourbook/src/backup"
	"github.com/bclml/yourbook/src/box"
	"github.com/bclml/yourbook/src/convert"
	"github.com/bclml/yourbook/src/keep"
)

// This file is what a computer does when it helps the box, see box/team.go.
// Three things go on beside each other, so that none waits for another:
// listening to what people say, working through files, and keeping a copy.

const (
	askAgain   = 30 * time.Second // after there was nothing to do
	copyAgain  = 10 * time.Minute
	copyRoom   = 5 << 30 // a copy stops before a drive is fuller than this
	afterError = time.Minute
)

// Able is what this computer can do. The program that starts an Agent fills it
// in; what is missing isn't offered.
type Able struct {
	// Calm is when this computer has power and isn't too hot, and Strong when
	// it also has room for big jobs.
	Calm, Strong func() bool
	// Hear turns speech into text, and Hears says whether it can.
	Hear  func(ctx context.Context, wav []byte) (string, error)
	Hears func() bool
	// Place is a new folder for a copy of someone's backup, on the drive with
	// the most room. Free is how much room a folder's drive has.
	Place func() string
	Free  func(folder string) int64
}

func yes(f func() bool) bool { return f != nil && f() }

func (a *Agent) skills(ctx context.Context, person string) box.Skills {
	s := box.Skills{Hears: a.able.Hear != nil && yes(a.able.Hears)}
	if yes(a.able.Calm) {
		s.Reads, s.Text = true, convert.CanRead()
	}
	s.Video = yes(a.able.Strong) && convert.Quick(ctx)
	if a.able.Free != nil {
		if dir := a.copyPlace(person); dir != "" {
			s.Free = a.able.Free(dir)
		}
	}
	return s
}

// each repeats do for everyone this computer helps. Do says how long to wait
// before asking again for the same person.
func (a *Agent) each(do func(ctx context.Context, person string) time.Duration) {
	next := map[string]time.Time{}
	for {
		for _, person := range a.helpers() {
			if a.ctx.Err() == nil && time.Now().After(next[person]) {
				next[person] = time.Now().Add(do(a.ctx, person))
			}
		}
		soon := askAgain
		for _, person := range a.helpers() {
			soon = min(soon, max(0, time.Until(next[person])))
		}
		if len(a.helpers()) == 0 {
			soon = helpersEvery
		}
		select {
		case <-a.ctx.Done():
			return
		case <-time.After(soon):
		}
	}
}

// helpersEvery is how soon a computer starts after someone switched helping on.
const helpersEvery = 2 * time.Second

type jobAnswer struct{ Job *box.Job }

// listen waits for speech that someone wants in words.
func (a *Agent) listen(ctx context.Context, person string) time.Duration {
	can := a.skills(ctx, person)
	if !can.Hears {
		return copyAgain
	}
	pass := a.pass(person)
	var next jobAnswer
	if err := a.remote.Call(ctx, "upload/job-listen", pass, map[string]any{"can": can}, &next); err != nil {
		return afterError
	}
	if next.Job == nil {
		return 0
	}
	text, err := a.able.Hear(ctx, next.Job.Sound)
	_ = a.remote.Call(ctx, "upload/job-done", pass, box.Done{ID: next.Job.ID, Kind: box.JobHear, Text: text, OK: err == nil}, nil)
	return 0 // if the answer got lost, the box does it itself after a while
}

// work does one job with a file.
func (a *Agent) work(ctx context.Context, person string) time.Duration {
	can, pass := a.skills(ctx, person), a.pass(person)
	var next jobAnswer
	if err := a.remote.Call(ctx, "upload/job-next", pass, map[string]any{"can": can}, &next); err != nil {
		return afterError
	}
	if next.Job == nil {
		return askAgain
	}
	answer, err := a.do(ctx, *next.Job, pass)
	if err == nil {
		err = a.remote.Call(ctx, "upload/job-done", pass, answer, nil)
	}
	if err != nil {
		return afterError
	}
	return 0
}

// do works on a file from the box. An error means to try again later; an
// answer without a result means that it can't be done.
func (a *Agent) do(ctx context.Context, job box.Job, pass http.Header) (box.Done, error) {
	answer := box.Done{ID: job.ID, Kind: job.Kind}
	get := func(id backup.PieceID) ([]byte, error) { return a.fetch(ctx, "upload/job-piece", pass, id) }
	open := func() (io.ReadSeekCloser, error) { return noClose{backup.OpenWith(get, job.File)}, nil }
	var err error
	if job.Kind == box.JobRead || job.Kind == box.JobText {
		in, _ := open()
		fact, problem := box.Learn(ctx, job, in)
		if err = problem; err == nil {
			answer.Fact = &fact
			return answer, nil
		}
	} else {
		out, clean, problem := convert.Change(ctx, open, "mp4")
		if err = problem; err == nil {
			defer clean()
			f := backup.File{Path: job.ID + ".mp4", Size: -1, Modified: time.Now().UTC()}
			if _, err := backup.Fill(ctx, &f, out, a.pieces(pass, nil)); err != nil {
				return answer, err
			}
			answer.File = &f
			return answer, nil
		}
	}
	// The network may have failed in the middle, so make sure that the box is
	// still there before giving up on this file for good.
	if ctx.Err() != nil || errors.Is(err, convert.ErrMissing) {
		return answer, err
	}
	if n := len(job.File.Pieces); n > 0 {
		if _, lost := get(job.File.Pieces[n-1]); lost != nil {
			return answer, lost
		}
	}
	return answer, nil
}

// copyPlace is where this computer keeps the copy of someone's backup.
func (a *Agent) copyPlace(person string) string {
	a.mu.Lock()
	dir := ""
	if p := a.plans[person]; p != nil {
		dir = p.Copy
	}
	a.mu.Unlock()
	if dir == "" && a.able.Place != nil {
		dir = a.able.Place()
	}
	return dir
}

// keep brings the copy of the whole backup up to date, if the box chose this
// computer for it. Nothing in it is ever deleted, and nobody can read it here.
func (a *Agent) keep(ctx context.Context, person string) time.Duration {
	can, pass := a.skills(ctx, person), a.pass(person)
	var todo struct{ Files []string }
	if can.Free == 0 || a.remote.Call(ctx, "upload/copy-list", pass, map[string]any{"can": can}, &todo) != nil || len(todo.Files) == 0 {
		return copyAgain
	}
	dir := a.copyPlace(person)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return copyAgain
	}
	if err := a.change(person, func(p *Plan) { p.Copy = dir }); err != nil {
		return copyAgain
	}
	for n, name := range todo.Files {
		if !keep.Good(name) {
			return copyAgain
		}
		if _, err := os.Stat(filepath.Join(dir, filepath.FromSlash(name))); err == nil && !keep.Changes(name) {
			continue
		} else if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return copyAgain // the drive is away
		}
		if n%50 == 0 && a.able.Free(dir) < copyRoom || !a.Helping(person) {
			return copyAgain
		}
		var file struct{ Data []byte }
		if err := a.remote.Call(ctx, "upload/copy-file", pass, map[string]string{"id": name}, &file); err != nil {
			return copyAgain // carries on from here
		}
		if len(file.Data) == 0 {
			continue
		}
		if err := keep.Save(dir, name, bytes.NewReader(file.Data)); err != nil {
			return copyAgain
		}
	}
	_ = a.remote.Call(ctx, "upload/copy-done", pass, struct{}{}, nil) // or the next time
	return copyAgain
}

type noClose struct{ *backup.Reader }

func (noClose) Close() error { return nil }

package box

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"strings"
	"time"

	"github.com/bclml/yourbook/src/convert"
	"github.com/bclml/yourbook/src/library"
	"github.com/bclml/yourbook/src/media"
)

// The box reads each new document for its words, and looks at each new photo,
// one at a time and in the background. This is what makes search find the text
// inside documents and puts copies of the same photo together. Nothing leaves
// the box for it, and losing what was learned only means learning it again.

const (
	learnEvery    = 5 * time.Minute
	learnPause    = 20 * time.Millisecond // between two items, so the computer stays quick
	learnTogether = 5 * time.Second       // after a helper sent something
	learnSave     = 400                   // items between saves
	factsFile     = "library.facts"
	factsLabel    = "ownbook library facts"
)

func (b *Box) learnLoop(ctx context.Context) {
	known := map[string]library.Fact{}
	if data, err := b.lock.Read(b.home.Path(factsFile), factsLabel); err == nil && json.Unmarshal(data, &known) != nil {
		known = map[string]library.Fact{}
	}
	b.learned(known)
	tick := time.NewTicker(learnEvery)
	defer tick.Stop()
	for {
		if err := b.keepLearned(known); err != nil {
			b.log.Debug("could not save what a helper read", "error", err)
		}
		if b.opts.Wait != nil && b.opts.Wait() {
			// Later: on a small computer never, on a battery once it is plugged in.
		} else if err := b.study(ctx, known); err != nil && ctx.Err() == nil {
			b.log.Debug("could not read everything in the library", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		case <-b.team.fresh:
			// A helper sends many, so wait for a few more before saving.
			select {
			case <-ctx.Done():
				return
			case <-time.After(learnTogether):
			}
		}
	}
}

// keepLearned saves what helpers read.
func (b *Box) keepLearned(known map[string]library.Fact) error {
	if b.takeLearned(known) == 0 {
		return nil
	}
	b.learned(known)
	data, err := json.Marshal(known)
	if err == nil {
		err = b.lock.Write(b.home.Path(factsFile), factsLabel, data)
	}
	if err == nil {
		b.forgetLearned(known)
	}
	return err
}

// learned hands the library a copy, as learning goes on with the original.
func (b *Box) learned(known map[string]library.Fact) {
	b.shelf.mu.Lock()
	defer b.shelf.mu.Unlock()
	b.shelf.known = maps.Clone(known)
	b.shelf.version++
}

func (b *Box) study(ctx context.Context, known map[string]library.Fact) error {
	l, err := b.Library()
	if err != nil {
		return nil // there is no backup yet
	}
	made := 0
	save := func() error {
		if made == 0 {
			return nil
		}
		made = 0
		b.learned(known)
		data, err := json.Marshal(known)
		if err != nil {
			return err
		}
		return b.lock.Write(b.home.Path(factsFile), factsLabel, data)
	}
	for _, i := range l.Unknown(known) {
		b.takeLearned(known)
		if _, done := known[i.ID]; done || b.isGiven(i.ID) {
			continue // a helper reads it
		}
		if folder, _, linked := i.OnServer(); linked {
			b.mu.Lock()
			wait := b.pausedServer(folder)
			b.mu.Unlock()
			if wait {
				continue
			}
		}
		fact, err := b.factOf(i)
		if err != nil {
			continue // a server that is off, or a damaged copy: try again later
		}
		known[i.ID] = fact
		if made++; made >= learnSave {
			if err := save(); err != nil {
				return err
			}
		}
		select {
		case <-ctx.Done():
			return errors.Join(save(), ctx.Err())
		case <-time.After(learnPause):
		}
	}
	if b.opts.Ready == nil || !b.opts.Ready() || !convert.CanRead() {
		return save()
	}
	for _, i := range l.Unread(known) {
		if !b.opts.Ready() {
			break
		}
		b.takeLearned(known)
		if known[i.ID].Read || b.isGiven(i.ID) {
			continue
		}
		fact := known[i.ID]
		// A picture without text is just as finished as one with it.
		fact.Words, _ = b.TextIn(ctx, i.ID)
		if ctx.Err() != nil {
			break
		}
		fact.Words, fact.Read = strings.ToLower(fact.Words), true
		known[i.ID] = fact
		if made++; made >= learnSave/10 {
			if err := save(); err != nil {
				return err
			}
		}
	}
	return errors.Join(save(), ctx.Err())
}

func (b *Box) factOf(i *library.Item) (library.Fact, error) {
	if i.Kind == media.Photo {
		small, err := b.SmallPicture(i.ID)
		if errors.Is(err, media.ErrCannotDraw) {
			return library.Fact{}, nil
		}
		if err != nil {
			return library.Fact{}, err
		}
		_, in, err := b.OpenItem(i.ID)
		if err != nil {
			return library.Fact{}, err
		}
		defer in.Close()
		look, err := media.LookOf(bytes.NewReader(small), in)
		if errors.Is(err, media.ErrCannotDraw) {
			return library.Fact{}, nil
		}
		return library.Fact{Look: &look}, err
	}
	_, in, err := b.OpenItem(i.ID)
	if err != nil {
		return library.Fact{}, err
	}
	defer in.Close()
	return factIn(i.Kind, i.Path(), in)
}

func factIn(kind media.Kind, path string, in io.ReadSeeker) (library.Fact, error) {
	if kind == media.Music {
		song, err := media.SongOf(in)
		return library.Fact{Song: &song}, err
	}
	words, err := media.Words(path, in)
	if errors.Is(err, media.ErrNoText) {
		err = nil
	}
	return library.Fact{Words: words}, err
}

// Learn does a reading job on a helper, and finds the same as the box would.
func Learn(ctx context.Context, job Job, in io.ReadSeeker) (library.Fact, error) {
	kind := media.Kind(job.Of)
	if job.Kind == JobText {
		words, err := textOf(ctx, kind, job.Path, in)
		return library.Fact{Words: strings.ToLower(words), Read: true}, err
	}
	if kind != media.Photo {
		return factIn(kind, job.Path, in)
	}
	small, err := media.Small(in)
	if err == nil {
		_, err = in.Seek(0, io.SeekStart)
	}
	var look media.Look
	if err == nil {
		look, err = media.LookOf(bytes.NewReader(small), in)
	}
	if errors.Is(err, media.ErrCannotDraw) {
		return library.Fact{}, nil
	}
	return library.Fact{Look: &look}, err
}

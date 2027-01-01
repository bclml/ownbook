package box

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"time"

	"github.com/bclml/yourbook/src/backup"
	"github.com/bclml/yourbook/src/convert"
	"github.com/bclml/yourbook/src/library"
	"github.com/bclml/yourbook/src/media"
)

// Big jobs run one at a time, and only on computers that are up to them: smaller
// copies of videos, which friends on slow connections and browsers that don't
// know the original can play, and the text in scanned papers.

const (
	choresEvery = 15 * time.Minute
	bigVideo    = 20 << 20 // smaller ones that browsers can play stay as they are
	maxReading  = 20_000   // letters kept of one paper
)

// failed is remembered, so that a file nobody can read isn't tried forever.
type smaller struct {
	File   *backup.File `json:"file,omitempty"`
	Failed bool         `json:"failed,omitempty"`
}

func smallerName(id string) string { return "videos/" + id }

func (b *Box) choresLoop(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(choresEvery):
		}
		if b.opts.Ready == nil || !b.opts.Ready() {
			continue
		}
		if err := b.MakeSmaller(ctx, false); err != nil && ctx.Err() == nil && !errors.Is(err, convert.ErrMissing) {
			b.log.Debug("could not make smaller videos", "error", err)
		}
	}
}

// quietHours is when a computer without a fast way can work through the night.
func quietHours(t time.Time) bool { return t.Hour() >= 1 && t.Hour() < 6 }

// MakeSmaller makes smaller copies of the videos that need one. Without a fast
// way it only works at night, unless it has to be now.
func (b *Box) MakeSmaller(ctx context.Context, now bool) error {
	l, err := b.Library()
	if err != nil {
		return nil // there is no backup yet
	}
	store, err := b.mainStore()
	if err != nil {
		return err
	}
	fast := convert.Quick(ctx)
	for _, i := range l.Videos() {
		if media.ShownAs(i.Name) != "" && i.Size < bigVideo {
			continue
		}
		if _, done := b.smallerVideo(store, i.ID); done {
			continue
		}
		if !b.opts.Ready() || !fast && !now && !quietHours(time.Now()) {
			return nil
		}
		if err := b.shrink(ctx, store, i); err != nil {
			return err
		}
	}
	return nil
}

// smallerVideo finds the smaller copy. Done is also true if there can't be one.
func (b *Box) smallerVideo(store *backup.Store, id string) (f *backup.File, done bool) {
	data, err := store.Cached(smallerName(id), func() ([]byte, error) { return nil, errors.New("not made") })
	var s smaller
	if err != nil || json.Unmarshal(data, &s) != nil {
		return nil, false
	}
	return s.File, true
}

func (b *Box) shrink(ctx context.Context, store *backup.Store, i *library.Item) error {
	out, clean, err := convert.Change(ctx, func() (io.ReadSeekCloser, error) { return b.open(i, store) }, "mp4")
	var made *backup.File
	if err != nil {
		if ctx.Err() != nil || errors.Is(err, convert.ErrMissing) {
			return err
		}
	} else {
		defer clean()
		f := backup.File{Path: i.ID + ".mp4", Size: -1}
		if _, err := backup.Fill(ctx, &f, out, store); err != nil {
			return err
		}
		made = &f
	}
	return b.noteSmaller(store, i, made)
}

// noteSmaller remembers the smaller copy of a video, or that none can be made.
func (b *Box) noteSmaller(store *backup.Store, i *library.Item, f *backup.File) error {
	made := smaller{Failed: f == nil}
	if f != nil && (f.Size < i.Size || media.ShownAs(i.Name) == "") {
		made.File = f
	}
	data, err := json.Marshal(made)
	if err != nil {
		return err
	}
	_, err = store.Cached(smallerName(i.ID), func() ([]byte, error) { return data, nil })
	return err
}

// PlayVideo opens a video in a form every browser knows, if there is one.
func (b *Box) PlayVideo(id string) (io.ReadSeekCloser, error) {
	store, err := b.mainStore()
	if err != nil {
		return nil, err
	}
	f, _ := b.smallerVideo(store, id)
	if f == nil {
		return nil, errors.New("this browser can't play this video, and there is no other copy yet")
	}
	return readCloser{store.Open(*f), io.NopCloser(nil)}, nil
}

// Change makes another kind of file of something in the library.
func (b *Box) Change(ctx context.Context, id, kind string) (name string, out io.ReadSeeker, clean func(), err error) {
	i, store, err := b.item(id)
	if err != nil {
		return "", nil, nil, err
	}
	video, sound := kind == "mp4", kind == "mp3" || kind == "m4a" || kind == "wav"
	if i.Kind != media.Video && (video || sound && i.Kind != media.Music || !sound && i.Kind != media.Photo) {
		return "", nil, nil, errors.New("this can't be changed into that")
	}
	f, clean, err := convert.Change(ctx, func() (io.ReadSeekCloser, error) { return b.open(i, store) }, kind)
	if err != nil {
		return "", nil, nil, err
	}
	return strings.TrimSuffix(i.Name, "."+extensionOf(i.Name)) + "." + kind, f, clean, nil
}

func extensionOf(name string) string { return name[strings.LastIndex(name, ".")+1:] }

// TextIn reads the text in a photo or document now.
func (b *Box) TextIn(ctx context.Context, id string) (string, error) {
	i, store, err := b.item(id)
	if err != nil {
		return "", err
	}
	in, err := b.open(i, store)
	if err != nil {
		return "", err
	}
	defer in.Close()
	return textOf(ctx, i.Kind, i.Path(), in)
}

func textOf(ctx context.Context, kind media.Kind, path string, in io.ReadSeeker) (string, error) {
	text, err := "", error(nil)
	switch kind {
	case media.Photo:
		text, err = convert.Text(ctx, in)
	case media.Document:
		if text, err = media.Words(path, in); err != nil || strings.TrimSpace(text) == "" {
			if _, err = in.Seek(0, io.SeekStart); err == nil {
				text, err = convert.Scanned(ctx, in)
			}
		}
	default:
		err = errors.New("there is no text in this kind of file")
	}
	if r := []rune(text); len(r) > maxReading {
		text = string(r[:maxReading])
	}
	return text, err
}

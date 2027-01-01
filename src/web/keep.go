package web

import (
	"context"
	"errors"
	"net/http"
	"slices"

	"github.com/bclml/yourbook/src/box"
	"github.com/bclml/yourbook/src/homelink"
	"github.com/bclml/yourbook/src/keep"
	"github.com/bclml/yourbook/src/older"
	"github.com/bclml/yourbook/src/online"
	"github.com/bclml/yourbook/src/places"
	"github.com/bclml/yourbook/src/talk"
)

type keepRequest struct {
	Friend string `json:"friend"`
	GB     int    `json:"gb"`
	Mbps   int    `json:"mbps"`
	Dir    string `json:"dir"`
}

type sharedRequest struct {
	Author  talk.PersonID `json:"author"`
	Post    string        `json:"post"`
	Message string        `json:"message"`
	N       int           `json:"n"`
}

type elsewhere struct {
	Post    string `json:"post"`
	Account string `json:"account"`
	Body    string `json:"body"`
}

// keeping adds copies of backups at friends' homes, checks of the backup,
// saving what friends allow, and looking after posts on other sites.
func (s *Server) keeping(mux *http.ServeMux) {
	act(s, mux, "keep-for", func(ctx context.Context, b *box.Box, in keepRequest) (none, error) {
		if homelink.Marked(ctx) { // a NAS chooses its own folders
			in.Dir = s.storeFor("friend " + in.Friend[:min(len(in.Friend), 8)])
		}
		return none{}, b.KeepFor(in.Friend, in.GB, in.Dir)
	})
	act(s, mux, "keep-at", func(ctx context.Context, b *box.Box, in keepRequest) (keep.Room, error) {
		return b.KeepAt(ctx, in.Friend, in.Mbps)
	})
	act(s, mux, "keep-back", func(ctx context.Context, b *box.Box, in keepRequest) (none, error) {
		if homelink.Marked(ctx) {
			in.Dir = s.storeFor("brought back")
		}
		if err := box.CanBring(in.Dir); err != nil {
			return none{}, err
		}
		// It can take days, so it must outlive this request. The page shows how
		// it goes.
		s.tasks.Go(func() { b.BringBack(s.ctx, in.Friend, in.Dir) })
		return none{}, nil
	})
	act(s, mux, "check-backup", func(_ context.Context, b *box.Box, _ none) (none, error) {
		s.tasks.Go(func() { b.CheckBackup(s.ctx) })
		return none{}, nil
	})
	act(s, mux, "keep-shared", func(ctx context.Context, b *box.Box, in sharedRequest) (named, error) {
		id, err := b.KeepShared(ctx, in.Author, in.Post, in.Message, in.N)
		return named{id}, err
	})
	act(s, mux, "elsewhere", func(_ context.Context, b *box.Box, _ none) ([]string, error) {
		return b.Online().Elsewhere()
	})
	act(s, mux, "elsewhere-look", func(ctx context.Context, b *box.Box, in elsewhere) ([]online.Seen, error) {
		return b.Online().Look(ctx, in.Post)
	})
	act(s, mux, "elsewhere-change", func(ctx context.Context, b *box.Box, in elsewhere) (none, error) {
		return none{}, b.Online().Change(ctx, in.Post, in.Account, in.Body)
	})
	act(s, mux, "elsewhere-delete", func(ctx context.Context, b *box.Box, in elsewhere) (none, error) {
		return none{}, b.Online().Delete(ctx, in.Post, in.Account)
	})
	act(s, mux, "old-measure", func(ctx context.Context, _ *box.Box, in oldRequest) (oldAnswer, error) {
		if err := in.known(); err != nil {
			return oldAnswer{}, err
		}
		size, err := older.Measure(ctx, in.Path)
		return oldAnswer{size, older.Steps(in.Kind), older.CanRead(in.Kind)}, err
	})
	act(s, mux, "old-copy", func(_ context.Context, b *box.Box, in oldRequest) (none, error) {
		if err := in.known(); err != nil {
			return none{}, err
		}
		s.tasks.Go(func() { b.CopyOld(s.ctx, in.Path, in.Into) })
		return none{}, nil
	})
	act(s, mux, "old-progress", func(_ context.Context, b *box.Box, _ none) (older.Progress, error) {
		return b.OldCopy(), nil
	})
	act(s, mux, "old-read", func(ctx context.Context, b *box.Box, in oldRequest) (none, error) {
		if err := in.known(); err != nil {
			return none{}, err
		}
		return none{}, b.ReadOld(s.ctx, in.Kind, in.Path)
	})
}

type oldRequest struct {
	Kind string `json:"kind"`
	Path string `json:"path"`
	Into string `json:"into"`
}

// known makes sure that it is one of the backups that were found.
func (o oldRequest) known() error {
	if slices.ContainsFunc(places.Backups(), func(f places.Found) bool { return f.Kind == o.Kind && f.Path == o.Path && !f.YourBook }) {
		return nil
	}
	return errors.New("that backup is no longer there; check that its drive is connected")
}

type oldAnswer struct {
	older.Size
	Steps []string `json:"steps"`
	Reads bool     `json:"reads"`
}

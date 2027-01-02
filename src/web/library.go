package web

import (
	"context"
	"errors"
	"mime"
	"net/http"
	"strconv"
	"time"

	"github.com/bclml/yourbook/src/box"
	"github.com/bclml/yourbook/src/convert"
	"github.com/bclml/yourbook/src/library"
	"github.com/bclml/yourbook/src/media"
	"github.com/bclml/yourbook/src/servers"
	"github.com/bclml/yourbook/src/talk"
)

type importRequest struct {
	Paths []string `json:"paths"`
}

// library adds everything about photos, videos, documents and archives.
func (s *Server) library(mux *http.ServeMux) {
	read := func(path string, do func(*box.Box, http.ResponseWriter, *http.Request) error) { s.reads(mux, path, do) }
	read("library", func(b *box.Box, w http.ResponseWriter, r *http.Request) error {
		l, err := b.Library()
		if err != nil {
			return err
		}
		q := r.URL.Query()
		skip, _ := strconv.Atoi(q.Get("skip"))
		limit, _ := strconv.Atoi(q.Get("limit"))
		answer(w, http.StatusOK, l.Find(library.Query{
			Kind: q.Get("kind"), Album: q.Get("album"), From: q.Get("from"), Words: q.Get("words"), Skip: skip, Limit: limit,
		}))
		return nil
	})
	read("library/small", func(b *box.Box, w http.ResponseWriter, r *http.Request) error {
		data, err := b.SmallPicture(r.URL.Query().Get("id"))
		if err != nil {
			return err
		}
		w.Header().Set("Content-Type", "image/jpeg")
		_, err = w.Write(data)
		return ignore(err)
	})
	// As friends would see it: without the place, and not full size.
	read("library/shared", func(b *box.Box, w http.ResponseWriter, r *http.Request) error {
		in, err := b.ForElsewhere(r.URL.Query().Get("id"))
		if err != nil {
			return err
		}
		defer in.Close()
		http.ServeContent(w, r, "", time.Time{}, in)
		return nil
	})
	read("library/file", func(b *box.Box, w http.ResponseWriter, r *http.Request) error {
		item, content, err := b.OpenItem(r.URL.Query().Get("id"))
		if err != nil {
			return err
		}
		defer content.Close()
		// Only types that can't run anything are shown inside the page.
		how, kind := "inline", media.ShownAs(item.Path())
		if kind == "" || r.URL.Query().Has("save") {
			how = "attachment"
		}
		if kind == "" {
			kind = "application/octet-stream"
		}
		w.Header().Set("Content-Type", kind)
		w.Header().Set("Content-Disposition", mime.FormatMediaType(how, map[string]string{"filename": item.Name}))
		http.ServeContent(w, r, "", time.Time{}, content)
		return nil
	})
	read("media", func(b *box.Box, w http.ResponseWriter, r *http.Request) error {
		q := r.URL.Query()
		n, err := strconv.Atoi(q.Get("n"))
		if err != nil {
			return err
		}
		author := talk.PersonID(q.Get("author"))
		show := func(w http.ResponseWriter, r *http.Request) error {
			if id := q.Get("message"); id != "" {
				return b.Talk().ServeMessageMedia(w, r, author, id, n)
			}
			return b.Talk().ServeMedia(w, r, author, q.Get("post"), n)
		}
		if author == b.Talk().Me() {
			return show(w, r) // it is on this box already
		}
		s.playFar(w, r, show)
		return nil
	})
	// A video in a form every browser can play, if the box made one.
	read("library/play", func(b *box.Box, w http.ResponseWriter, r *http.Request) error {
		in, err := b.PlayVideo(r.URL.Query().Get("id"))
		if err != nil {
			return err
		}
		defer in.Close()
		w.Header().Set("Content-Type", "video/mp4")
		http.ServeContent(w, r, "", time.Time{}, in)
		return nil
	})
	read("library/change", func(b *box.Box, w http.ResponseWriter, r *http.Request) error {
		q := r.URL.Query()
		name, out, clean, err := b.Change(r.Context(), q.Get("id"), q.Get("to"))
		if err != nil {
			return err
		}
		defer clean()
		w.Header().Set("Content-Type", convert.Kinds[q.Get("to")])
		w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
		http.ServeContent(w, r, "", time.Time{}, out)
		return nil
	})
	act(s, mux, "library-text", func(ctx context.Context, b *box.Box, in named) (map[string]string, error) {
		text, err := b.TextIn(ctx, in.ID)
		return map[string]string{"text": text}, err
	})
	read("mail-file", func(b *box.Box, w http.ResponseWriter, r *http.Request) error {
		q := r.URL.Query()
		n, err := strconv.Atoi(q.Get("n"))
		if err != nil {
			return err
		}
		return b.Talk().ServeMessageFile(w, r, talk.PersonID(q.Get("author")), q.Get("message"), n)
	})
	read("voice-message", func(b *box.Box, w http.ResponseWriter, r *http.Request) error {
		q := r.URL.Query()
		return b.Talk().ServeVoice(w, r, talk.PersonID(q.Get("author")), q.Get("message"))
	})
	act(s, mux, "server-add", func(_ context.Context, b *box.Box, in box.Server) (none, error) {
		return none{}, b.AddServer(in.Folder, in.Name)
	})
	act(s, mux, "server-find", func(ctx context.Context, _ *box.Box, _ none) ([]servers.Found, error) {
		return servers.Find(ctx), nil
	})
	act(s, mux, "server-shares", func(_ context.Context, _ *box.Box, in servers.SignIn) (sharesFound, error) {
		found, err := servers.Shares(in.Server)
		if errors.Is(err, servers.ErrPassword) {
			return sharesFound{Password: true}, nil
		}
		return sharesFound{Folders: found}, err
	})
	act(s, mux, "server-signin", func(_ context.Context, b *box.Box, in servers.SignIn) (sharesFound, error) {
		found, err := b.SignInTo(in)
		return sharesFound{Folders: found}, err
	})
	act(s, mux, "router", func(_ context.Context, b *box.Box, in recoveryRequest) (none, error) {
		return none{}, b.OpenRouter(in.On)
	})
	act(s, mux, "server-remove", func(_ context.Context, b *box.Box, in box.Server) (none, error) {
		return none{}, b.RemoveServer(in.Folder)
	})
	act(s, mux, "server-pause", func(_ context.Context, b *box.Box, in box.Server) (none, error) {
		return none{}, b.PauseServer(in.Folder, in.Paused)
	})
	act(s, mux, "server-look", func(_ context.Context, b *box.Box, _ none) (none, error) {
		b.LookAgain()
		return none{}, nil
	})
	act(s, mux, "import", func(_ context.Context, b *box.Box, in importRequest) (none, error) {
		return none{}, b.StartImport(s.ctx, in.Paths, func(do func()) { s.tasks.Go(do) })
	})
}

// ignore drops errors from browsers that stopped listening.
func ignore(error) error { return nil }

var errNotSignedIn = errors.New("sign in first")

type sharesFound struct {
	Folders  []string `json:"folders"`
	Password bool     `json:"password"` // it must be signed in to first
}

// reads adds something a browser shows or saves, from the signed-in person's
// own section.
// playFar plays something from a friend's box, see package replay.
func (s *Server) playFar(w http.ResponseWriter, r *http.Request, do func(http.ResponseWriter, *http.Request) error) {
	s.replay.Serve(w, r, signedIn(r.Context()), http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := do(w, r); err != nil {
			answer(w, http.StatusUnprocessableEntity, map[string]string{"error": err.Error()})
		}
	}))
}

func (s *Server) reads(mux *http.ServeMux, path string, do func(*box.Box, http.ResponseWriter, *http.Request) error) {
	mux.HandleFunc("GET /api/"+path, func(w http.ResponseWriter, r *http.Request) {
		b, err := s.house.Box(signedIn(r.Context()))
		if err == nil {
			err = do(b, w, r)
		}
		if err != nil {
			answer(w, http.StatusUnprocessableEntity, map[string]string{"error": err.Error()})
		}
	})
}

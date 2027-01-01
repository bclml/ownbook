package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"

	"github.com/bclml/yourbook/src/backup"
	"github.com/bclml/yourbook/src/box"
	"github.com/bclml/yourbook/src/homelink"
	"github.com/bclml/yourbook/src/places"
	"github.com/bclml/yourbook/src/same"
)

// This file is for the folder that is the same on all of someone's computers,
// for big jobs that another computer does, and for keeping this one awake.

type togetherRequest struct {
	What   string `json:"what"`
	On     bool   `json:"on"`
	Folder string `json:"folder"`
}

type togetherStatus struct {
	same.Status
	Usual    string `json:"usual"` // where the folder would be
	Awake    bool   `json:"awake"`
	CanAwake bool   `json:"canAwake"`
	Helping  bool   `json:"helping"`
}

// deviceName is what this computer calls itself.
func deviceName() string {
	if name, err := os.Hostname(); err == nil && name != "" {
		return name
	}
	return "a computer"
}

// startSame looks after the folders on this computer, which is the box or uses
// one.
func (s *Server) startSame() (err error) {
	s.folders, err = same.Start(s.house.Root(), deviceName(), func(person string) (same.Host, error) {
		if u := s.usingNow(); u != nil {
			return u.agent.SameHost(person)
		}
		b, err := s.house.Box(person)
		if err != nil {
			return nil, errors.New("waiting until you sign in")
		}
		return b.SameHost(deviceName()), nil
	})
	return err
}

func (s *Server) togetherStatus(person string, helping bool) togetherStatus {
	out := togetherStatus{Status: s.folders.Status(person), Awake: s.tools.Awake.On(), CanAwake: s.tools.Awake.Can(), Helping: helping}
	if home, err := places.Home(); err == nil {
		out.Usual = filepath.Join(home, "YourBook")
	}
	return out
}

// together adds what the box answers.
func (s *Server) together(mux *http.ServeMux) {
	act(s, mux, "together", func(ctx context.Context, b *box.Box, in togetherRequest) (none, error) {
		device, ok := homelink.From(ctx)
		if !ok || homelink.Browser(ctx) || in.What != box.SameFolder && in.What != box.BigJobs {
			return none{}, errors.New("only for linked computers")
		}
		return none{}, b.SameBook().Allow(in.What, device.ID, in.On)
	})
	act(s, mux, "same-now", func(ctx context.Context, _ *box.Box, _ none) (togetherStatus, error) {
		return s.togetherStatus(signedIn(ctx), false), nil
	})
	act(s, mux, "same-set", func(ctx context.Context, _ *box.Box, in togetherRequest) (none, error) {
		return none{}, s.folders.Set(signedIn(ctx), in.Folder)
	})
	act(s, mux, "same-answer", func(ctx context.Context, _ *box.Box, in togetherRequest) (none, error) {
		return none{}, s.folders.Answer(signedIn(ctx), in.On)
	})
	act(s, mux, "awake-set", func(_ context.Context, _ *box.Box, in togetherRequest) (none, error) {
		return none{}, s.tools.Awake.Set(in.On)
	})
}

// togetherHere is the same for a computer that uses a box.
func (s *Server) togetherHere(u *using, who func(*http.Request) (string, http.Header, error)) {
	onHere(u, "same-now", who, func(_ context.Context, id string, _ http.Header, _ none) (togetherStatus, error) {
		return s.togetherStatus(id, u.agent.Helping(id)), nil
	})
	onHere(u, "same-set", who, func(ctx context.Context, id string, session http.Header, in togetherRequest) (none, error) {
		if err := u.agent.Join(ctx, id, session, box.SameFolder, in.Folder != ""); err != nil {
			return none{}, err
		}
		return none{}, s.folders.Set(id, in.Folder)
	})
	onHere(u, "same-answer", who, func(_ context.Context, id string, _ http.Header, in togetherRequest) (none, error) {
		return none{}, s.folders.Answer(id, in.On)
	})
	onHere(u, "same-help", who, func(ctx context.Context, id string, session http.Header, in togetherRequest) (none, error) {
		return none{}, u.agent.SetHelping(ctx, id, session, in.On)
	})
	onHere(u, "awake-set", who, func(_ context.Context, _ string, _ http.Header, in togetherRequest) (none, error) {
		return none{}, s.tools.Awake.Set(in.On)
	})
}

// forComputers are requests a linked computer makes by itself, with its pass.
// Each works only for what its person switched on there.
func forComputers() map[string]func(*box.Box, homelink.Device, *http.Request) (any, error) {
	type request struct {
		Epoch string      `json:"epoch"`
		Since int64       `json:"since"`
		ID    string      `json:"id"`
		Can   *box.Skills `json:"can"` // not sent by older helpers
	}
	only := func(what string, do func(*box.Box, homelink.Device, *http.Request, request) (any, error)) func(*box.Box, homelink.Device, *http.Request) (any, error) {
		return func(b *box.Box, d homelink.Device, r *http.Request) (any, error) {
			if !b.SameBook().Allowed(what, d.ID) {
				return nil, errors.New("switch this on again on this computer")
			}
			var in request
			if r.URL.Path != "/api/upload/folder-put" && r.URL.Path != "/api/upload/job-done" {
				if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
					return nil, err
				}
			}
			return do(b, d, r, in)
		}
	}
	data := func(content []byte, err error) (any, error) { return map[string][]byte{"data": content}, err }
	return map[string]func(*box.Box, homelink.Device, *http.Request) (any, error){
		"POST /api/upload/folder-news": only(box.SameFolder, func(b *box.Box, _ homelink.Device, _ *http.Request, in request) (any, error) {
			return b.SameBook().News(in.Epoch, in.Since), nil
		}),
		"POST /api/upload/folder-put": only(box.SameFolder, func(b *box.Box, d homelink.Device, r *http.Request, _ request) (any, error) {
			var changes []same.Change
			if err := json.NewDecoder(r.Body).Decode(&changes); err != nil {
				return nil, err
			}
			return b.SameBook().Put(r.Context(), d.Name, changes)
		}),
		"POST /api/upload/folder-piece": only(box.SameFolder, func(b *box.Box, _ homelink.Device, _ *http.Request, in request) (any, error) {
			if !b.SameBook().Holds(backup.PieceID(in.ID)) {
				return nil, errors.New("that isn't in the folder now")
			}
			return data(b.Piece(backup.PieceID(in.ID)))
		}),
		"POST /api/upload/job-next": only(box.BigJobs, func(b *box.Box, d homelink.Device, r *http.Request, in request) (any, error) {
			if in.Can == nil {
				job, err := b.NextJob(r.Context(), d.ID)
				return map[string]*box.Job{"job": job}, err
			}
			job, err := b.Work(r.Context(), d.ID, d.Name, *in.Can)
			return map[string]*box.Job{"job": job}, err
		}),
		"POST /api/upload/job-piece": only(box.BigJobs, func(b *box.Box, d homelink.Device, _ *http.Request, in request) (any, error) {
			return data(b.JobPiece(d.ID, backup.PieceID(in.ID)))
		}),
		"POST /api/upload/job-done": only(box.BigJobs, func(b *box.Box, d homelink.Device, r *http.Request, _ request) (any, error) {
			var done box.Done
			if err := json.NewDecoder(r.Body).Decode(&done); err != nil {
				return nil, err
			}
			return none{}, b.JobDone(d.ID, done)
		}),
		"POST /api/upload/job-listen": only(box.BigJobs, func(b *box.Box, d homelink.Device, r *http.Request, in request) (any, error) {
			if in.Can == nil || !in.Can.Hears {
				return nil, errors.New("this computer can't understand speech")
			}
			return map[string]*box.Job{"job": b.Listen(r.Context(), d.ID, d.Name, *in.Can)}, nil
		}),
		"POST /api/upload/copy-list": only(box.BigJobs, func(b *box.Box, d homelink.Device, _ *http.Request, in request) (any, error) {
			if in.Can == nil {
				return nil, errors.New("how much room is there?")
			}
			files, err := b.CopyList(d.ID, d.Name, *in.Can)
			return map[string][]string{"files": files}, err
		}),
		"POST /api/upload/copy-file": only(box.BigJobs, func(b *box.Box, d homelink.Device, _ *http.Request, in request) (any, error) {
			return data(b.CopyFile(d.ID, in.ID))
		}),
		"POST /api/upload/copy-done": only(box.BigJobs, func(b *box.Box, d homelink.Device, _ *http.Request, _ request) (any, error) {
			return none{}, b.CopyDone(d.ID)
		}),
	}
}

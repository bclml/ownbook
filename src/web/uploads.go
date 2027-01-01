package web

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net/http"
	"slices"
	"strings"

	"github.com/bclml/yourbook/src/backup"
	"github.com/bclml/yourbook/src/box"
	"github.com/bclml/yourbook/src/homelink"
	"github.com/bclml/yourbook/src/linked"
)

// Listings of very large folders need far more room than any other request.
const maxListing = 256 << 20

// maxStudioPart is a little more than the studio sends at once.
const maxStudioPart = 16 << 20

// maxLearned is for all the words of a long document.
const maxLearned = 32 << 20

// maxAdded is the biggest single file that can be added from a browser.
const maxAdded = 64 << 30

func limitFor(path string) int64 {
	switch path {
	case "/api/upload/piece":
		return backup.PieceSize
	case "/api/library/add":
		return maxAdded
	case "/api/ask", "/api/phone-greeting":
		return 2 << 20
	case "/api/pages-copy":
		return maxCopy
	case "/api/upload/job-done":
		return maxLearned
	case "/api/upload/finish", "/api/upload/folder-put":
		return maxListing
	}
	if r, ok := strings.CutPrefix(path, studioPath); ok && r == "part" {
		return maxStudioPart
	}
	return maxRequest
}

type named struct {
	ID string `json:"id"`
}

// uploads adds what linked computers need to back up and restore.
func (s *Server) uploads(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/library/add", func(w http.ResponseWriter, r *http.Request) {
		b, err := s.house.Box(signedIn(r.Context()))
		var id string
		if err == nil {
			id, err = b.AddFile(r.Context(), r.URL.Query().Get("name"), r.Body)
		}
		if err != nil {
			answer(w, http.StatusUnprocessableEntity, map[string]string{"error": err.Error()})
			return
		}
		answer(w, http.StatusOK, named{id})
	})
	mux.HandleFunc("POST /api/library/picture", func(w http.ResponseWriter, r *http.Request) {
		b, err := s.house.Box(signedIn(r.Context()))
		if err == nil {
			err = b.KeepFilmPicture(r.URL.Query().Get("id"), r.Body)
		}
		if err != nil {
			answer(w, http.StatusUnprocessableEntity, map[string]string{"error": err.Error()})
			return
		}
		answer(w, http.StatusOK, none{})
	})
	mux.HandleFunc("GET /api/whoami", func(w http.ResponseWriter, r *http.Request) {
		id := signedIn(r.Context())
		if _, err := s.house.Box(id); err != nil {
			answer(w, http.StatusUnprocessableEntity, map[string]string{"error": errNotSignedIn.Error()})
			return
		}
		answer(w, http.StatusOK, named{id})
	})
	act(s, mux, "computer-pass", func(ctx context.Context, b *box.Box, _ none) (map[string]string, error) {
		device, _ := homelink.From(ctx)
		pass, err := b.NewPass(device.ID)
		return map[string]string{"pass": pass}, err
	})
	act(s, mux, "away-card", func(ctx context.Context, b *box.Box, in struct {
		Fresh bool `json:"fresh"`
	}) (box.AwayCard, error) {
		device, _ := homelink.From(ctx)
		return b.AwayCard(device.ID, in.Fresh)
	})
	// live shows everyone's backups to whoever runs the box, and only their own
	// to others. It tells how much, and never which files.
	act(s, mux, "live", func(ctx context.Context, own *box.Box, _ none) ([]box.Live, error) {
		out := []box.Live{}
		for _, p := range s.house.People() {
			b, err := s.house.Box(p.ID)
			if err != nil || b != own && !s.runner(ctx) {
				continue
			}
			for _, l := range b.Live() {
				l.Person, l.Name = p.ID, p.Name
				out = append(out, l)
			}
		}
		slices.SortStableFunc(out, func(x, y box.Live) int {
			if x.Busy == y.Busy {
				return 0
			} else if x.Busy {
				return -1
			}
			return 1
		})
		return out, nil
	})
	act(s, mux, "snapshot", func(_ context.Context, b *box.Box, in named) (backup.Snapshot, error) {
		return b.Snapshot(in.ID)
	})
	mux.HandleFunc("POST /api/piece", func(w http.ResponseWriter, r *http.Request) {
		var in named
		b, err := s.house.Box(signedIn(r.Context()))
		if err == nil {
			err = json.NewDecoder(r.Body).Decode(&in)
		}
		var data []byte
		if err == nil {
			data, err = b.Piece(backup.PieceID(in.ID))
		}
		if err != nil {
			answer(w, http.StatusUnprocessableEntity, map[string]string{"error": err.Error()})
			return
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Write(data)
	})
	own := map[string]func(*box.Box, homelink.Device, *http.Request) (any, error){
		"GET /api/upload/ready": func(*box.Box, homelink.Device, *http.Request) (any, error) { return none{}, nil },
		"POST /api/upload/latest": func(b *box.Box, d homelink.Device, r *http.Request) (any, error) {
			var in struct {
				Source string `json:"source"`
			}
			if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
				return nil, err
			}
			return b.Latest(d.ID, in.Source)
		},
		"POST /api/upload/piece": func(b *box.Box, d homelink.Device, r *http.Request) (any, error) {
			data, err := io.ReadAll(r.Body)
			if err != nil {
				return nil, err
			}
			b.Arriving(d.ID, d.Name, len(data))
			id, fresh, err := b.PutPiece(r.Context(), data)
			return map[string]any{"id": id, "new": fresh}, err
		},
		"POST /api/upload/progress": func(b *box.Box, d homelink.Device, r *http.Request) (any, error) {
			var in struct {
				Done backup.Progress `json:"done"`
				Over bool            `json:"over"`
			}
			if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
				return nil, err
			}
			b.Progress(d.ID, d.Name, in.Done, in.Over)
			return none{}, nil
		},
		"POST /api/upload/same": func(b *box.Box, d homelink.Device, r *http.Request) (any, error) {
			var in box.SameRequest
			if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
				return nil, err
			}
			return b.Same(r.Context(), d.ID, in)
		},
		"POST /api/upload/finish": func(b *box.Box, d homelink.Device, r *http.Request) (any, error) {
			var snap backup.Snapshot
			if err := json.NewDecoder(r.Body).Decode(&snap); err != nil {
				return nil, err
			}
			snap.Device, snap.Computer = d.ID, d.Name // not what it says itself
			return none{}, b.AcceptBackup(snap)
		},
	}
	maps.Copy(own, forComputers())
	for path, do := range own {
		mux.HandleFunc(path, func(w http.ResponseWriter, r *http.Request) {
			b, device, err := s.uploader(r)
			if err != nil {
				answer(w, http.StatusForbidden, map[string]string{"error": err.Error()})
				return
			}
			out, err := do(b, device, r)
			if err != nil {
				answer(w, http.StatusUnprocessableEntity, map[string]string{"error": err.Error()})
				return
			}
			answer(w, http.StatusOK, out)
		})
	}
}

// uploader checks a linked computer's pass. It is tied to that computer's key,
// so a copied pass is useless elsewhere.
func (s *Server) uploader(r *http.Request) (*box.Box, homelink.Device, error) {
	device, ok := homelink.From(r.Context())
	person, pass, _ := strings.Cut(r.Header.Get(linked.PassHeader), ":")
	if !ok {
		return nil, device, errors.New("only for linked computers")
	}
	b, err := s.house.Box(person)
	if err != nil {
		return nil, device, errors.New("waiting until you sign in, because the box restarted")
	}
	if !b.CheckPass(device.ID, pass) {
		return nil, device, errors.New("open Backup on this computer and choose your folders again")
	}
	return b, device, nil
}

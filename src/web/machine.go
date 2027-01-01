package web

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/bclml/yourbook/src/box"
	"github.com/bclml/yourbook/src/homelink"
)

// A box on the YourBook system has no screen, so the person who runs it does
// that from a linked computer. These actions never take a path, only names
// from lists the box made itself.
var fromHomeOnMachine = map[string]bool{
	"/api/machine": true, "/api/machine-keep": true, "/api/machine-show": true, "/api/machine-copy": true,
	"/api/machine-replace": true, "/api/home-code": true, "/api/home-remove": true, "/api/home-browsers": true, "/api/home-browser": true,
	"/api/backups-here": true, "/api/recover": true, "/api/ask-friends": true, "/api/recover-friends": true,
	"/api/gear": true, "/api/gear/pace": true, "/api/gear/disks": true,
	"/api/gear/update": true, "/api/gear/update-look": true, "/api/gear/update-set": true, "/api/gear/restart": true,
	"/api/bring": true, "/api/keep-for": true, "/api/keep-back": true,
}

type machineRequest struct {
	Volume string `json:"volume"`
	Name   string `json:"name"`
	Words  string `json:"words"`
}

func (s *Server) machineActions(mux *http.ServeMux) {
	if s.machine == nil {
		return
	}
	mux.HandleFunc("GET /api/machine", func(w http.ResponseWriter, r *http.Request) {
		if !s.runner(r.Context()) {
			answer(w, http.StatusForbidden, map[string]string{"error": "only the person who runs this box can see that"})
			return
		}
		answer(w, http.StatusOK, s.machine.Status())
	})
	for path, do := range map[string]func(*box.Box, machineRequest) error{
		"machine-keep": func(_ *box.Box, in machineRequest) error { return s.machine.Keep(in.Volume) },
		"machine-show": func(b *box.Box, in machineRequest) error {
			folder, err := s.machine.Inside(in.Name)
			if err != nil {
				return err
			}
			return b.AddServer(folder, in.Name)
		},
		"machine-copy": func(b *box.Box, in machineRequest) error { return s.copyOld(b, in.Name) },
		"machine-replace": func(_ *box.Box, in machineRequest) error {
			if s.machine.Status().Retry {
				return s.machine.Again(in.Words)
			}
			return s.machine.Replace(in.Words)
		},
	} {
		act(s, mux, path, func(ctx context.Context, b *box.Box, in machineRequest) (none, error) {
			if !s.runner(ctx) {
				return none{}, errors.New("only the person who runs this box can do that")
			}
			return none{}, do(b, in)
		})
	}
}

// copyOld backs up a folder from the old disks into the person's section.
func (s *Server) copyOld(b *box.Box, name string) error {
	folder, err := s.machine.Inside(name)
	if err != nil {
		return err
	}
	if !s.machine.Status().Finished {
		return errors.New("the box needs its new storage first")
	}
	if b.Status().Busy {
		return errors.New("a backup is running; try again when it is finished")
	}
	// Only once: the old files don't change, and their drive can be put away.
	s.tasks.Go(func() { b.BackUp(s.ctx, folder) })
	return nil
}

// StoreIn gives everyone a backup folder of their own inside dir.
func StoreIn(dir string) func(string) string {
	return func(person string) string {
		name := strings.Trim(strings.Map(func(r rune) rune {
			if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
				return r
			}
			return '-'
		}, strings.ToLower(person)), "-")
		if name == "" {
			name = "person"
		}
		path := filepath.Join(dir, name)
		for n := 2; ; n++ {
			if _, err := os.Stat(path); err != nil {
				return path
			}
			path = filepath.Join(dir, name+"-"+strconv.Itoa(n))
		}
	}
}

// elsewhere reports whether someone uses this box from another computer, when
// it has a screen of its own.
func (s *Server) elsewhere(ctx context.Context) bool {
	return homelink.Marked(ctx) && s.machine == nil && !s.headless
}

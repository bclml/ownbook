package web

import (
	"context"
	"errors"
	"net/http"
	"os"

	"github.com/bclml/yourbook/src/awake"
	"github.com/bclml/yourbook/src/flash"
	"github.com/bclml/yourbook/src/hardware"
	"github.com/bclml/yourbook/src/homelink"
	"github.com/bclml/yourbook/src/sponsor"
	"github.com/bclml/yourbook/src/tools"
	"github.com/bclml/yourbook/src/update"
)

// Tools are about a computer itself and not about anyone's section.
type Tools struct {
	Sponsors *sponsor.Board
	Watch    *hardware.Watch
	Update   *update.Updater
	Maker    *flash.Maker
	Awake    *awake.Keeper // nil where it makes no sense
	// Restart starts the program or machine again, to use a new version.
	Restart func() error
	// Slot is the copy of the system in use, on a YourBook system.
	Slot string
}

type gear struct {
	Computer hardware.Computer `json:"computer"`
	Disks    []hardware.Disk   `json:"disks"`
	Tools    []tools.Tool      `json:"tools"`
	Update   update.Status     `json:"update"`
	Slot     string            `json:"slot,omitempty"`
	Drive    flash.Progress    `json:"drive"`
	CanMake  bool              `json:"canMake"`
}

type gearRequest struct {
	Night  bool          `json:"night"` // put new versions in place at night
	Words  string        `json:"words"`
	Bits   int           `json:"bits"`
	Memory float64       `json:"memory"`
	Bays   int           `json:"bays"`
	Pace   hardware.Pace `json:"pace"`
	Off    bool          `json:"off"`
	Skip   string        `json:"skip"`
	Drive  flash.Drive   `json:"drive"`
	Kind   string        `json:"kind"`
	Image  string        `json:"image"`
	WiFi   *flash.WiFi   `json:"wifi"`
}

type made struct {
	Code string `json:"code"`
}

// hardware adds the tools of this computer. The page asks for "gear/..." about
// the box, and "gear-here/..." about the computer in front of the person. They
// are the same unless this computer uses another box.
func (s *Server) hardware(mux *http.ServeMux, name string, may func(*http.Request) bool) {
	if s.tools.Watch == nil {
		return
	}
	t := s.tools
	add := func(path string, do func(context.Context, gearRequest) (any, error)) {
		handle(mux, name+path, func(_ http.ResponseWriter, r *http.Request, in gearRequest) (any, error) {
			if !may(r) {
				return nil, errors.New("only the person who runs this box can do that")
			}
			return do(r.Context(), in)
		})
	}
	add("", func(context.Context, gearRequest) (any, error) {
		return gear{
			Computer: t.Watch.Now(), Disks: t.Watch.Disks(), Tools: tools.List(), Update: t.Update.Status(), Slot: t.Slot,
			Drive: t.Maker.Status(), CanMake: s.machine == nil,
		}, nil
	})
	add("/pace", func(_ context.Context, in gearRequest) (any, error) { return none{}, t.Watch.Choose(in.Pace) })
	add("/disks", func(ctx context.Context, _ gearRequest) (any, error) { return t.Watch.Look(ctx), nil })
	add("/update-now", func(context.Context, gearRequest) (any, error) { return t.Update.Status(), nil })
	add("/update-look", func(ctx context.Context, _ gearRequest) (any, error) { return none{}, t.Update.Look(ctx) })
	add("/update-set", func(_ context.Context, in gearRequest) (any, error) {
		return none{}, t.Update.Set(in.Off, in.Skip, in.Night)
	})
	add("/update", func(context.Context, gearRequest) (any, error) {
		s.tasks.Go(func() { _ = t.Update.Install(s.ctx) }) // the status tells how it went
		return none{}, nil
	})
	add("/restart", func(context.Context, gearRequest) (any, error) {
		if t.Restart == nil {
			return nil, errors.New("close YourBook and start it again")
		}
		return none{}, t.Restart()
	})
	if s.machine != nil {
		return // a box doesn't write drives for others
	}
	add("/drives", func(ctx context.Context, _ gearRequest) (any, error) { return flash.Drives(ctx) })
	add("/make", func(ctx context.Context, in gearRequest) (any, error) { return s.makeDrive(ctx, in) })
	add("/make-stop", func(context.Context, gearRequest) (any, error) { return none{}, t.Maker.Stop() })
}

// download gets a file of the newest release, if it isn't here yet.
func (s *Server) download(ctx context.Context, kind string, tell func(float64)) (string, error) {
	r, err := s.tools.Update.Latest()
	if err != nil {
		if err := s.tools.Update.Look(ctx); err != nil {
			return "", err
		}
		if r, err = s.tools.Update.Latest(); err != nil {
			return "", err
		}
	}
	return s.tools.Update.Get(ctx, r, kind, tell)
}

// makeDrive prepares a stick for a new box. The code it returns is the only way
// into that box.
func (s *Server) makeDrive(ctx context.Context, in gearRequest) (made, error) {
	image := func(context.Context, func(float64)) (string, error) { return in.Image, nil }
	if in.Image == "" {
		kind := map[string]string{"": "stick/amd64", "64": "stick/amd64", "32": "stick/386", "pi": "stick/arm64"}[in.Kind]
		if kind == "" {
			return made{}, errors.New("choose the kind of computer")
		}
		image = func(ctx context.Context, tell func(float64)) (string, error) { return s.download(ctx, kind, tell) }
	} else if info, err := os.Stat(in.Image); err != nil || !info.Mode().IsRegular() {
		return made{}, errors.New("that file was not found")
	}
	code, files, err := homelink.PrepareFiles()
	if err != nil {
		return made{}, err
	}
	return made{code}, s.tools.Maker.Start(s.ctx, image, in.Drive, in.Words, flash.Seed{Files: files, WiFi: in.WiFi})
}

package web

import (
	"context"
	"errors"
	"net/http"

	"github.com/bclml/yourbook/src/box"
	"github.com/bclml/yourbook/src/homelink"
	"github.com/bclml/yourbook/src/places"
)

type folderRequest struct {
	Path string `json:"path"`
	Name string `json:"name"`
}

// whereRoutes adds choosing the folder for everyone's backups.
func (s *Server) whereRoutes(mux *http.ServeMux) {
	// Other devices must not see this computer's folders, unless the box has no
	// screen of its own. Then only the person who runs it may.
	may := func(r *http.Request) error {
		if !homelink.Marked(r.Context()) || (s.machine != nil || s.headless) && s.runner(r.Context()) {
			return nil
		}
		return errors.New("do this on the box's own computer")
	}
	handle(mux, "folders-in", func(_ http.ResponseWriter, r *http.Request, in folderRequest) (places.Look, error) {
		if err := may(r); err != nil {
			return places.Look{}, err
		}
		return places.In(in.Path)
	})
	handle(mux, "folder-new", func(_ http.ResponseWriter, r *http.Request, in folderRequest) (places.Folder, error) {
		if err := may(r); err != nil {
			return places.Folder{}, err
		}
		path, err := places.New(in.Path, in.Name)
		return places.Folder{Name: in.Name, Path: path}, err
	})
	act(s, mux, "backup-folder", func(ctx context.Context, _ *box.Box, in folderRequest) (none, error) {
		if homelink.Marked(ctx) && s.machine == nil && !s.headless {
			return none{}, errors.New("do this on the box's own computer")
		}
		return none{}, s.house.SetFolder(signedIn(ctx), in.Path)
	})
}

// placeFor says where a new person's backup goes.
func (s *Server) placeFor(name string) string {
	if folder := s.house.Folder(); folder != "" {
		return s.house.PlaceIn(folder, name)
	}
	return s.storeFor(name)
}

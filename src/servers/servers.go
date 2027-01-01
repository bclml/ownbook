// Package servers shows files that stay where they are, such as on a network
// drive or another server at home. It keeps only a list of them. It never
// writes to, renames or deletes anything there.
package servers

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/bclml/yourbook/src/media"
)

// File is one file on a server. Path uses forward slashes.
type File struct {
	Path     string    `json:"path"`
	Size     int64     `json:"size"`
	Modified time.Time `json:"modified"`
	Taken    time.Time `json:"taken,omitzero"`
	Drawn    bool      `json:"drawn,omitempty"` // a small picture was made, or can't be
}

// List is what a folder held when it was last looked at.
type List struct {
	Folder  string    `json:"folder"`
	Looked  time.Time `json:"looked"`
	Files   []File    `json:"files"`
	Skipped int       `json:"skipped,omitempty"` // folders and files that could not be read
}

// ErrEmpty means a folder that had files now looks empty. That is usually a
// drive that is not connected, so the old list is kept.
var ErrEmpty = errors.New("the folder is empty now; check that the drive is connected")

// Look lists a folder again. Only files that changed are opened, and only
// their first part is read, to find when a photo or video was made. If it
// fails, the previous list still stands.
func Look(ctx context.Context, folder string, previous List) (List, error) {
	known := make(map[string]File, len(previous.Files))
	for _, f := range previous.Files {
		known[f.Path] = f
	}
	out := List{Folder: folder, Files: []File{}}
	err := filepath.WalkDir(folder, func(path string, d fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if path == folder {
			return err // the server is off, or this is no longer shared
		}
		rel, relErr := filepath.Rel(folder, path)
		if relErr != nil {
			return relErr
		}
		rel = filepath.ToSlash(rel)
		if err != nil { // what was there before still counts
			out.Skipped++
			for _, f := range previous.Files {
				if strings.HasPrefix(f.Path, rel+"/") {
					out.Files = append(out.Files, f)
				}
			}
			return nil
		}
		if d.IsDir() {
			if private(d.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() || private(d.Name()) || media.KindOf(d.Name()) == media.Other {
			return nil
		}
		old, had := known[rel]
		info, err := d.Info()
		if err != nil {
			out.Skipped++
			if had {
				out.Files = append(out.Files, old)
			}
			return nil
		}
		f := File{Path: rel, Size: info.Size(), Modified: info.ModTime().UTC()}
		if had && old.Size == f.Size && old.Modified.Equal(f.Modified) {
			f = old
		} else {
			f.Taken = taken(path)
		}
		if f.Size > 0 {
			out.Files = append(out.Files, f)
		}
		return nil
	})
	if err != nil {
		return previous, err
	}
	if len(out.Files) == 0 && len(previous.Files) > 0 {
		return previous, ErrEmpty
	}
	out.Looked = time.Now().UTC()
	return out, nil
}

// private spots folders that network drives and computers keep for themselves,
// such as their own small pictures and deleted files.
func private(name string) bool {
	switch strings.ToLower(name) {
	case "#recycle", "#snapshot", "$recycle.bin", "system volume information", "lost+found":
		return true
	}
	return strings.HasPrefix(name, ".") || strings.HasPrefix(name, "@")
}

const firstPart = 1 << 20

func taken(path string) time.Time {
	switch media.KindOf(path) {
	case media.Photo, media.Video:
	default:
		return time.Time{}
	}
	in, err := os.Open(path)
	if err != nil {
		return time.Time{}
	}
	defer in.Close()
	start, _ := io.ReadAll(io.LimitReader(in, firstPart))
	return media.Taken(path, start)
}

// Open reads a file in a folder. It can't be led outside the folder, and
// refuses a file that is no longer the one that was listed.
func Open(folder string, f File) (io.ReadSeekCloser, error) {
	root, err := os.OpenRoot(folder)
	if err != nil {
		return nil, errors.New("the server with this file can't be reached right now")
	}
	defer root.Close()
	in, err := root.Open(filepath.FromSlash(f.Path))
	if err != nil {
		return nil, errors.New("this file is no longer on the server, or the server can't be reached")
	}
	info, err := in.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() != f.Size || !info.ModTime().Equal(f.Modified) {
		in.Close()
		return nil, errors.New("this file changed on the server; it will show again after the next look")
	}
	return in, nil
}

package backup

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

const (
	pieceSize    = 4 << 20
	snapshotTime = "20060102T150405.000Z"
)

// Snapshot is a folder as it was at one moment.
type Snapshot struct {
	ID       string    `json:"-"`
	Source   string    `json:"source"`
	Time     time.Time `json:"time"`
	Files    []File    `json:"files"`
	Problems []Problem `json:"problems,omitempty"`
}

// File is one file in a snapshot. Path uses forward slashes.
type File struct {
	Path     string    `json:"path"`
	Size     int64     `json:"size"`
	Modified time.Time `json:"modified"`
	Pieces   []PieceID `json:"pieces"`
}

// Problem is something that could not be backed up, copied or verified.
type Problem struct {
	Path   string `json:"path"`
	Reason string `json:"reason"`
}

// Snapshots lists everything in the store, oldest first. Damaged snapshots are
// reported as problems and do not hide the good ones.
func (s *Store) Snapshots() ([]Snapshot, []Problem, error) {
	ids, err := s.snapshotIDs()
	if err != nil {
		return nil, nil, err
	}
	var out []Snapshot
	var problems []Problem
	for _, id := range ids {
		snap, err := s.Snapshot(id)
		if err != nil {
			problems = append(problems, Problem{snapshotsDir + "/" + id, err.Error()})
			continue
		}
		out = append(out, snap)
	}
	return out, problems, nil
}

// Snapshot loads one snapshot.
func (s *Store) Snapshot(id string) (Snapshot, error) {
	if id == "" || strings.ContainsAny(id, `/\:`) || !filepath.IsLocal(id) {
		return Snapshot{}, errors.New("bad snapshot name")
	}
	data, err := s.readSealed(snapshotsDir + "/" + id)
	if err != nil {
		return Snapshot{}, err
	}
	var snap Snapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		return Snapshot{}, err
	}
	snap.ID = id
	return snap, nil
}

// Backup records a folder. A file that cannot be read is listed as a problem
// and keeps its previous version, so it never looks as if it was deleted.
func (s *Store) Backup(ctx context.Context, folder string) (Snapshot, error) {
	folder, err := resolve(folder)
	if err != nil {
		return Snapshot{}, err
	}
	store, err := resolve(s.dir)
	if err != nil {
		return Snapshot{}, err
	}
	if inside(store, folder) || inside(folder, store) {
		return Snapshot{}, errors.New("the backup store and the folder must not be inside each other")
	}
	previous, err := s.latest(folder)
	if err != nil {
		return Snapshot{}, err
	}
	now := time.Now().UTC()
	b := &run{store: s, folder: folder, previous: previous, snap: Snapshot{
		ID: now.Format(snapshotTime) + "-" + randomSuffix(), Source: folder, Time: now, Files: []File{},
	}}
	if err := filepath.WalkDir(folder, func(path string, d fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return b.visit(path, d, err)
	}); err != nil {
		return Snapshot{}, err
	}
	data, err := json.Marshal(b.snap)
	if err != nil {
		return Snapshot{}, err
	}
	return b.snap, s.writeSealed(snapshotsDir+"/"+b.snap.ID, data)
}

func resolve(path string) (string, error) {
	path, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(path)
}

func inside(path, parent string) bool {
	rel, err := filepath.Rel(parent, path)
	return err == nil && filepath.IsLocal(rel)
}

// latest finds the files of the newest readable snapshot of a folder.
func (s *Store) latest(folder string) (map[string]File, error) {
	ids, err := s.snapshotIDs()
	if err != nil {
		return nil, err
	}
	files := map[string]File{}
	for _, id := range slices.Backward(ids) {
		snap, err := s.Snapshot(id)
		if err != nil || snap.Source != folder {
			continue
		}
		for _, f := range snap.Files {
			files[f.Path] = f
		}
		break
	}
	return files, nil
}

type run struct {
	store    *Store
	folder   string
	previous map[string]File
	snap     Snapshot
}

func (b *run) visit(path string, d fs.DirEntry, walkErr error) error {
	if path == b.folder {
		return walkErr // an unreadable or unplugged folder is a failure, not an empty backup
	}
	rel, err := filepath.Rel(b.folder, path)
	if err != nil {
		return err
	}
	rel = filepath.ToSlash(rel)
	if walkErr != nil {
		b.problem(rel, walkErr)
		for old, f := range b.previous {
			if strings.HasPrefix(old, rel+"/") {
				b.snap.Files = append(b.snap.Files, f)
			}
		}
		return nil
	}
	if d.IsDir() || unfinished(d.Name()) {
		return nil
	}
	if !d.Type().IsRegular() {
		b.problem(rel, errors.New("links and special files are not backed up"))
		return nil
	}
	old, known := b.previous[rel]
	f, err := b.file(path, rel, old, known)
	var storeErr *storeError
	if errors.As(err, &storeErr) {
		return err
	}
	if err != nil {
		b.problem(rel, err)
		if !known {
			return nil
		}
		f = old
	}
	b.snap.Files = append(b.snap.Files, f)
	return nil
}

func (b *run) problem(path string, err error) {
	b.snap.Problems = append(b.snap.Problems, Problem{path, err.Error()})
}

// unfinished spots downloads still in progress.
func unfinished(name string) bool {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".part", ".crdownload", ".tmp":
		return true
	}
	return false
}

// storeError means the store itself failed, such as a full drive. That stops
// the backup, unlike a problem with a single file.
type storeError struct{ err error }

func (e *storeError) Error() string { return "write to backup store: " + e.err.Error() }
func (e *storeError) Unwrap() error { return e.err }

func (b *run) file(path, rel string, old File, known bool) (File, error) {
	in, err := os.Open(path)
	if err != nil {
		return File{}, err
	}
	defer in.Close()
	before, err := in.Stat()
	if err != nil {
		return File{}, err
	}
	f := File{Path: rel, Size: before.Size(), Modified: before.ModTime().UTC(), Pieces: []PieceID{}}
	if known && old.Size == f.Size && old.Modified.Equal(f.Modified) &&
		!slices.ContainsFunc(old.Pieces, func(id PieceID) bool { return !b.store.has(id) }) {
		return old, nil
	}
	buf := make([]byte, min(pieceSize, f.Size+1))
	var total int64
	for {
		n, err := io.ReadFull(in, buf)
		if n > 0 {
			id, putErr := b.store.put(buf[:n])
			if putErr != nil {
				return File{}, &storeError{putErr}
			}
			f.Pieces = append(f.Pieces, id)
			total += int64(n)
		}
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			break
		}
		if err != nil {
			return File{}, err
		}
	}
	after, err := in.Stat()
	if err != nil {
		return File{}, err
	}
	if total != f.Size || after.Size() != f.Size || !after.ModTime().Equal(before.ModTime()) {
		return File{}, fmt.Errorf("changed while it was being read")
	}
	return f, nil
}

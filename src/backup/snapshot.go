package backup

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/bclml/yourbook/src/media"
	"github.com/bclml/yourbook/src/store"
)

const (
	pieceSize    = 4 << 20
	snapshotTime = "20060102T150405.000Z"
)

// Snapshot is a folder as it was at one moment, or an imported archive.
type Snapshot struct {
	ID       string    `json:"-"`
	Source   string    `json:"source"`
	Device   string    `json:"device,omitempty"`   // empty for the box's own computer
	Computer string    `json:"computer,omitempty"` // that device's name
	Import   string    `json:"import,omitempty"`   // the site an archive came from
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
	Taken    time.Time `json:"taken,omitzero"` // when a photo or video was made, if known
	About    *About    `json:"about,omitempty"`
	Freed    bool      `json:"freed,omitempty"` // removed from the phone it came from, to make room
}

// About is what a site knew about a file.
type About struct {
	Title       string   `json:"title,omitempty"`
	Description string   `json:"description,omitempty"`
	Albums      []string `json:"albums,omitempty"`
	Latitude    float64  `json:"latitude,omitempty"`
	Longitude   float64  `json:"longitude,omitempty"`
}

// Pieces is where file content goes: a store here, or one on another computer.
type Pieces interface {
	Has(PieceID) bool
	// Put keeps some content, and reports whether it was new.
	Put(context.Context, []byte) (id PieceID, fresh bool, err error)
}

// Problem is something that could not be backed up, copied or verified.
type Problem struct {
	Path   string `json:"path"`
	Reason string `json:"reason"`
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
	if data, err = stretch(data); err != nil {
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
	return s.BackupInto(ctx, folder, s)
}

// BackupInto does the same with pieces that are also watched, see Measured.
func (s *Store) BackupInto(ctx context.Context, folder string, to Pieces) (Snapshot, error) {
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
	previous, err := s.Latest("", folder)
	if err != nil {
		return Snapshot{}, err
	}
	snap, err := Scan(ctx, folder, previous, to)
	if err != nil {
		return Snapshot{}, err
	}
	return s.saveChanged(snap)
}

// Watcher is for Pieces that want to know how far a scan is. It is told after
// each file. SoFar is a complete snapshot at that moment: files that the scan
// didn't get to yet are in it as they were the last time.
type Watcher interface {
	Scanned(files int, soFar func() Snapshot) error
}

func (b *run) soFar() Snapshot {
	out := b.snap
	out.Files, out.Problems = slices.Clone(b.snap.Files), slices.Clone(b.snap.Problems)
	seen := make(map[string]bool, len(out.Files))
	for _, f := range out.Files {
		seen[f.Path] = true
	}
	for path, f := range b.previous {
		if !seen[path] {
			out.Files = append(out.Files, f)
		}
	}
	return out
}

// Scan reads a folder into pieces. Files that did not change since the previous
// scan are not read again.
func Scan(ctx context.Context, folder string, previous []File, to Pieces) (Snapshot, error) {
	folder, err := resolve(folder)
	if err != nil {
		return Snapshot{}, err
	}
	b := &run{ctx: ctx, to: to, folder: folder, previous: map[string]File{}, snap: Snapshot{Source: folder, Files: []File{}}}
	for _, f := range previous {
		b.previous[f.Path] = f
	}
	err = filepath.WalkDir(folder, func(path string, d fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		err = b.visit(path, d, err)
		if w, ok := to.(Watcher); ok && err == nil {
			err = w.Scanned(len(b.snap.Files), b.soFar)
		}
		return err
	})
	return b.snap, err
}

// Save adds a finished snapshot to the store.
func (s *Store) Save(snap Snapshot) (Snapshot, error) {
	snap.Time = time.Now().UTC()
	snap.ID = snap.Time.Format(snapshotTime) + "-" + randomSuffix()
	data, err := json.Marshal(snap)
	if err == nil {
		data, err = squeeze(data)
	}
	if err != nil {
		return Snapshot{}, err
	}
	return snap, s.writeSealed(snapshotsDir+"/"+snap.ID, data)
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

// Latest returns the files in the newest readable snapshot of a folder on a
// device, leaving out any whose content is missing.
func (s *Store) Latest(device, folder string) ([]File, error) {
	ids, err := s.snapshotIDs()
	if err != nil {
		return nil, err
	}
	for _, id := range slices.Backward(ids) {
		if h, err := s.Head(id); err != nil || h.Source != folder || h.Device != device || h.Import != "" {
			continue
		}
		snap, err := s.Snapshot(id)
		if err != nil {
			continue
		}
		return slices.DeleteFunc(snap.Files, func(f File) bool { return !s.complete(f) }), nil
	}
	return nil, nil
}

func (s *Store) complete(f File) bool {
	return !slices.ContainsFunc(f.Pieces, func(id PieceID) bool { return !s.Has(id) })
}

type run struct {
	ctx      context.Context
	to       Pieces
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
	rel = readable(filepath.ToSlash(rel))
	if walkErr != nil {
		b.problem(rel, walkErr)
		for old, f := range b.previous {
			if old == rel || strings.HasPrefix(old, rel+"/") {
				b.snap.Files = append(b.snap.Files, f)
			}
		}
		if d.IsDir() {
			return filepath.SkipDir // what could still be listed is in already
		}
		return nil
	}
	if d.IsDir() && d.Name() == ".thumbnails" { // small copies that Android makes
		return filepath.SkipDir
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
	if IsStoreError(err) {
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

// readable writes what isn't text in a name as numbers, which Linux allows.
func readable(name string) string {
	if utf8.ValidString(name) {
		return name
	}
	var out strings.Builder
	for len(name) > 0 {
		r, n := utf8.DecodeRuneInString(name)
		if r == utf8.RuneError && n == 1 {
			fmt.Fprintf(&out, "%%%02X", name[0])
		} else {
			out.WriteString(name[:n])
		}
		name = name[n:]
	}
	return out.String()
}

// unfinished spots downloads still in progress.
func unfinished(name string) bool {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".part", ".crdownload", ".tmp":
		return true
	}
	// Android's trash, and files that an app there is still writing.
	return strings.HasPrefix(name, ".trashed-") || strings.HasPrefix(name, ".pending-")
}

// storeError means the store itself failed, such as a full drive. That stops
// the backup, unlike a problem with a single file.
type storeError struct{ err error }

func (e *storeError) Error() string { return "write to backup store: " + e.err.Error() }
func (e *storeError) Unwrap() error { return e.err }

func (b *run) file(path, rel string, old File, known bool) (File, error) {
	in, err := store.Peek(path)
	if err != nil {
		return File{}, err
	}
	defer in.Close()
	before, err := in.Stat()
	if err != nil {
		return File{}, err
	}
	f := File{Path: rel, Size: before.Size(), Modified: before.ModTime().UTC()}
	if known && old.Size == f.Size && old.Modified.Equal(f.Modified) &&
		!slices.ContainsFunc(old.Pieces, func(id PieceID) bool { return !b.to.Has(id) }) {
		return old, nil
	}
	if _, err := Fill(b.ctx, &f, in, b.to); err != nil {
		return File{}, err
	}
	after, err := in.Stat()
	if err != nil {
		return File{}, err
	}
	if after.Size() != f.Size || !after.ModTime().Equal(before.ModTime()) {
		return File{}, errChanged
	}
	return f, nil
}

var errChanged = errors.New("changed while it was being read")

// Fill stores a file's content and notes when a photo or video was made. It
// reports whether any of the content was new.
func Fill(ctx context.Context, f *File, in io.Reader, to Pieces) (fresh bool, err error) {
	f.Pieces = []PieceID{}
	buf := make([]byte, pieceSize)
	if f.Size >= 0 {
		buf = buf[:min(pieceSize, f.Size+1)]
	}
	var total int64
	for {
		n, err := io.ReadFull(in, buf)
		if n > 0 {
			id, new, putErr := to.Put(ctx, buf[:n])
			if putErr != nil {
				return false, &storeError{putErr}
			}
			if f.Taken.IsZero() {
				f.Taken = media.Taken(f.Path, buf[:n])
			}
			f.Pieces = append(f.Pieces, id)
			total += int64(n)
			fresh = fresh || new
		}
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			break
		}
		if err != nil {
			return false, err
		}
	}
	if f.Size < 0 { // not known beforehand
		f.Size = total
	}
	if total != f.Size {
		return false, errChanged
	}
	return fresh, nil
}

// IsStoreError reports whether the store failed, rather than one file.
func IsStoreError(err error) bool {
	var s *storeError
	return errors.As(err, &s)
}

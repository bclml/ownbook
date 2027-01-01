package backup

import (
	"context"
	"io/fs"
	"path/filepath"
	"sync"
	"time"
)

// Progress is how far a backup is.
type Progress struct {
	Files int   `json:"files"` // looked at so far
	Of    int   `json:"of"`    // in all folders; 0 while they are being counted
	Bytes int64 `json:"bytes"` // of new and changed files, backed up so far
	Total int64 `json:"total"`
	Left  int   `json:"left"`  // seconds, about; 0 if it isn't known yet
	Saved int   `json:"saved"` // files that show in the library already
}

// Meter measures a backup while it runs. Files that didn't change take no time,
// so only the others count for the time that is left.
type Meter struct {
	mu    sync.Mutex
	now   Progress
	marks []mark // of the last minute or so, oldest first
}

type mark struct {
	at    time.Time
	bytes int64
}

const (
	markApart = 5 * time.Second
	maxMarks  = 13
)

// Progress says how far it is. A nil meter measures nothing.
func (m *Meter) Progress() Progress {
	if m == nil {
		return Progress{}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	p := m.now
	if len(m.marks) == 0 || p.Total <= p.Bytes {
		return p
	}
	// The speed of the last minute, because Wi-Fi gets faster and slower.
	first := m.marks[0]
	if took, did := time.Since(first.at), p.Bytes-first.bytes; took >= markApart && did > 0 {
		p.Left = max(1, int(took.Seconds()*float64(p.Total-p.Bytes)/float64(did)))
	}
	return p
}

// Expect counts what a folder will take, before its backup starts.
func (m *Meter) Expect(ctx context.Context, folder string, previous []File) {
	files, bytes := measure(ctx, folder, previous)
	m.mu.Lock()
	defer m.mu.Unlock()
	m.now.Of += files
	m.now.Total += bytes
}

// Scanned is told how many files are done in all.
func (m *Meter) Scanned(files int) { m.mu.Lock(); m.now.Files = files; m.mu.Unlock() }

// Saved is told how many files show in the library.
func (m *Meter) Saved(files int) { m.mu.Lock(); m.now.Saved = files; m.mu.Unlock() }

func (m *Meter) add(n int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if at := time.Now(); len(m.marks) == 0 || at.Sub(m.marks[len(m.marks)-1].at) >= markApart {
		if m.marks = append(m.marks, mark{at, m.now.Bytes}); len(m.marks) > maxMarks {
			m.marks = m.marks[1:]
		}
	}
	m.now.Bytes += int64(n)
	m.now.Total = max(m.now.Total, m.now.Bytes) // files can grow meanwhile
}

// Measured is Pieces that are also counted.
type Measured struct {
	Pieces
	Meter  *Meter
	Before int // files in earlier folders
}

// Put keeps a piece and counts it.
func (c Measured) Put(ctx context.Context, data []byte) (PieceID, bool, error) {
	id, fresh, err := c.Pieces.Put(ctx, data)
	if err == nil {
		c.Meter.add(len(data))
	}
	return id, fresh, err
}

// Scanned counts a file.
func (c Measured) Scanned(files int, _ func() Snapshot) error {
	c.Meter.Scanned(c.Before + files)
	return nil
}

// measure counts a folder's files, and the bytes of those that are new or
// changed. It is only for showing, so what can't be read is left out.
func measure(ctx context.Context, folder string, previous []File) (files int, bytes int64) {
	folder, err := resolve(folder)
	if err != nil {
		return 0, 0
	}
	before := make(map[string]File, len(previous))
	for _, f := range previous {
		before[f.Path] = f
	}
	_ = filepath.WalkDir(folder, func(path string, d fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			if d != nil && d.IsDir() && path != folder {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() && d.Name() == ".thumbnails" {
			return filepath.SkipDir
		}
		if !d.Type().IsRegular() || unfinished(d.Name()) {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		files++
		rel, _ := filepath.Rel(folder, path)
		old, known := before[readable(filepath.ToSlash(rel))]
		if !known || old.Size != info.Size() || !old.Modified.Equal(info.ModTime().UTC()) {
			bytes += info.Size()
		}
		return nil
	})
	return files, bytes
}

// Expect counts what a backup of these folders into this store will take.
func (s *Store) Expect(ctx context.Context, m *Meter, folders []string) {
	for _, folder := range folders {
		if real, err := resolve(folder); err == nil {
			if previous, err := s.Latest("", real); err == nil {
				m.Expect(ctx, folder, previous)
			}
		}
	}
}

// Planned says what a job takes that isn't a backup of folders.
func (m *Meter) Planned(files int, bytes int64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.now.Of, m.now.Total = files, bytes
}

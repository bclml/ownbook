package backup

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/bclml/yourbook/src/store"
)

// A backup of a big folder that runs for years has thousands of snapshots, each
// with a list of every file. Nothing here may hold all of those lists at once.
// What only needs to know which snapshots there are uses heads.

// Head is a snapshot without its list of files.
type Head struct {
	ID       string    `json:"-"`
	Source   string    `json:"source"`
	Device   string    `json:"device,omitempty"`
	Computer string    `json:"computer,omitempty"`
	Import   string    `json:"import,omitempty"`
	Time     time.Time `json:"time"`
	Files    int       `json:"files"` // how many
}

const headsDir = "heads/"

func headOf(s Snapshot) Head {
	return Head{s.ID, s.Source, s.Device, s.Computer, s.Import, s.Time, len(s.Files)}
}

// Head describes one snapshot. The first time it has to read all of it.
func (s *Store) Head(id string) (Head, error) {
	data, err := s.Cached(headsDir+id, func() ([]byte, error) {
		snap, err := s.Snapshot(id)
		if err != nil {
			return nil, err
		}
		return json.Marshal(headOf(snap))
	})
	if data == nil { // otherwise it only couldn't be noted for the next time
		return Head{}, err
	}
	h := Head{}
	err = json.Unmarshal(data, &h)
	h.ID = id
	return h, err
}

// Heads describes everything in the store, oldest first. Damaged snapshots are
// reported as problems and do not hide the good ones.
func (s *Store) Heads() ([]Head, []Problem, error) {
	ids, err := s.snapshotIDs()
	if err != nil {
		return nil, nil, err
	}
	out := []Head{}
	var problems []Problem
	for _, id := range ids {
		h, err := s.Head(id)
		if err != nil {
			problems = append(problems, Problem{snapshotsDir + "/" + id, err.Error()})
			continue
		}
		out = append(out, h)
	}
	return out, problems, nil
}

// each reads the snapshots one after the other, oldest first.
func (s *Store) each(ctx context.Context, do func(Snapshot) error) ([]Problem, error) {
	ids, err := s.snapshotIDs()
	if err != nil {
		return nil, err
	}
	var problems []Problem
	for _, id := range ids {
		if err := ctx.Err(); err != nil {
			return problems, err
		}
		snap, err := s.Snapshot(id)
		if err != nil {
			problems = append(problems, Problem{snapshotsDir + "/" + id, err.Error()})
			continue
		}
		if err := do(snap); err != nil {
			return problems, err
		}
	}
	return problems, nil
}

// again is how long a folder that doesn't change needs no new snapshot.
const again = 24 * time.Hour

// saveChanged saves a snapshot, unless the newest one of the same folder is
// from today and says the same.
func (s *Store) saveChanged(snap Snapshot) (Snapshot, error) {
	ids, err := s.snapshotIDs()
	if err != nil {
		return Snapshot{}, err
	}
	for _, id := range slices.Backward(ids) {
		h, err := s.Head(id)
		if err != nil || h.Source != snap.Source || h.Device != snap.Device || h.Import != snap.Import {
			continue
		}
		if age := time.Since(h.Time); age < 0 || age > again || h.Files != len(snap.Files) {
			break
		}
		old, err := s.Snapshot(id)
		if err != nil {
			break
		}
		a, err := json.Marshal([]any{old.Files, old.Problems})
		if err != nil {
			return Snapshot{}, err
		}
		b, err := json.Marshal([]any{snap.Files, snap.Problems})
		if err != nil {
			return Snapshot{}, err
		}
		if !bytes.Equal(a, b) {
			break
		}
		return old, nil
	}
	return s.Save(snap)
}

// squeeze makes a list of files several times smaller.
func squeeze(data []byte) ([]byte, error) {
	var b bytes.Buffer
	z, err := gzip.NewWriterLevel(&b, gzip.BestSpeed)
	if err != nil {
		return nil, err
	}
	_, err = z.Write(data)
	err = errors.Join(err, z.Close())
	return b.Bytes(), err
}

// stretch undoes squeeze. Lists from before it existed are as they were.
func stretch(data []byte) ([]byte, error) {
	if !bytes.HasPrefix(data, []byte{0x1f, 0x8b}) {
		return data, nil
	}
	z, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	return io.ReadAll(z)
}

// CheckAside is Check, and moves damaged pieces out of the way. The next backup
// then reads that content again from the computer it came from, which mends a
// backup that has no second copy. The damaged ones are kept beside it.
func (s *Store) CheckAside(ctx context.Context) ([]Problem, error) {
	bad, problems, err := s.inspect(ctx)
	if err != nil {
		return problems, err
	}
	for _, id := range bad {
		if _, err := s.Get(id); !errors.Is(err, errDamaged) {
			continue // missing, or the drive could not read it just now
		}
		name, err := pieceName(id)
		if err != nil {
			return problems, err
		}
		at := filepath.Join(s.dir, filepath.FromSlash(name))
		if err := store.Again(func() error { return os.Rename(at, at+".damaged") }); err != nil {
			return problems, err
		}
	}
	return problems, nil
}

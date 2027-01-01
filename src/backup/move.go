package backup

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
)

// CopyAll brings another store up to date like CopyTo, and also takes pieces
// that belong to a backup that isn't finished yet. The meter can be nil.
func (s *Store) CopyAll(ctx context.Context, to *Store, meter *Meter) ([]Problem, error) {
	err := s.pieces(func(id PieceID, _ int64) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if to.Has(id) {
			return nil
		}
		data, err := s.Get(id)
		if err != nil {
			return nil // CopyTo reports it, if any file needs it
		}
		if err := to.writePiece(id, data); err != nil {
			return err
		}
		if meter != nil {
			meter.add(len(data))
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return s.CopyTo(ctx, to)
}

// Missing says how much of this store another one doesn't have yet.
func (s *Store) Missing(to *Store) (pieces int, bytes int64, err error) {
	err = s.pieces(func(id PieceID, size int64) error {
		if !to.Has(id) {
			pieces++
			bytes += size
		}
		return nil
	})
	return pieces, bytes, err
}

func (s *Store) pieces(do func(PieceID, int64) error) error {
	return filepath.WalkDir(filepath.Join(s.dir, piecesDir), func(_ string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		id := PieceID(d.Name())
		if _, err := pieceName(id); err != nil {
			return nil // half written
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		return do(id, info.Size())
	})
}

// Discard removes a store after everything was copied elsewhere. Only what
// YourBook put there goes; the folder itself goes if nothing else is in it.
func Discard(dir string) error {
	// Without its marker it can't be taken for a whole backup, even if this
	// stops half way.
	for _, name := range []string{markerName, snapshotsDir, piecesDir, cacheDir, sectionName, recoveryName} {
		if err := os.RemoveAll(filepath.Join(dir, name)); err != nil {
			return err
		}
	}
	_ = os.Remove(dir) // refuses if it isn't empty
	return nil
}

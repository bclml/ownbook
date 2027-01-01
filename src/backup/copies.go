package backup

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
)

// Check reads and verifies every snapshot and every piece they need.
func (s *Store) Check(ctx context.Context) ([]Problem, error) {
	_, problems, err := s.inspect(ctx)
	return problems, err
}

// inspect returns the pieces that are missing or damaged.
func (s *Store) inspect(ctx context.Context) ([]PieceID, []Problem, error) {
	var bad []PieceID
	var found []Problem
	problems, err := s.eachPiece(ctx, nil, func(id PieceID, f File) error {
		if _, err := s.Get(id); err != nil {
			bad = append(bad, id)
			found = append(found, Problem{f.Path, err.Error()})
		}
		return nil
	})
	return bad, append(problems, found...), err
}

// eachPiece calls do once for every piece, and also, if it isn't nil, for every
// snapshot that can be read.
func (s *Store) eachPiece(ctx context.Context, also func(Snapshot), do func(PieceID, File) error) ([]Problem, error) {
	seen := map[PieceID]bool{}
	return s.each(ctx, func(snap Snapshot) error {
		if also != nil {
			also(snap)
		}
		for _, f := range snap.Files {
			for _, id := range f.Pieces {
				if seen[id] {
					continue
				}
				seen[id] = true
				if err := ctx.Err(); err != nil {
					return err
				}
				if err := do(id, f); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

// CopyTo brings another store up to date with this one. Everything is verified
// as it is read, so damage here is reported and never spreads to the copy.
func (s *Store) CopyTo(ctx context.Context, to *Store) ([]Problem, error) {
	var found []Problem
	var snaps []string
	problems, err := s.eachPiece(ctx, func(snap Snapshot) { snaps = append(snaps, snap.ID) }, func(id PieceID, f File) error {
		if to.Has(id) {
			return nil
		}
		data, err := s.Get(id)
		if err != nil {
			found = append(found, Problem{f.Path, err.Error()})
			return nil
		}
		return to.writePiece(id, data)
	})
	problems = append(problems, found...)
	if err != nil {
		return problems, err
	}
	for _, id := range snaps {
		if err := to.adopt(s, id); err != nil {
			return problems, err
		}
	}
	sealed, err := LoadRecovery(s.dir)
	if errors.Is(err, fs.ErrNotExist) {
		return problems, nil
	}
	if err != nil {
		return problems, err
	}
	if have, err := LoadRecovery(to.dir); err == nil && bytes.Equal(have, sealed) {
		return problems, nil
	}
	return problems, to.SaveRecovery(sealed)
}

// adopt takes a snapshot listing from another store unless a good one is here.
func (s *Store) adopt(from *Store, id string) error {
	name := snapshotsDir + "/" + id
	if _, err := s.readSealed(name); err == nil {
		return nil
	}
	data, err := from.readSealed(name)
	if err != nil {
		return err
	}
	return s.writeSealed(name, data)
}

// Repair replaces missing or damaged parts of this store with good ones from
// another copy, and returns the problems that remain.
func (s *Store) Repair(ctx context.Context, from *Store) ([]Problem, error) {
	if _, err := from.each(ctx, func(snap Snapshot) error { return s.adopt(from, snap.ID) }); err != nil {
		return nil, err
	}
	bad, _, err := s.inspect(ctx)
	if err != nil {
		return nil, err
	}
	for _, id := range bad {
		data, err := from.Get(id)
		if err != nil {
			continue // still listed by the final check
		}
		if err := s.writePiece(id, data); err != nil {
			return nil, err
		}
	}
	return s.Check(ctx)
}

// Exists reports whether a folder already holds a store.
func Exists(dir string) bool {
	_, err := os.Stat(filepath.Join(dir, markerName))
	return err == nil
}

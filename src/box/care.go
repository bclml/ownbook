package box

import (
	"cmp"
	"context"
	"fmt"
	"io"
	"math/rand/v2"
	"slices"
	"time"

	"github.com/bclml/yourbook/src/backup"
)

// A backup that nobody checks can be damaged for years. So once a week the box
// reads everything back, repairs it from the second copy if it must, and
// restores one file to prove that it works.

const (
	readBackEvery = 7 * 24 * time.Hour
	checkStart    = 10 * time.Minute // after the box starts
	tooQuiet      = 7 * 24 * time.Hour
	forgotten     = 365 * 24 * time.Hour // sold or thrown away, most likely
	maxReported   = 20
)

// Care is how the backup was when it was last checked.
type Care struct {
	Checked  time.Time `json:"checked,omitzero"`
	Sample   string    `json:"sample,omitempty"` // the file that was restored
	Repaired int       `json:"repaired,omitempty"`
	Problems []string  `json:"problems,omitempty"`
}

// Quiet is a device that stopped sending backups.
type Quiet struct {
	Name string    `json:"name"`
	Last time.Time `json:"last"`
}

func (b *Box) careLoop(ctx context.Context) {
	wait := time.NewTimer(checkStart)
	defer wait.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-wait.C:
		}
		wait.Reset(time.Hour)
		b.findQuiet()
		b.mu.Lock()
		due := time.Since(b.settings.Care.Checked) >= readBackEvery && b.settings.Backup.Store != ""
		b.mu.Unlock()
		if due {
			if err := b.CheckBackup(ctx); err != nil && ctx.Err() == nil {
				b.log.Info("the backup was not checked", "error", err)
			}
		}
	}
}

// CheckBackup reads the whole backup back. It can take hours.
func (b *Box) CheckBackup(ctx context.Context) error {
	return b.exclusive(func() error {
		store, err := b.mainStore()
		if err != nil {
			return err
		}
		var care Care
		problems, err := store.CheckAside(ctx)
		if err != nil {
			return err
		}
		b.mu.Lock()
		second := b.settings.Backup.Second
		b.mu.Unlock()
		if len(problems) > 0 && second != "" {
			if good, err := b.home.Open(second); err == nil {
				left, err := store.Repair(ctx, good)
				if err != nil {
					return err
				}
				care.Repaired = max(0, len(problems)-len(left))
				problems = left
			}
		}
		for _, p := range problems[:min(len(problems), maxReported)] {
			care.Problems = append(care.Problems, p.Path+": "+p.Reason)
		}
		sample, err := trySample(ctx, store)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			care.Problems = append(care.Problems, fmt.Sprintf("a test restore of %s failed: %v", sample, err))
		} else {
			care.Sample = sample
		}
		care.Checked = time.Now().UTC()
		return b.change(func(s *settings) error { s.Care = care; return nil })
	})
}

// trySample puts one file back together as a restore would. It only counts what
// comes out, so nothing private is left unlocked on a disk.
func trySample(ctx context.Context, store *backup.Store) (string, error) {
	snaps, _, err := store.Heads()
	if err != nil {
		return "", err
	}
	snaps = slices.DeleteFunc(snaps, func(s backup.Head) bool { return s.Files == 0 })
	if len(snaps) == 0 {
		return "", nil
	}
	snap, err := store.Snapshot(snaps[rand.IntN(len(snaps))].ID)
	if err != nil {
		return "a list of files", err
	}
	f := snap.Files[rand.IntN(len(snap.Files))]
	n, err := io.Copy(io.Discard, stoppable{ctx, store.Open(f)})
	if err == nil && n != f.Size {
		err = fmt.Errorf("%d bytes came back instead of %d", n, f.Size)
	}
	return f.Path, err
}

type stoppable struct {
	ctx context.Context
	io.Reader
}

func (s stoppable) Read(p []byte) (int, error) {
	if err := s.ctx.Err(); err != nil {
		return 0, err
	}
	return s.Reader.Read(p)
}

// findQuiet notices linked computers and phones that stopped backing up.
func (b *Box) findQuiet() {
	store, err := b.mainStore()
	if err != nil {
		return
	}
	snaps, _, err := store.Heads()
	if err != nil {
		return
	}
	last := map[string]backup.Head{}
	for _, s := range snaps {
		if s.Device != "" && !s.Time.Before(last[s.Device].Time) {
			last[s.Device] = s
		}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.quiet = []Quiet{}
	for id, s := range last {
		if age := time.Since(s.Time); b.settings.Passes[id] != "" && age > tooQuiet && age < forgotten {
			b.quiet = append(b.quiet, Quiet{cmp.Or(s.Computer, "A linked device"), s.Time})
		}
	}
	slices.SortFunc(b.quiet, func(x, y Quiet) int { return cmp.Compare(x.Name, y.Name) })
}

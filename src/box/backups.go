package box

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/bclml/yourbook/src/backup"
	"github.com/bclml/yourbook/src/home"
	"github.com/bclml/yourbook/src/library"
)

const (
	maxHours    = 24 * 7
	maxProblems = 100
)

// Status is everything the owner's page shows about the box itself.
type Status struct {
	Name          string          `json:"name"`
	Plan          BackupPlan      `json:"plan"`
	Last          BackupResult    `json:"last"`
	Busy          bool            `json:"busy"`
	Done          backup.Progress `json:"done"` // of the backup that runs now
	Moving        *Move           `json:"moving,omitempty"`
	Arrived       int             `json:"arrived"` // backups from linked devices since the last start
	Helper        bool            `json:"helper"`
	HelperPending bool            `json:"helperPending"` // takes effect after a restart
	Endpoints     []string        `json:"endpoints"`
	Servers       []ServerStatus  `json:"servers"`
	Router        RouterStatus    `json:"router"`
	Care          Care            `json:"care"`
	HomeOnly      bool            `json:"homeOnly"`
	Quiet         []Quiet         `json:"quiet"`
	Keep          KeepStatus      `json:"keep"`
	Team          []Mate          `json:"team"`               // computers that help, see team.go
	CopyAt        *copyAt         `json:"copyAt,omitempty"`   // the one with the second copy
	Imported      *ImportResult   `json:"imported,omitempty"` // since the last start
}

// Status describes the box now.
func (b *Box) Status() Status {
	kept, team := b.keepStatus(), b.Team()
	for i := range team {
		team[i].Can.Free = 0 // it changes all the time, and the page would be drawn again
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	plan, last := b.settings.Backup, b.settings.Last
	router := b.router
	router.On = b.settings.Router
	plan.Folders, last.Problems = slices.Clone(plan.Folders), slices.Clone(last.Problems)
	var moving *Move
	if b.settings.Moving != "" {
		moving = &Move{b.settings.Moving, b.moveProblem}
	}
	var copied *copyAt
	if at := b.settings.CopyAt; !at.Last.IsZero() && plan.Second == "" {
		copied = &at
	}
	return Status{
		Team: team, CopyAt: copied,
		Name: b.owner.Name(), Moving: moving, Plan: plan, Last: last, Busy: b.busy, Arrived: b.arrived, Done: b.meter.Progress(),
		Helper: b.settings.Helper, HelperPending: b.settings.Helper != b.runningHelper,
		Endpoints: slices.Clone(b.endpoints), Imported: b.imported, Servers: b.serverStatus(), Router: router, HomeOnly: b.settings.HomeOnly, Care: b.settings.Care, Quiet: slices.Clone(b.quiet), Keep: kept,
	}
}

// SetHelper offers this box to help friends connect to each other.
func (b *Box) SetHelper(on bool) error {
	return b.change(func(s *settings) error { s.Helper = on; return nil })
}

// CheckFolders checks what to back up and how often.
func CheckFolders(folders []string, hours int) ([]string, error) {
	if hours < 0 || hours > maxHours {
		return nil, fmt.Errorf("the schedule must be 0 to %d hours", maxHours)
	}
	clean := []string{}
	for _, folder := range folders {
		if !filepath.IsAbs(folder) {
			return nil, fmt.Errorf("%q must be a full path", folder)
		}
		if info, err := os.Stat(folder); err != nil || !info.IsDir() {
			return nil, fmt.Errorf("%q is not a folder on this computer", folder)
		}
		if folder = filepath.Clean(folder); !slices.Contains(clean, folder) {
			clean = append(clean, folder)
		}
	}
	return clean, nil
}

// SetPlan checks and saves what to back up. Without a store, it stays where it
// is; see MoveBackup to change that.
func (b *Box) SetPlan(p BackupPlan) error {
	folders, err := CheckFolders(p.Folders, p.Hours)
	if err != nil {
		return err
	}
	p.Folders = folders
	keep := p.Store == ""
	if keep {
		p.Store = b.Status().Plan.Store
	}
	if !filepath.IsAbs(p.Store) {
		return errors.New("the backup drive folder must be a full path")
	}
	if _, err := b.home.OpenOrCreate(p.Store); err != nil {
		return err
	}
	if p.Second != "" {
		if !filepath.IsAbs(p.Second) {
			return errors.New("the second copy folder must be a full path")
		}
		if filepath.Clean(p.Second) == filepath.Clean(p.Store) {
			return errors.New("the second copy must be somewhere else")
		}
		if _, err := b.home.OpenOrCreate(p.Second); err != nil {
			return err
		}
	}
	return b.change(func(s *settings) error {
		if s.Backup.Second != p.Second {
			s.Last.SecondCopy = time.Time{}
		}
		if keep {
			p.Store = s.Backup.Store // it may have moved just now
		}
		s.Backup = p
		return nil
	})
}

// BackupFeature is what whoever runs the box can switch off for a person.
const BackupFeature = "backup"

func (b *Box) backupLoop(ctx context.Context) {
	tick := time.NewTicker(time.Minute)
	defer tick.Stop()
	for {
		b.moveIfAsked(ctx)
		b.mu.Lock()
		plan, started := b.settings.Backup, b.settings.Last.Started
		b.mu.Unlock()
		if plan.Hours > 0 && plan.Store != "" && time.Since(started) >= time.Duration(plan.Hours)*time.Hour {
			if err := b.BackUp(ctx); err != nil && ctx.Err() == nil {
				b.log.Warn("backup", "error", err)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-b.moveNow:
		case <-tick.C:
		}
	}
}

// exclusive runs one backup or restore at a time.
func (b *Box) exclusive(do func() error) error {
	if !b.backupLock.TryLock() {
		return errors.New("a backup or restore is already running")
	}
	defer b.backupLock.Unlock()
	set := func(busy bool) { b.mu.Lock(); b.busy, b.meter = busy, nil; b.mu.Unlock() }
	set(true)
	defer set(false)
	return do()
}

// BackUp backs up friends and messages and every chosen folder, then updates the second copy. Anything
// that goes wrong is recorded for the owner to see. Once names more folders,
// for this time only.
func (b *Box) BackUp(ctx context.Context, once ...string) error {
	return b.exclusive(func() error {
		b.mu.Lock()
		plan, result := b.settings.Backup, BackupResult{SecondCopy: b.settings.Last.SecondCopy}
		b.mu.Unlock()
		if plan.Store == "" {
			return errors.New("no backup drive chosen")
		}
		result.Started, result.Problems = time.Now().UTC(), []string{}
		note := func(format string, args ...any) {
			if len(result.Problems) < maxProblems {
				result.Problems = append(result.Problems, fmt.Sprintf(format, args...))
			}
		}
		if store, err := b.mainStore(); err != nil {
			note("Backup drive: %v", err)
		} else {
			if err := b.home.Pack(store); err != nil {
				note("Friends and messages: %v", err)
			}
			folders, meter := slices.Concat(plan.Folders, once), &backup.Meter{}
			if b.opts.May != nil && !b.opts.May(BackupFeature) {
				folders = nil // the account itself is still kept safe
			}
			b.mu.Lock()
			b.meter = meter
			b.mu.Unlock()
			store.Expect(ctx, meter, folders)
			for _, folder := range folders {
				snap, err := store.BackupInto(ctx, folder, backup.Measured{Pieces: store, Meter: meter, Before: result.Files})
				if err != nil {
					note("%s: %v", folder, err)
					continue
				}
				result.Files += len(snap.Files)
				for _, p := range snap.Problems {
					note("%s: %s", filepath.Join(folder, filepath.FromSlash(p.Path)), p.Reason)
				}
			}
			if plan.Second != "" {
				b.updateSecond(ctx, store, plan.Second, &result, note)
			}
		}
		if ctx.Err() != nil {
			return ctx.Err() // closing down: try again next time
		}
		result.Finished = time.Now().UTC()
		return b.change(func(s *settings) error { s.Last = result; return nil })
	})
}

func (b *Box) updateSecond(ctx context.Context, from *backup.Store, dir string, result *BackupResult, note func(string, ...any)) {
	to, err := b.home.Open(dir)
	if err != nil {
		note("Second copy was not updated: %v", err)
		return
	}
	if err := b.home.Pack(to); err != nil {
		note("Second copy of friends and messages: %v", err)
	}
	problems, err := from.CopyTo(ctx, to)
	if err != nil {
		note("Second copy was not finished: %v", err)
		return
	}
	for _, p := range problems {
		note("Second copy: %s: %s", p.Path, p.Reason)
	}
	if len(problems) == 0 {
		result.SecondCopy = time.Now().UTC()
	}
}

// Version is one restorable backup of a folder.
type Version struct {
	ID     string    `json:"id"`
	Source string    `json:"source"`
	From   string    `json:"from"` // a computer or a site
	Time   time.Time `json:"time"`
	Files  int       `json:"files"`
}

// Versions lists what can be restored, newest first.
func (b *Box) Versions() ([]Version, error) {
	store, err := b.mainStore()
	if err != nil {
		return nil, err
	}
	snaps, problems, err := store.Heads()
	if err != nil {
		return nil, err
	}
	out := []Version{}
	for _, s := range slices.Backward(snaps) {
		out = append(out, Version{s.ID, s.Source, cmp.Or(s.Import, s.Computer, library.HomeName), s.Time, s.Files})
	}
	if len(problems) > 0 {
		return out, fmt.Errorf("%d backup(s) could not be read; run a check", len(problems))
	}
	return out, nil
}

func (b *Box) mainStore() (*backup.Store, error) {
	b.mu.Lock()
	dir := b.settings.Backup.Store
	b.mu.Unlock()
	if dir == "" {
		return nil, errors.New("no backup drive chosen")
	}
	s, err := b.home.Open(dir)
	if err != nil {
		return nil, err
	}
	return b.watchSpace(s), nil
}

// Restore brings a version back into a folder without replacing anything.
func (b *Box) Restore(ctx context.Context, id, path, into string) (int, []string, error) {
	if !filepath.IsAbs(into) {
		return 0, nil, errors.New("choose a full path to restore into")
	}
	var count int
	notes := []string{}
	err := b.exclusive(func() error {
		store, err := b.mainStore()
		if err != nil {
			return err
		}
		snap, err := store.Snapshot(id)
		if err != nil {
			return err
		}
		n, problems, err := store.Restore(ctx, snap, path, into)
		count = n
		for _, p := range problems[:min(len(problems), maxProblems)] {
			notes = append(notes, p.Path+": "+p.Reason)
		}
		return err
	})
	return count, notes, err
}

// PackUp adds the newest state of a stopped box to its own backup, so that the
// backup folder holds the whole section. It returns that folder.
func PackUp(h home.Home) (string, error) {
	lock, err := h.Lock()
	if err != nil {
		return "", err
	}
	s, err := loadSettings(h.Path(home.SettingsFile), lock)
	if err != nil {
		return "", err
	}
	to, err := h.Open(s.Backup.Store)
	if err != nil {
		return "", fmt.Errorf("open your backup: %w", err)
	}
	if err := h.SaveLocked(to); err != nil {
		return "", err
	}
	if _, err := backup.LoadRecovery(s.Backup.Store); err != nil {
		return "", fmt.Errorf("your backup has no recovery file: %w", err)
	}
	return s.Backup.Store, h.Pack(to)
}

// Export puts a stopped box's whole section into an empty folder: every backup
// version, friends, messages and the locked identity. It then reads all of
// it back to check it.
func Export(ctx context.Context, h home.Home, dir string) error {
	if !filepath.IsAbs(dir) {
		return errors.New("choose a full path to move to")
	}
	lock, err := h.Lock()
	if err != nil {
		return err
	}
	s, err := loadSettings(h.Path(home.SettingsFile), lock)
	if err != nil {
		return err
	}
	from, err := h.Open(s.Backup.Store)
	if err != nil {
		return fmt.Errorf("open your backup: %w", err)
	}
	if _, err := backup.LoadRecovery(s.Backup.Store); err != nil {
		return fmt.Errorf("your backup has no recovery file: %w", err)
	}
	if err := h.SaveLocked(from); err != nil {
		return err
	}
	to, err := h.OpenOrCreate(dir) // an unfinished copy can be continued
	if err != nil {
		return err
	}
	if filepath.Clean(to.Dir()) == filepath.Clean(from.Dir()) {
		return errors.New("choose a different folder from your backup")
	}
	if err := h.Pack(to); err != nil {
		return err
	}
	problems, err := from.CopyTo(ctx, to)
	if err == nil && len(problems) == 0 {
		problems, err = to.Check(ctx)
	}
	if err != nil {
		return err
	}
	if len(problems) > 0 {
		return fmt.Errorf("%d problem(s), starting with %s: %s", len(problems), problems[0].Path, problems[0].Reason)
	}
	_, err = to.LoadSection()
	return err
}

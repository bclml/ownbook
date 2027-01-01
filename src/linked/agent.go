// Package linked backs up the files of a computer that uses the house's box.
// The box encrypts and keeps them in the person's own section.
package linked

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/bclml/yourbook/src/archive"
	"github.com/bclml/yourbook/src/backup"
	"github.com/bclml/yourbook/src/box"
	"github.com/bclml/yourbook/src/homelink"
	"github.com/bclml/yourbook/src/store"
)

const (
	plansFile   = "backup-to-box.json"
	PassHeader  = "Ownbook-Pass" // "person:pass"
	maxProblems = 100
	retry       = 5 * time.Minute
)

// Plan is what one person backs up from this computer.
type Plan struct {
	Folders []string         `json:"folders"`
	Hours   int              `json:"hours"`
	Last    box.BackupResult `json:"last"`
	Pass    string           `json:"pass,omitempty"`
	Helping bool             `json:"helping,omitempty"` // the box, see helping.go
	Copy    string           `json:"copy,omitempty"`    // folder with a copy of the whole backup
	// Leaving lists files, by folder, that may be removed here, see free.go.
	Leaving map[string][]string `json:"leaving,omitempty"`
}

// Status is a plan as shown on the page.
type Status struct {
	Plan     box.BackupPlan    `json:"plan"`
	Last     box.BackupResult  `json:"last"`
	Busy     bool              `json:"busy"`
	Done     backup.Progress   `json:"done"`              // of the backup that runs now
	Waiting  string            `json:"waiting,omitempty"` // why the last try did not start
	Imported *box.ImportResult `json:"imported,omitempty"`
}

// Agent runs the backups of everyone who uses this computer.
type Agent struct {
	dir    string
	remote *homelink.Remote
	stop   context.CancelFunc
	ctx    context.Context
	tasks  sync.WaitGroup
	one    sync.Mutex // one backup or import at a time
	able   Able

	mu       sync.Mutex
	plans    map[string]*Plan // by person
	busy     map[string]bool
	done     map[string]*backup.Meter
	tried    map[string]time.Time
	waiting  map[string]string
	imported map[string]*box.ImportResult
	freeing  map[string]*Freeing
}

// Start loads the plans and begins backing up when they are due.
func Start(dir string, remote *homelink.Remote, able Able) (*Agent, error) {
	a := &Agent{
		able: able,
		dir:  dir, remote: remote, plans: map[string]*Plan{}, busy: map[string]bool{}, done: map[string]*backup.Meter{}, tried: map[string]time.Time{},
		waiting: map[string]string{}, imported: map[string]*box.ImportResult{}, freeing: map[string]*Freeing{},
	}
	data, err := os.ReadFile(filepath.Join(dir, plansFile))
	if err == nil {
		err = json.Unmarshal(data, &a.plans)
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("read this computer's backup plan: %w", err)
	}
	a.ctx, a.stop = context.WithCancel(context.Background())
	a.tasks.Go(a.loop)
	a.tasks.Go(func() { a.each(a.listen) })
	a.tasks.Go(func() { a.each(a.work) })
	a.tasks.Go(func() { a.each(a.keep) })
	return a, nil
}

// Close stops and waits. An unfinished backup continues the next time.
func (a *Agent) Close() {
	a.stop()
	a.tasks.Wait()
}

// Forget removes the plans, when this computer stops using the box.
func (a *Agent) Forget() error {
	a.Close()
	err := os.Remove(filepath.Join(a.dir, plansFile))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

func (a *Agent) loop() {
	tick := time.NewTicker(time.Minute)
	defer tick.Stop()
	for {
		for _, person := range a.due() {
			a.backUp(person)
		}
		select {
		case <-a.ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func (a *Agent) due() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := []string{}
	for person, p := range a.plans {
		if p.Hours > 0 && len(p.Folders) > 0 && time.Since(p.Last.Started) >= time.Duration(p.Hours)*time.Hour && time.Since(a.tried[person]) >= retry {
			out = append(out, person)
		}
	}
	return out
}

// Status describes a person's backup from this computer.
func (a *Agent) Status(person string) Status {
	a.mu.Lock()
	defer a.mu.Unlock()
	s := Status{Plan: box.BackupPlan{Folders: []string{}}, Busy: a.busy[person], Done: a.done[person].Progress(), Waiting: a.waiting[person], Imported: a.imported[person]}
	if p := a.plans[person]; p != nil {
		s.Plan.Folders, s.Plan.Hours, s.Last = append(s.Plan.Folders, p.Folders...), p.Hours, p.Last
		s.Last.Problems = slices.Clone(p.Last.Problems)
	}
	return s
}

func (a *Agent) change(person string, edit func(*Plan)) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	next := Plan{}
	if old := a.plans[person]; old != nil {
		next = *old
	}
	edit(&next)
	all := map[string]*Plan{}
	for id, p := range a.plans {
		all[id] = p
	}
	all[person] = &next
	data, err := json.Marshal(all)
	if err != nil {
		return err
	}
	if err := store.Replace(filepath.Join(a.dir, plansFile), data); err != nil {
		return err
	}
	a.plans = all
	return nil
}

// SetPlan saves what to back up. Session is the person's sign-in.
func (a *Agent) SetPlan(ctx context.Context, person string, session http.Header, in box.BackupPlan) error {
	folders, err := box.CheckFolders(in.Folders, in.Hours)
	if err != nil {
		return err
	}
	if err := a.ready(ctx, person, session); err != nil {
		return err
	}
	return a.change(person, func(p *Plan) { p.Folders, p.Hours = folders, in.Hours })
}

// ready makes sure this computer has a pass to add to the person's backups.
func (a *Agent) ready(ctx context.Context, person string, session http.Header) error {
	a.mu.Lock()
	p := a.plans[person]
	a.mu.Unlock()
	if p != nil && p.Pass != "" {
		// It may have been replaced, such as after moving to another box.
		if a.remote.Call(ctx, "upload/ready", a.pass(person), nil, nil) == nil {
			return nil
		}
	}
	var made struct{ Pass string }
	if err := a.remote.Call(ctx, "computer-pass", session, struct{}{}, &made); err != nil {
		return err
	}
	return a.change(person, func(p *Plan) { p.Pass = made.Pass })
}

func (a *Agent) pass(person string) http.Header {
	a.mu.Lock()
	defer a.mu.Unlock()
	h := http.Header{}
	if p := a.plans[person]; p != nil {
		h.Set(PassHeader, person+":"+p.Pass)
	}
	return h
}

var errBusy = errors.New("a backup or import is already running")

// begin runs something in the background for a person, one at a time.
func (a *Agent) begin(person string, do func()) error {
	if !a.one.TryLock() {
		return errBusy
	}
	a.mark(person, true)
	a.tasks.Go(func() {
		defer a.one.Unlock()
		defer a.mark(person, false)
		do()
	})
	return nil
}

func (a *Agent) mark(person string, busy bool) {
	a.mu.Lock()
	a.busy[person] = busy
	delete(a.done, person)
	a.mu.Unlock()
}

// BackUp starts a backup now.
func (a *Agent) BackUp(person string) error {
	if len(a.Status(person).Plan.Folders) == 0 {
		return errors.New("choose at least one folder first")
	}
	return a.begin(person, func() { a.run(person) })
}

func (a *Agent) backUp(person string) {
	if !a.one.TryLock() {
		return
	}
	defer a.one.Unlock()
	a.mark(person, true)
	defer a.mark(person, false)
	a.run(person)
}

func (a *Agent) run(person string) {
	folders := a.Status(person).Plan.Folders
	err := a.remote.Call(a.ctx, "upload/ready", a.pass(person), nil, nil)
	a.mu.Lock()
	a.tried[person], a.waiting[person] = time.Now(), ""
	if err != nil {
		a.waiting[person] = err.Error()
	}
	a.mu.Unlock()
	if err != nil {
		return // the last result still stands
	}
	result := box.BackupResult{Started: time.Now().UTC(), Problems: []string{}}
	note := func(format string, args ...any) {
		if len(result.Problems) < maxProblems {
			result.Problems = append(result.Problems, fmt.Sprintf(format, args...))
		}
	}
	before, meter := 0, &backup.Meter{}
	a.mu.Lock()
	a.done[person] = meter
	a.mu.Unlock()
	defer a.tell(person, meter)()
	for _, folder := range folders {
		if _, previous, err := a.previous(person, folder); err == nil {
			meter.Expect(a.ctx, folder, previous)
		}
	}
	for _, folder := range folders {
		snap, err := a.folder(person, folder, before, meter)
		if a.ctx.Err() != nil {
			return
		}
		if err != nil {
			note("%s: %v", folder, err)
			continue
		}
		result.Files += len(snap.Files)
		before = result.Files
		for _, p := range snap.Problems {
			note("%s: %s", filepath.Join(folder, filepath.FromSlash(p.Path)), p.Reason)
		}
	}
	result.Finished = time.Now().UTC()
	if err := a.change(person, func(p *Plan) { p.Last = result }); err != nil {
		a.mu.Lock()
		a.waiting[person] = err.Error()
		a.mu.Unlock()
	}
}

// tell lets the box show how far this backup is, until the returned function
// is called. An older box doesn't know this, which is fine.
func (a *Agent) tell(person string, meter *backup.Meter) (end func()) {
	pass := a.pass(person)
	say := func(over bool) {
		ctx, cancel := context.WithTimeout(a.ctx, 10*time.Second)
		defer cancel()
		_ = a.remote.Call(ctx, "upload/progress", pass, map[string]any{"done": meter.Progress(), "over": over}, nil)
	}
	stop, stopped := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(stopped)
		for {
			say(false)
			select {
			case <-stop:
				return
			case <-time.After(3 * time.Second):
			}
		}
	}()
	return func() {
		close(stop)
		<-stopped
		say(true)
	}
}

// previous asks the box for a folder's last backup.
func (a *Agent) previous(person, folder string) (real string, files []backup.File, err error) {
	if real, err = filepath.EvalSymlinks(folder); err != nil { // as a scan names it
		return "", nil, err
	}
	err = a.remote.Call(a.ctx, "upload/latest", a.pass(person), map[string]string{"source": real}, &files)
	return real, files, err
}

func (a *Agent) folder(person, folder string, before int, meter *backup.Meter) (backup.Snapshot, error) {
	pass := a.pass(person)
	real, previous, err := a.previous(person, folder)
	if err != nil {
		return backup.Snapshot{}, err
	}
	snap, err := backup.Scan(a.ctx, folder, previous, &counted{backup.Measured{Pieces: a.pieces(pass, previous), Meter: meter, Before: before}, a, pass, time.Now().Add(firstLook), firstLook, 0})
	if err != nil {
		return backup.Snapshot{}, err
	}
	a.mu.Lock()
	var leaving []string
	if p := a.plans[person]; p != nil {
		leaving = p.Leaving[real]
	}
	a.mu.Unlock()
	carry(&snap, previous, leaving)
	if err := a.remote.Call(a.ctx, "upload/finish", pass, snap, nil); err != nil {
		return snap, err
	}
	if len(leaving) == 0 {
		return snap, nil
	}
	// The backup itself remembers what is gone. Keep those still here.
	gone := map[string]bool{}
	for _, f := range snap.Files {
		gone[f.Path] = f.Freed
	}
	return snap, a.change(person, func(p *Plan) {
		next := map[string][]string{}
		for k, v := range p.Leaving {
			next[k] = v
		}
		next[real] = slices.DeleteFunc(slices.Clone(next[real]), func(name string) bool { return gone[name] })
		if len(next[real]) == 0 {
			delete(next, real)
		}
		p.Leaving = next
	})
}

// Import reads an archive on this computer into the person's library.
func (a *Agent) Import(ctx context.Context, person string, session http.Header, paths []string) error {
	if len(paths) == 0 {
		return errors.New("choose an archive first")
	}
	if err := a.ready(ctx, person, session); err != nil {
		return err
	}
	return a.begin(person, func() {
		pass := a.pass(person)
		snap, report, err := archive.Read(a.ctx, paths, a.pieces(pass, nil))
		if err == nil {
			err = a.remote.Call(a.ctx, "upload/finish", pass, snap, nil)
		}
		result := &box.ImportResult{Report: report}
		if err != nil {
			result.Error = err.Error()
		}
		a.mu.Lock()
		a.imported[person] = result
		a.mu.Unlock()
	})
}

// Restore brings files from the box to this computer.
func (a *Agent) Restore(ctx context.Context, session http.Header, id, path, into string) (int, []string, error) {
	if !filepath.IsAbs(into) {
		return 0, nil, errors.New("choose a full path to restore into")
	}
	var snap backup.Snapshot
	if err := a.remote.Call(ctx, "snapshot", session, map[string]string{"id": id}, &snap); err != nil {
		return 0, nil, err
	}
	n, problems, err := backup.Restore(ctx, func(piece backup.PieceID) ([]byte, error) {
		var data []byte
		err := a.remote.Call(ctx, "piece", session, map[string]string{"id": string(piece)}, &data)
		return data, err
	}, snap, path, into)
	notes := []string{}
	for _, p := range problems[:min(len(problems), maxProblems)] {
		notes = append(notes, p.Path+": "+p.Reason)
	}
	return n, notes, err
}

// pieces sends content to the box.
type pieces struct {
	agent *Agent
	pass  http.Header
	here  map[backup.PieceID]bool
}

func (a *Agent) pieces(pass http.Header, previous []backup.File) *pieces {
	p := &pieces{a, pass, map[backup.PieceID]bool{}}
	for _, f := range previous {
		for _, id := range f.Pieces {
			p.here[id] = true
		}
	}
	return p
}

// firstLook is when a long backup first saves what it has, so that it shows in
// the library and isn't done again after a break. Later times are further apart.
const firstLook = 20 * time.Second

// counted measures the backup, and saves it now and then.
type counted struct {
	backup.Measured
	agent *Agent
	pass  http.Header
	save  time.Time // when to save what there is
	apart time.Duration
	saved int
}

func (c *counted) Scanned(files int, soFar func() backup.Snapshot) error {
	c.Meter.Scanned(c.Before + files)
	if files == c.saved || time.Now().Before(c.save) {
		return nil
	}
	c.saved, c.apart = files, min(2*c.apart, 10*time.Minute)
	err := c.agent.remote.Call(c.agent.ctx, "upload/finish", c.pass, soFar(), nil)
	c.save = time.Now().Add(c.apart)
	if err == nil {
		c.Meter.Saved(c.Before + files)
	}
	return err
}

func (p *pieces) Has(id backup.PieceID) bool { return p.here[id] }

func (p *pieces) Put(ctx context.Context, data []byte) (backup.PieceID, bool, error) {
	var kept struct {
		ID  backup.PieceID
		New bool
	}
	if err := p.agent.remote.Call(ctx, "upload/piece", p.pass, data, &kept); err != nil {
		return "", false, err
	}
	p.here[kept.ID] = true
	return kept.ID, kept.New, nil
}

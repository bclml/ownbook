// Package machine turns a NAS into a YourBook box without losing anything that
// was on it. It runs only on the YourBook system, which starts from a USB stick.
//
// The steps, in order:
//
//  1. Keep: every old disk is copied whole to another drive and checked
//     (package olddisks). The old disks stay write-protected.
//  2. Look: the copy is opened read-only, and its folders are offered to the
//     library, so the owner sees with their own eyes that it is all there.
//  3. Replace: only now may the old disks be erased, and only after the owner
//     types the words. They become one storage area for the box.
//  4. Bring back: the folders in the copy can be backed up into the box. The
//     copy itself is never deleted by YourBook.
//
// Nothing outside Replace may erase anything.
package machine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/bclml/yourbook/src/olddisks"
	"github.com/bclml/yourbook/src/store"
)

const (
	stateFile  = "machine.json"
	copyFolder = "ownbook-old-disks"
	// EraseWords must be typed before the old disks are erased.
	EraseWords = "erase the old disks"
)

// Volume is a drive that could hold the copy.
type Volume struct {
	ID   string `json:"id"` // stays the same after a restart
	Name string `json:"name"`
	Free int64  `json:"free"` // its size, until it is opened
	Disk string `json:"disk"` // the whole disk it is on
}

// Folder is something found inside the old disks.
type Folder struct {
	Name    string `json:"name"`
	Path    string `json:"-"`
	Problem string `json:"problem,omitempty"` // why it can't be opened
}

// System is what this package needs from the computer. Tests replace it.
type System interface {
	// Disks lists every whole disk, except the one the system started from
	// and the ones that are already the box's storage.
	Disks() ([]olddisks.Disk, error)
	// Volumes lists the drives that could hold the copy.
	Volumes() ([]Volume, error)
	// Hold makes a drive writable, and returns the folder it opens as.
	Hold(v Volume) (folder string, err error)
	// Open shows what is inside the copies, without changing them.
	Open(images []string) ([]Folder, error)
	// Shut undoes Open.
	Shut() error
	// Replace ERASES these disks and makes them the box's storage, used from
	// the next start.
	Replace(disks []string) error
	// Restart restarts the machine.
	Restart() error
}

type state struct {
	// Volume holds the copy, once one was chosen.
	Volume *Volume         `json:"volume,omitempty"`
	Old    []olddisks.Disk `json:"old,omitempty"`
	// Replaced is set just before erasing starts, so that after a power cut
	// the half-erased disks are not mistaken for old ones.
	Replaced bool `json:"replaced,omitempty"`
	// Finished is set once the new storage exists.
	Finished bool `json:"finished,omitempty"`
}

// Status is what the owner sees.
type Status struct {
	Disks    []olddisks.Disk    `json:"disks"`
	Volumes  []Volume           `json:"volumes"`
	Chosen   string             `json:"chosen,omitempty"` // volume with the copy
	Busy     string             `json:"busy,omitempty"`   // what is happening
	Progress *olddisks.Progress `json:"progress,omitempty"`
	Problem  string             `json:"problem,omitempty"`
	Inside   []Folder           `json:"inside"`
	Waiting  []string           `json:"waiting"` // why replacing is not possible yet
	Words    string             `json:"words"`
	Retry    bool               `json:"retry"` // erasing was confirmed, but did not finish
	Finished bool               `json:"finished"`
}

// Machine runs the steps.
type Machine struct {
	dir  string
	sys  System
	ctx  context.Context
	stop context.CancelFunc
	jobs sync.WaitGroup

	mu       sync.Mutex
	state    state
	folder   string // where the copies are, while their drive is open
	busy     string
	progress *olddisks.Progress
	problem  string
	inside   []Folder
}

// Start carries on where the last run stopped.
func Start(dir string, sys System) (*Machine, error) {
	m := &Machine{dir: dir, sys: sys}
	data, err := os.ReadFile(filepath.Join(dir, stateFile))
	if err == nil {
		err = json.Unmarshal(data, &m.state)
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("read how far this machine got: %w", err)
	}
	m.ctx, m.stop = context.WithCancel(context.Background())
	if m.state.Volume != nil {
		if err := m.run("keeping", m.keep); err != nil {
			return nil, err
		}
	}
	return m, nil
}

// Close stops the work. It carries on at the next start.
func (m *Machine) Close() error {
	m.stop()
	m.jobs.Wait()
	return m.sys.Shut()
}

func (m *Machine) save(next state) error {
	data, err := json.Marshal(next)
	if err != nil {
		return err
	}
	if err := store.Replace(filepath.Join(m.dir, stateFile), data); err != nil {
		return err
	}
	m.mu.Lock()
	m.state = next
	m.mu.Unlock()
	return nil
}

// run does one thing at a time in the background.
func (m *Machine) run(what string, do func() error) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.busy != "" {
		return errors.New("wait until the current step is finished")
	}
	m.busy, m.problem, m.progress = what, "", nil
	m.jobs.Go(func() {
		err := do()
		m.mu.Lock()
		defer m.mu.Unlock()
		m.busy, m.progress = "", nil
		if err != nil && m.ctx.Err() == nil {
			m.problem = err.Error()
		}
	})
	return nil
}

func (m *Machine) now() state {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.state
}

// Keep copies every old disk to the chosen drive, checks the copy and opens
// it. Calling it again tries again.
func (m *Machine) Keep(volume string) error {
	was := m.now()
	if was.Replaced {
		return errors.New("this machine was already changed to YourBook")
	}
	volumes, err := m.sys.Volumes()
	if err != nil {
		return err
	}
	for _, v := range volumes {
		if v.ID != volume {
			continue
		}
		return m.run("keeping", func() error {
			if err := m.sys.Shut(); err != nil {
				return err
			}
			old, err := m.others(v)
			if err != nil {
				return err
			}
			if err := m.save(state{Volume: &v, Old: old}); err != nil {
				return err
			}
			return m.keep()
		})
	}
	return errors.New("that drive is not connected")
}

// drive finds the drive for the copy by its ID. Disks can swap names, such as
// /dev/sda and /dev/sdb, at every start, so the one that was saved may now be
// an old disk.
func (m *Machine) drive(v Volume) (Volume, error) {
	volumes, err := m.sys.Volumes()
	if err != nil {
		return v, err
	}
	// Copies of a drive share its ID, so there must be exactly one.
	volumes = slices.DeleteFunc(slices.Clone(volumes), func(o Volume) bool { return o.ID != v.ID })
	if len(volumes) != 1 {
		return v, errors.New("the drive for the copy is not connected, or there are two that look the same")
	}
	return volumes[0], nil
}

// others lists every disk except the one that holds the copy.
func (m *Machine) others(v Volume) ([]olddisks.Disk, error) {
	disks, err := m.sys.Disks()
	if err != nil {
		return nil, err
	}
	out := []olddisks.Disk{}
	for _, d := range disks {
		if d.Path != v.Disk {
			out = append(out, d)
		}
	}
	if len(out) == 0 {
		return nil, errors.New("no old disks were found")
	}
	return out, nil
}

func (m *Machine) keep() error {
	s := m.now()
	v, err := m.drive(*s.Volume)
	if err != nil {
		return err
	}
	folder, err := m.sys.Hold(v)
	if err != nil {
		return fmt.Errorf("open the drive for the copy: %w", err)
	}
	folder = filepath.Join(folder, copyFolder)
	m.mu.Lock()
	m.folder = folder
	m.mu.Unlock()
	if !s.Replaced {
		now, err := m.sameDisks(s)
		if err != nil {
			return err
		}
		tell := func(p olddisks.Progress) {
			m.mu.Lock()
			m.progress = &p
			m.mu.Unlock()
		}
		if err := olddisks.Keep(m.ctx, folder, now, tell); err != nil {
			return err
		}
		if len(olddisks.Ready(folder, now)) > 0 {
			if err := olddisks.Check(m.ctx, folder, now, tell); err != nil {
				return err
			}
		}
	}
	m.mu.Lock()
	m.busy, m.progress = "opening", nil
	m.mu.Unlock()
	kept, err := olddisks.List(folder)
	if err != nil {
		return err
	}
	images := []string{}
	for _, k := range kept {
		images = append(images, filepath.Join(folder, k.File))
	}
	inside, err := m.sys.Open(images)
	if err != nil {
		return fmt.Errorf("the copy is safe, but it can't be opened: %w", err)
	}
	m.mu.Lock()
	m.inside = inside
	m.mu.Unlock()
	return nil
}

// sameDisks finds the old disks again, and stops if any was added, removed or
// exchanged.
func (m *Machine) sameDisks(s state) ([]olddisks.Disk, error) {
	v, err := m.drive(*s.Volume)
	if err != nil {
		return nil, err
	}
	now, err := m.others(v)
	if err != nil {
		return nil, err
	}
	if len(now) != len(s.Old) {
		return nil, errors.New("the disks are not the same as before; start again by choosing the drive for the copy")
	}
	for _, old := range s.Old {
		found := false
		for _, d := range now {
			found = found || d.Same(old)
		}
		if !found {
			return nil, fmt.Errorf("%s %s is missing; start again by choosing the drive for the copy", old.Model, old.Serial)
		}
	}
	return now, nil
}

// waiting gives every reason why the old disks may not be erased.
func (m *Machine) waiting() ([]string, []olddisks.Disk) {
	m.mu.Lock()
	s, folder, busy, inside := m.state, m.folder, m.busy, m.inside
	m.mu.Unlock()
	switch {
	case s.Replaced:
		return []string{"this machine was already changed to YourBook"}, nil
	case s.Volume == nil:
		return []string{"everything on the old disks must be copied first"}, nil
	case busy != "":
		return []string{"the copy is not finished"}, nil
	}
	disks, err := m.sameDisks(s)
	if err != nil {
		return []string{err.Error()}, nil
	}
	reasons := olddisks.Ready(folder, disks)
	opened := 0
	for _, f := range inside {
		if f.Problem != "" {
			reasons = append(reasons, f.Name+" is in the copy, but can't be opened yet: "+f.Problem)
		} else {
			opened++
		}
	}
	if opened == 0 {
		reasons = append(reasons, "nothing in the copy could be opened, so you can't check it yourself")
	}
	return reasons, disks
}

// Replace erases the old disks, makes them the box's storage, and restarts.
func (m *Machine) Replace(words string) error {
	if !strings.EqualFold(strings.TrimSpace(words), EraseWords) {
		return fmt.Errorf("type %q to go on", EraseWords)
	}
	reasons, disks := m.waiting()
	if len(reasons) > 0 {
		return errors.New(strings.Join(reasons, "; "))
	}
	return m.run("replacing", func() error {
		// Look once more, now that nothing else can start.
		m.mu.Lock()
		s, folder := m.state, m.folder
		m.mu.Unlock()
		again, err := m.sameDisks(s)
		if err != nil {
			return err
		}
		if reasons := olddisks.Ready(folder, again); len(reasons) > 0 || len(again) != len(disks) {
			return errors.New("something changed: " + strings.Join(reasons, "; "))
		}
		paths := []string{}
		for _, d := range olddisks.Storage(again) {
			paths = append(paths, d.Path)
		}
		s.Replaced = true
		if err := m.save(s); err != nil {
			return err
		}
		return m.finish(s, paths)
	})
}

func (m *Machine) finish(s state, paths []string) error {
	if err := m.sys.Replace(paths); err != nil {
		return fmt.Errorf("the copy is safe, but the new storage could not be made: %w", err)
	}
	s.Finished = true
	if err := m.save(s); err != nil {
		return err
	}
	return m.sys.Restart()
}

// Again retries making the storage after a power cut or failure. The disks
// were kept and confirmed before, and must still be the same ones.
func (m *Machine) Again(words string) error {
	s := m.now()
	if !s.Replaced || s.Finished {
		return errors.New("there is nothing to try again")
	}
	if !strings.EqualFold(strings.TrimSpace(words), EraseWords) {
		return fmt.Errorf("type %q to go on", EraseWords)
	}
	return m.run("replacing", func() error {
		disks, err := m.sameDisks(s)
		if err != nil {
			return err
		}
		m.mu.Lock()
		folder := m.folder
		m.mu.Unlock()
		if reasons := olddisks.Ready(folder, disks); len(reasons) > 0 {
			return errors.New(strings.Join(reasons, "; "))
		}
		paths := []string{}
		for _, d := range olddisks.Storage(disks) {
			paths = append(paths, d.Path)
		}
		return m.finish(s, paths)
	})
}

// Inside returns the path of a folder in the copy, by its name.
func (m *Machine) Inside(name string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, f := range m.inside {
		if f.Name == name && f.Problem == "" {
			return f.Path, nil
		}
	}
	return "", errors.New("that folder is not open")
}

// Status describes how far it is.
func (m *Machine) Status() Status {
	m.mu.Lock()
	s := m.state
	out := Status{
		Busy: m.busy, Progress: m.progress, Problem: m.problem, Inside: append([]Folder{}, m.inside...),
		Words: EraseWords, Finished: s.Finished, Retry: s.Replaced && !s.Finished, Disks: []olddisks.Disk{}, Volumes: []Volume{}, Waiting: []string{},
	}
	m.mu.Unlock()
	if s.Volume != nil {
		out.Chosen = s.Volume.Name
	}
	if s.Finished {
		return out
	}
	disks, err := m.sys.Disks()
	if err == nil {
		out.Disks = append(out.Disks, disks...)
		var volumes []Volume
		volumes, err = m.sys.Volumes()
		out.Volumes = append(out.Volumes, volumes...)
	}
	if err != nil && out.Problem == "" {
		out.Problem = err.Error()
	}
	if !s.Replaced {
		reasons, _ := m.waiting()
		out.Waiting = append(out.Waiting, reasons...) // the page needs a list, also an empty one
	}
	return out
}

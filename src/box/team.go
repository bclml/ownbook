package box

import (
	"context"
	"crypto/rand"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/bclml/yourbook/src/backup"
	"github.com/bclml/yourbook/src/keep"
	"github.com/bclml/yourbook/src/library"
)

// Several computers can work as one box. Each one that helps says what it can
// do, and the box hands out the work by itself: nobody chooses who does what.
//
//   - Reading: finds the words in documents and looks at photos, for search.
//   - Listening: turns speech into text, while someone waits for it.
//   - Videos: makes smaller copies, see same.go.
//   - Keeping: holds a second copy of the whole backup. It stays locked.
//
// A helper always asks and the box only answers, so a helper needs no open
// door, and may be switched off at any moment. Then the work waits, or the box
// does it. A helper belongs to one person, and only ever sees that person's files.

// Kinds of jobs. A helper from before there were kinds only knows videos.
const (
	jobVideo = ""
	JobRead  = "read" // what library.Fact holds
	JobText  = "text" // letters in a picture or a scan, which takes longer
	JobHear  = "hear"
)

const (
	listenTime  = 20 * time.Second // how long a listener waits for something to do
	stillHere   = time.Minute      // a listener that asked this recently is there
	hearTime    = 45 * time.Second // then the box tries by itself
	awayAfter   = 15 * time.Minute
	restTime    = time.Minute // after there was nothing to do
	keepEvery   = 12 * time.Hour
	copySpare   = 10 << 30 // left free on the helper's drive
	copyMissing = 30 * 24 * time.Hour
)

// Skills are what a helper can do now.
type Skills struct {
	Reads bool  `json:"reads"`
	Text  bool  `json:"text"`
	Hears bool  `json:"hears"`
	Video bool  `json:"video"`
	Free  int64 `json:"free"` // bytes, on the drive where a copy would go
}

// Mate is a helper as people see it.
type Mate struct {
	Device string    `json:"device"`
	Name   string    `json:"name"`
	Can    Skills    `json:"can"`
	Seen   time.Time `json:"-"`
	Here   bool      `json:"here"`  // it asked for work lately
	Did    int       `json:"-"`     // jobs since the box started
	Keeps  bool      `json:"keeps"` // the second copy is here
}

// copyAt is which helper has the second copy.
type copyAt struct {
	Device string    `json:"device"`
	Name   string    `json:"name"`
	Chosen time.Time `json:"chosen"`
	Last   time.Time `json:"last"` // when it was last complete
}

type sound struct {
	wav    []byte
	answer chan string
	taken  string // by this helper
}

type team struct {
	mu      sync.Mutex
	mates   map[string]*Mate
	heard   map[string]time.Time // last time a listener asked, by device
	rest    map[string]time.Time
	sounds  map[string]*sound // by job
	sounded chan struct{}     // closed and replaced when there is a new one
	learned map[string]library.Fact
	refused map[string]bool // a helper couldn't read these
	fresh   chan struct{}
	copying time.Time // when the copy that is being made was started
}

func newTeam() team {
	return team{mates: map[string]*Mate{}, heard: map[string]time.Time{}, rest: map[string]time.Time{}, sounds: map[string]*sound{},
		sounded: make(chan struct{}), learned: map[string]library.Fact{}, refused: map[string]bool{}, fresh: make(chan struct{}, 1)}
}

func (b *Box) meet(device, name string, can Skills) {
	b.team.mu.Lock()
	defer b.team.mu.Unlock()
	m := b.team.mates[device]
	if m == nil {
		m = &Mate{Device: device}
		b.team.mates[device] = m
	}
	m.Name, m.Can, m.Seen = name, can, time.Now()
}

// Team lists the computers that help now.
func (b *Box) Team() []Mate {
	b.mu.Lock()
	at := b.settings.CopyAt
	b.mu.Unlock()
	b.team.mu.Lock()
	out := []Mate{}
	for _, m := range b.team.mates {
		out = append(out, *m)
	}
	b.team.mu.Unlock()
	out = slices.DeleteFunc(out, func(m Mate) bool { return !b.same.Allowed(BigJobs, m.Device) })
	for i := range out {
		out[i].Keeps, out[i].Here = out[i].Device == at.Device, time.Since(out[i].Seen) < awayAfter
	}
	slices.SortFunc(out, func(x, y Mate) int { return strings.Compare(x.Name+x.Device, y.Name+y.Device) })
	return out
}

// Work gives a helper something to do, or nil.
func (b *Box) Work(ctx context.Context, device, name string, can Skills) (*Job, error) {
	b.meet(device, name, can)
	b.team.mu.Lock()
	resting := time.Now().Before(b.team.rest[device])
	b.team.mu.Unlock()
	if resting {
		return nil, nil
	}
	var job *Job
	var err error
	if can.Video {
		job, err = b.NextJob(ctx, device)
	}
	if job == nil && err == nil {
		job = b.readingJob(device, can)
	}
	if job == nil {
		b.team.mu.Lock()
		b.team.rest[device] = time.Now().Add(restTime)
		b.team.mu.Unlock()
	}
	return job, err
}

// readingJob finds something in the library that nobody has read.
func (b *Box) readingJob(device string, can Skills) *Job {
	l, err := b.Library()
	if err != nil {
		return nil // there is no backup yet
	}
	known := b.knownNow()
	try := func(kind string, items []*library.Item) *Job {
		for _, i := range items {
			if i.Linked || b.isRefused(kind, i.ID) {
				continue // a file on another server isn't in the backup
			}
			if b.give(device, kind, i) {
				return &Job{ID: i.ID, Kind: kind, File: i.File(), Of: string(i.Kind), Path: i.Path()}
			}
		}
		return nil
	}
	if can.Reads {
		// The box itself starts at the other end.
		items := l.Unknown(known)
		slices.Reverse(items)
		if job := try(JobRead, items); job != nil {
			return job
		}
	}
	if can.Text {
		return try(JobText, l.Unread(known))
	}
	return nil
}

// knownNow is what the box knows about its files, with the newest from helpers.
func (b *Box) knownNow() map[string]library.Fact {
	b.shelf.mu.Lock()
	known := maps.Clone(b.shelf.known)
	b.shelf.mu.Unlock()
	if known == nil {
		known = map[string]library.Fact{}
	}
	b.team.mu.Lock()
	defer b.team.mu.Unlock()
	maps.Copy(known, b.team.learned)
	return known
}

func (b *Box) isRefused(kind, id string) bool {
	b.team.mu.Lock()
	defer b.team.mu.Unlock()
	return b.team.refused[kind+id]
}

// learnedBy takes what a helper read.
func (b *Box) learnedBy(kind, id string, f *library.Fact) {
	b.shelf.mu.Lock()
	old := b.shelf.known[id]
	b.shelf.mu.Unlock()
	b.team.mu.Lock()
	defer b.team.mu.Unlock()
	if f == nil {
		b.team.refused[kind+id] = true
		return
	}
	if kind == JobText {
		if newer, ok := b.team.learned[id]; ok {
			old = newer
		}
		old.Words, old.Read = f.Words, true
		f = &old
	}
	b.team.learned[id] = *f
	select {
	case b.team.fresh <- struct{}{}:
	default:
	}
}

// takeLearned adds what helpers found to what is known.
func (b *Box) takeLearned(known map[string]library.Fact) int {
	b.team.mu.Lock()
	defer b.team.mu.Unlock()
	n := len(b.team.learned)
	maps.Copy(known, b.team.learned)
	return n
}

// forgetLearned is for after they were saved.
func (b *Box) forgetLearned(known map[string]library.Fact) {
	b.team.mu.Lock()
	defer b.team.mu.Unlock()
	maps.DeleteFunc(b.team.learned, func(id string, f library.Fact) bool {
		k, ok := known[id]
		return ok && k.Read == f.Read
	})
}

// did counts a helper's work.
func (b *Box) did(device string) {
	b.team.mu.Lock()
	defer b.team.mu.Unlock()
	if m := b.team.mates[device]; m != nil {
		m.Did++
	}
	delete(b.team.rest, device)
}

// Listen waits a moment for speech to turn into text. The answer goes to Heard.
func (b *Box) Listen(ctx context.Context, device, name string, can Skills) *Job {
	b.meet(device, name, can)
	end := time.NewTimer(listenTime)
	defer end.Stop()
	for {
		b.team.mu.Lock()
		b.team.heard[device] = time.Now()
		for id, s := range b.team.sounds {
			if s.taken == "" {
				s.taken = device
				b.team.mu.Unlock()
				return &Job{ID: id, Kind: JobHear, Sound: s.wav}
			}
		}
		news := b.team.sounded
		b.team.mu.Unlock()
		select {
		case <-news:
		case <-end.C:
			return nil
		case <-ctx.Done():
			return nil
		}
	}
}

// Heard is what a helper understood.
func (b *Box) Heard(device, id, text string, ok bool) {
	b.team.mu.Lock()
	s := b.team.sounds[id]
	if s == nil || s.taken != device {
		b.team.mu.Unlock()
		return // too late
	}
	if !ok {
		close(s.answer)
	} else {
		s.answer <- text // it has room for one
	}
	delete(b.team.sounds, id)
	b.team.mu.Unlock()
	if ok {
		b.did(device)
	}
}

// HearElsewhere asks a helper what was said. It reports false if none can tell.
func (b *Box) HearElsewhere(ctx context.Context, wav []byte) (string, bool) {
	s, id := &sound{wav: wav, answer: make(chan string, 1)}, rand.Text()
	b.team.mu.Lock()
	there := false
	for device, at := range b.team.heard {
		there = there || time.Since(at) < stillHere && b.same.Allowed(BigJobs, device)
	}
	if !there {
		b.team.mu.Unlock()
		return "", false
	}
	b.team.sounds[id] = s
	close(b.team.sounded)
	b.team.sounded = make(chan struct{})
	b.team.mu.Unlock()
	defer func() {
		b.team.mu.Lock()
		delete(b.team.sounds, id)
		b.team.mu.Unlock()
	}()
	end := time.NewTimer(hearTime)
	defer end.Stop()
	select {
	case text, ok := <-s.answer:
		return text, ok
	case <-end.C:
	case <-ctx.Done():
	}
	return "", false
}

// CopyList tells a helper which files the second copy has, or nothing if it
// isn't the one that keeps it, or it isn't time yet.
func (b *Box) CopyList(device, name string, can Skills) ([]string, error) {
	b.meet(device, name, can)
	store, err := b.mainStore()
	if err != nil {
		return nil, nil
	}
	b.mu.Lock()
	at, second, last := b.settings.CopyAt, b.settings.Backup.Second, b.settings.Last.Finished
	b.mu.Unlock()
	if second != "" {
		return nil, nil // it is on another drive already
	}
	if at.Device != device {
		if ok, err := b.chooseKeeper(store, device, name, can, at); !ok || err != nil {
			return nil, err
		}
	} else if time.Since(at.Last) < keepEvery && !last.After(at.Last) {
		return nil, nil
	}
	b.team.mu.Lock()
	b.team.copying = time.Now()
	b.team.mu.Unlock()
	return keep.Names(store.Dir())
}

// chooseKeeper decides whether this helper gets the second copy: the one with
// the most room does, unless another has it.
func (b *Box) chooseKeeper(store *backup.Store, device, name string, can Skills, now copyAt) (bool, error) {
	team := b.Team()
	for _, m := range team {
		if m.Device == now.Device && time.Since(m.Seen) < copyMissing || m.Device != device && m.Can.Free > can.Free && time.Since(m.Seen) < time.Hour {
			return false, nil
		}
	}
	if now.Device != "" && b.same.Allowed(BigJobs, now.Device) && time.Since(latest(now.Last, now.Chosen)) < copyMissing {
		return false, nil // it is only switched off
	}
	size, err := store.Size()
	if err != nil || size+size/10+copySpare > can.Free {
		return false, err
	}
	return true, b.change(func(s *settings) error {
		s.CopyAt = copyAt{Device: device, Name: name, Chosen: time.Now().UTC()}
		return nil
	})
}

func latest(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

func (b *Box) keeps(device string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.settings.CopyAt.Device == device && device != ""
}

// CopyFile hands over one file of the backup, as it is stored: locked. What is
// damaged here is reported, and never spreads to the copy.
func (b *Box) CopyFile(device, name string) ([]byte, error) {
	if !b.keeps(device) {
		return nil, errors.New("another computer keeps the copy now")
	}
	if !keep.Good(name) {
		return nil, errors.New("that isn't part of a backup")
	}
	store, err := b.mainStore()
	if err != nil {
		return nil, err
	}
	if rest, ok := strings.CutPrefix(name, "pieces/"); ok {
		if _, err := store.Get(backup.PieceID(rest[strings.Index(rest, "/")+1:])); err != nil {
			return nil, err
		}
	}
	data, err := os.ReadFile(filepath.Join(store.Dir(), filepath.FromSlash(name)))
	if errors.Is(err, os.ErrNotExist) && !strings.Contains(name, "/") {
		return nil, nil // an older backup may not have it
	}
	return data, err
}

// CopyDone is for when a helper has all of it.
func (b *Box) CopyDone(device string) error {
	if !b.keeps(device) {
		return errors.New("another computer keeps the copy now")
	}
	b.team.mu.Lock()
	started := b.team.copying // what came later isn't in it
	b.team.mu.Unlock()
	if started.IsZero() {
		return errors.New("start again, because the box restarted")
	}
	b.did(device)
	return b.change(func(s *settings) error { s.CopyAt.Last = started.UTC(); return nil })
}

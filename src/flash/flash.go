// Package flash makes USB sticks and drives that start the YourBook system.
//
// It ERASES the drive it writes to, so it is careful about which one that is:
// only drives on USB or in a card reader are offered, never the one this
// computer runs from, and the person types words to confirm. Right before
// erasing, the drive must still be the same one: same place, name, number and
// size. Everything written is read back and compared.
//
// Only an administrator may write to a whole drive, so YourBook starts itself
// once more, just for that, and the computer asks the person first.
package flash

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/bclml/yourbook/src/store"
)

const (
	sector = 512
	chunk  = 4 << 20
	// EraseWords must be typed before a drive is erased.
	EraseWords = "erase this drive"

	// SeedSize is a file in the image that is filled in while writing. It tells
	// the new box who it belongs to. See scripts/system/build.sh.
	SeedSize = 64 << 10
	// SeedMark is how that file starts in the image.
	SeedMark = "ownbook-seed: empty until a drive is made\n"

	maxDrive = 4 << 40
)

// Drive is a stick or card that can be written to.
type Drive struct {
	ID     string `json:"id"` // what the system calls it
	Name   string `json:"name"`
	Serial string `json:"serial"`
	Size   int64  `json:"size"`
}

// Drives lists what can be written to now.
func Drives(ctx context.Context) ([]Drive, error) {
	all, err := drives(ctx)
	if err != nil {
		return nil, fmt.Errorf("look for drives: %w", err)
	}
	return slices.DeleteFunc(all, func(d Drive) bool { return d.ID == "" || d.Size < 1<<30 || d.Size > maxDrive }), nil
}

// Seed is what a new box finds on its first start.
type Seed struct {
	Files map[string][]byte `json:"files"` // for its home folder
	WiFi  *WiFi             `json:"wifi,omitempty"`
}

// WiFi is how the new box joins the home network, if it has no cable.
type WiFi struct {
	Name     string `json:"name"`
	Password string `json:"password"`
}

func (s Seed) pack() ([]byte, error) {
	if w := s.WiFi; w != nil && (w.Name == "" || len(w.Name) > 32 || len(w.Password) < 8 || len(w.Password) > 63 || strings.ContainsAny(w.Name+w.Password, "\n\r\"\\")) {
		return nil, errors.New("check the name and password of the Wi-Fi")
	}
	data, err := json.Marshal(s)
	if err != nil {
		return nil, err
	}
	if len(data) > SeedSize-sector {
		return nil, errors.New("too much for the first start")
	}
	return append(data, make([]byte, SeedSize-len(data))...), nil
}

// ErrNoSeed means the stick was not prepared, or was used before.
var ErrNoSeed = errors.New("nothing was prepared on this stick")

// Take reads the seed on the new box. Wipe it with Used afterwards.
func Take(file string) (Seed, error) {
	data, err := os.ReadFile(file)
	if err != nil {
		return Seed{}, err
	}
	data = bytes.TrimRight(data, "\x00")
	if len(data) == 0 || bytes.HasPrefix(data, []byte(SeedMark)) {
		return Seed{}, ErrNoSeed
	}
	var s Seed
	err = json.Unmarshal(data, &s)
	return s, err
}

// Used wipes the seed, which holds the new box's key.
func Used(file string) error {
	f, err := os.OpenFile(file, os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	_, err = f.WriteAt(make([]byte, SeedSize), 0)
	return errors.Join(err, f.Sync(), f.Close())
}

// Unpack puts the seed's files in a new box's home folder.
func (s Seed) Unpack(dir string) error {
	for name, data := range s.Files {
		// The same names are bad on every system: a stick made here may start elsewhere.
		if name != filepath.Base(name) || !filepath.IsLocal(name) || strings.ContainsAny(name, `\/:`) {
			return errors.New("bad name on the stick")
		}
		if err := store.Replace(filepath.Join(dir, name), data); err != nil {
			return err
		}
	}
	return nil
}

// seeded passes an image through, with the empty seed replaced. The seed
// starts at the start of a sector, because files in an image always do.
type seeded struct {
	in   *bufio.Reader
	seed []byte
	left []byte // of the seed, while it replaces what is in the image
	used bool
}

func (s *seeded) Read(p []byte) (int, error) {
	if len(p) < sector {
		return 0, io.ErrShortBuffer
	}
	n := 0
	for n+sector <= len(p) {
		if len(s.left) == 0 && !s.used && s.seed != nil {
			if head, _ := s.in.Peek(len(SeedMark)); string(head) == SeedMark {
				s.left, s.used = s.seed, true
			}
		}
		got, err := io.ReadFull(s.in, p[n:n+sector])
		if len(s.left) > 0 && got == sector {
			s.left = s.left[copy(p[n:n+sector], s.left):]
		}
		n += got
		if errors.Is(err, io.ErrUnexpectedEOF) {
			err = io.EOF
		}
		if err != nil {
			if n > 0 && errors.Is(err, io.EOF) {
				return n, nil
			}
			return n, err
		}
	}
	return n, nil
}

// Progress is how far writing got.
type Progress struct {
	Step    string  `json:"step"` // downloading, waiting, writing, checking, done, failed
	Part    float64 `json:"part"`
	Problem string  `json:"problem,omitempty"`
}

// Order is what the helper with administrator rights is asked to do. It is a
// file that only this person can write.
type Order struct {
	Image string `json:"image"`
	Drive Drive  `json:"drive"`
	Seed  []byte `json:"seed"`
	Tell  string `json:"tell"` // where to write the progress
	Stop  string `json:"stop"` // the person gave up if this exists
}

// Work carries out an order. It runs as administrator.
func Work(ctx context.Context, file string) error {
	data, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	var o Order
	if err := json.Unmarshal(data, &o); err != nil {
		return err
	}
	last := time.Time{}
	tell := func(p Progress) {
		if p.Step != "done" && p.Step != "failed" && time.Since(last) < 300*time.Millisecond {
			return
		}
		last = time.Now()
		if data, err := json.Marshal(p); err == nil {
			_ = os.WriteFile(o.Tell, data, 0o644) // the page shows an older number for a moment
		}
	}
	err = o.write(ctx, tell)
	if err != nil {
		tell(Progress{Step: "failed", Problem: err.Error()})
		return err
	}
	tell(Progress{Step: "done", Part: 1})
	return nil
}

func (o Order) write(ctx context.Context, tell func(Progress)) error {
	if len(o.Seed) != SeedSize {
		return errors.New("bad order")
	}
	found, err := Drives(ctx)
	if err != nil {
		return err
	}
	if !slices.Contains(found, o.Drive) {
		return errors.New("the drive is not the same as before, or is gone. Nothing was erased")
	}
	image, err := os.Open(o.Image)
	if err != nil {
		return err
	}
	defer image.Close()
	info, err := image.Stat()
	if err != nil {
		return err
	}
	if info.Size() > o.Drive.Size {
		return errors.New("this drive is too small")
	}
	out, err := erase(ctx, o.Drive)
	if err != nil {
		return err
	}
	defer out.Close()
	in := &seeded{in: bufio.NewReaderSize(image, chunk), seed: o.Seed}
	sum, buffer := sha256.New(), make([]byte, chunk)
	// The start holds the table of parts. It goes last, so that the computer
	// leaves the drive alone until everything is there.
	first := make([]byte, chunk)
	n, err := io.ReadFull(in, first)
	if err != nil {
		return err
	}
	sum.Write(first[:n])
	for at := int64(n); ; {
		if _, err := os.Stat(o.Stop); err == nil || ctx.Err() != nil {
			return errors.New("stopped. The drive is empty now")
		}
		n, err := io.ReadFull(in, buffer)
		if n > 0 {
			n = (n + sector - 1) / sector * sector
			sum.Write(buffer[:n])
			if _, err := out.WriteAt(buffer[:n], at); err != nil {
				return fmt.Errorf("the drive could not be written: %w", err)
			}
			at += int64(n)
			tell(Progress{Step: "writing", Part: float64(at) / float64(info.Size())})
		}
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			break
		}
		if err != nil {
			return err
		}
		clear(buffer)
	}
	if !in.used {
		return errors.New("this is not a YourBook image. The drive is empty now")
	}
	if _, err := out.WriteAt(first, 0); err != nil {
		return fmt.Errorf("the drive could not be written: %w", err)
	}
	if err := out.Sync(); err != nil {
		return err
	}
	again := sha256.New()
	for at := int64(0); at < info.Size(); {
		want := min(int64(chunk), (info.Size()-at+sector-1)/sector*sector)
		n, err := out.ReadAt(buffer[:want], at)
		if int64(n) != want {
			return fmt.Errorf("the drive could not be read back: %w", err)
		}
		again.Write(buffer[:n])
		at += int64(n)
		tell(Progress{Step: "checking", Part: float64(at) / float64(info.Size())})
	}
	if !bytes.Equal(sum.Sum(nil), again.Sum(nil)) {
		return errors.New("the drive did not keep what was written. It may be worn out or fake; use another one")
	}
	return finish(ctx, o.Drive)
}

// Maker writes one drive at a time, from the page.
type Maker struct {
	dir string

	mu   sync.Mutex
	busy bool
	tell string
	stop string
	last Progress
	// cancel stops a download.
	cancel context.CancelFunc
}

// NewMaker keeps its notes in dir.
func NewMaker(dir string) *Maker { return &Maker{dir: dir} }

// Image gets the image to write. It can take long, and tells how far it is.
type Image func(ctx context.Context, tell func(float64)) (string, error)

// Start checks the words, gets the image, and starts the helper.
func (m *Maker) Start(ctx context.Context, image Image, d Drive, words string, s Seed) error {
	if !strings.EqualFold(strings.TrimSpace(words), EraseWords) {
		return fmt.Errorf("type %q to go on", EraseWords)
	}
	seed, err := s.pack()
	if err != nil {
		return err
	}
	now, err := Drives(ctx)
	if err != nil {
		return err
	}
	if !slices.Contains(now, d) {
		return errors.New("that drive is gone; choose it again")
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.busy {
		return errors.New("a drive is being made already")
	}
	work, err := os.MkdirTemp(m.dir, "make-drive")
	if err != nil {
		return err
	}
	o := Order{Drive: d, Seed: seed, Tell: filepath.Join(work, "progress"), Stop: filepath.Join(work, "stop")}
	ctx, m.cancel = context.WithCancel(ctx)
	m.busy, m.tell, m.stop, m.last = true, o.Tell, o.Stop, Progress{Step: "downloading"}
	go func() {
		err := m.get(ctx, image, &o, filepath.Join(work, "order"))
		if err == nil {
			err = asAdministrator(ctx, self, "write-drive", filepath.Join(work, "order"))
		}
		m.mu.Lock()
		defer m.mu.Unlock()
		p := m.read()
		if p.Step == "downloading" {
			p = Progress{Step: "failed", Problem: "it was stopped before anything was erased"}
			if err != nil && ctx.Err() == nil {
				p.Problem = err.Error()
			}
		} else if p.Step != "done" && p.Step != "failed" {
			p = Progress{Step: "failed", Problem: "the computer did not allow it, or it was stopped"}
			if err != nil && p.Problem == "" {
				p.Problem = err.Error()
			}
		}
		m.last, m.busy = p, false
		_ = os.RemoveAll(work) // it holds the new box's key
	}()
	return nil
}

func (m *Maker) get(ctx context.Context, image Image, o *Order, file string) (err error) {
	o.Image, err = image(ctx, func(part float64) {
		m.mu.Lock()
		defer m.mu.Unlock()
		m.last.Part = part
	})
	if err != nil {
		return err
	}
	data, err := json.Marshal(o)
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	m.last = Progress{Step: "waiting"}
	return os.WriteFile(file, data, 0o600)
}

func (m *Maker) read() Progress { // the caller holds mu
	if !m.busy {
		return m.last
	}
	var p Progress
	if data, err := os.ReadFile(m.tell); err == nil && json.Unmarshal(data, &p) == nil {
		m.last = p
	}
	return m.last
}

// Status tells how far it is.
func (m *Maker) Status() Progress {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.read()
}

// Stop gives up. The drive is empty afterwards.
func (m *Maker) Stop() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.busy {
		return nil
	}
	if m.last.Step == "downloading" {
		m.cancel()
		return nil
	}
	return os.WriteFile(m.stop, nil, 0o600)
}

// Write fills in the seed on a stick whose files are open on this computer.
func (s Seed) Write(file string) error {
	data, err := s.pack()
	if err != nil {
		return err
	}
	return os.WriteFile(file, data, 0o600)
}

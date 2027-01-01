// Package hardware knows what computers can do: this one, by looking at it, and
// others by their name, so that people can check before they buy or convert one.
// Nothing here leaves the computer.
package hardware

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/bclml/yourbook/src/store"
)

// Pace is how much work YourBook gives a computer.
type Pace string

const (
	Light    Pace = "light"    // only what someone asks for
	Standard Pace = "standard" // also reads documents and compares photos, one by one
	Full     Pace = "full"     // also makes smaller copies of videos, and similar big jobs
)

// Computer is what was found out about this one.
type Computer struct {
	System   string `json:"system"` // windows, linux, darwin, android
	Bits     int    `json:"bits"`
	CPU      string `json:"cpu"`
	Cores    int    `json:"cores"`
	Memory   int64  `json:"memory"` // bytes; 0 if unknown
	Graphics string `json:"graphics,omitempty"`
	Battery  bool   `json:"battery"`           // it has one
	OnPower  bool   `json:"onPower"`           // and it is plugged in, or has none
	Celsius  int    `json:"celsius,omitempty"` // of its hottest part
	Suggests Pace   `json:"suggests"`
	Pace     Pace   `json:"pace"`             // in use
	Chosen   Pace   `json:"chosen,omitempty"` // by the person, if they did
}

// Suggest picks the pace for a computer.
func Suggest(c Computer) Pace {
	const gb = 1 << 30
	switch {
	case c.Bits == 32, c.Cores < 2, c.Memory > 0 && c.Memory < 3*gb:
		return Light
	case c.System == "android", c.Battery, c.Cores < 4, c.Memory < 7*gb:
		return Standard
	}
	return Full
}

const (
	paceFile = "pace.json"
	lookAt   = time.Minute // how long an answer about power stays true
	tooHot   = 88          // °C; most processors slow down at 95 to 100
)

// Watch keeps looking at this computer.
type Watch struct {
	file string
	// Lights lets this package use the machine's own status light.
	Lights bool

	mu     sync.Mutex
	now    Computer
	looked time.Time
	disks  []Disk
	health sync.Mutex // one look at the disks at a time
}

// New looks at this computer. What the person chooses is kept in dir.
func New(dir string) *Watch {
	w := &Watch{file: filepath.Join(dir, paceFile)}
	w.now = Computer{System: runtime.GOOS, Bits: 32 << (^uint(0) >> 63), Cores: runtime.NumCPU(), OnPower: true}
	look(&w.now)
	w.now.CPU = strings.Join(strings.Fields(w.now.CPU), " ")
	data, err := os.ReadFile(w.file)
	if err == nil {
		err = json.Unmarshal(data, &w.now.Chosen)
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) || !known(w.now.Chosen) {
		w.now.Chosen = ""
	}
	return w
}

func known(p Pace) bool { return p == Light || p == Standard || p == Full }

// Now describes this computer.
func (w *Watch) Now() Computer {
	w.mu.Lock()
	defer w.mu.Unlock()
	if time.Since(w.looked) > lookAt {
		w.looked = time.Now()
		lookPower(&w.now)
		w.now.Celsius = hottest()
	}
	c := w.now
	c.Suggests = Suggest(c)
	if c.Pace = c.Chosen; c.Pace == "" {
		c.Pace = c.Suggests
	}
	return c
}

// Wait reports whether background work should wait: on a light computer, or
// while it runs on its battery or is too hot.
func (w *Watch) Wait() bool {
	c := w.Now()
	return c.Pace == Light || !c.OnPower || c.Celsius >= tooHot
}

// Calm reports whether this computer has power and isn't too hot. It is for a
// computer that helps another, where even a light one is there to work.
func (w *Watch) Calm() bool {
	c := w.Now()
	return c.OnPower && c.Celsius < tooHot
}

// Choose sets the pace. An empty one goes back to the suggestion.
func (w *Watch) Choose(p Pace) error {
	if p != "" && !known(p) {
		return errors.New("choose light, standard or full")
	}
	data, err := json.Marshal(p)
	if err != nil {
		return err
	}
	if err := store.Replace(w.file, data); err != nil {
		return err
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.now.Chosen = p
	return nil
}

// Ready reports whether there is room for big jobs, such as changing videos.
func (w *Watch) Ready() bool { return w.Now().Pace == Full && !w.Wait() }

package box

import (
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/bclml/yourbook/src/backup"
)

// Live is a backup that runs now, or ended a short while ago. It never says
// which files, as whoever runs the box may look at everyone's.
type Live struct {
	Person string          `json:"person,omitempty"` // filled in by the page
	Name   string          `json:"name,omitempty"`
	Device string          `json:"device"` // "" is the computer the box runs on
	Done   backup.Progress `json:"done"`
	Sent   int64           `json:"sent"` // bytes that arrived, if the device doesn't tell more
	Busy   bool            `json:"busy"`
	Ended  time.Time       `json:"ended,omitzero"`
}

const (
	quietAfter = 40 * time.Second // a device that says nothing has stopped
	showEnded  = 24 * time.Hour
)

type live struct {
	mu      sync.Mutex
	devices map[string]*liveDevice
}

type liveDevice struct {
	Live
	heard time.Time
}

// heardFrom finds a device's entry. The caller holds mu.
func (l *live) heardFrom(device, name string) *liveDevice {
	if l.devices == nil {
		l.devices = map[string]*liveDevice{}
	}
	d := l.devices[device]
	if d == nil || !d.Busy || time.Since(d.heard) > quietAfter {
		d = &liveDevice{}
		l.devices[device] = d
	}
	d.Device, d.Busy, d.heard = name, true, time.Now()
	return d
}

// Arriving counts what a device sends.
func (b *Box) Arriving(device, name string, bytes int) {
	b.live.mu.Lock()
	defer b.live.mu.Unlock()
	b.live.heardFrom(device, name).Sent += int64(bytes)
}

// Progress is what a device tells about its backup. Over is the end of it.
func (b *Box) Progress(device, name string, done backup.Progress, over bool) {
	b.live.mu.Lock()
	defer b.live.mu.Unlock()
	d := b.live.heardFrom(device, name)
	d.Done = done
	if over {
		d.Busy, d.Ended = false, time.Now()
	}
}

// Live lists the backups of this person, the running ones first.
func (b *Box) Live() []Live {
	out := []Live{}
	b.mu.Lock()
	if b.busy || !b.settings.Last.Finished.IsZero() && time.Since(b.settings.Last.Finished) < showEnded {
		own := Live{Busy: b.busy, Done: b.meter.Progress()}
		if !b.busy {
			own.Done, own.Ended = backup.Progress{Files: b.settings.Last.Files}, b.settings.Last.Finished
		}
		out = append(out, own)
	}
	b.mu.Unlock()
	b.live.mu.Lock()
	defer b.live.mu.Unlock()
	for id, d := range b.live.devices {
		l := d.Live
		if l.Busy && time.Since(d.heard) > quietAfter {
			l.Busy, l.Ended = false, d.heard
		}
		if !l.Busy && time.Since(l.Ended) > showEnded {
			delete(b.live.devices, id)
			continue
		}
		out = append(out, l)
	}
	slices.SortFunc(out, func(x, y Live) int {
		if x.Busy != y.Busy {
			if x.Busy {
				return -1
			}
			return 1
		}
		return strings.Compare(x.Device, y.Device)
	})
	return out
}

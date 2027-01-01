package hardware

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"slices"
	"strings"
	"time"
)

// Health is how a drive is doing.
type Health string

const (
	Good    Health = "good"
	Worn    Health = "worn"    // copy it soon
	Failing Health = "failing" // copy it now
	Unknown Health = "unknown"
)

// Disk is a drive and what it says about itself.
type Disk struct {
	Name    string `json:"name"`
	Serial  string `json:"serial,omitempty"`
	Size    int64  `json:"size"`
	Health  Health `json:"health"`
	Why     string `json:"why,omitempty"`
	Celsius int    `json:"celsius,omitempty"`
	Hours   int64  `json:"hours,omitempty"` // in use so far
}

const healthEvery = 6 * time.Hour

// Disks gives what was last found.
func (w *Watch) Disks() []Disk {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]Disk{}, w.disks...)
}

// Look checks the drives now.
func (w *Watch) Look(ctx context.Context) []Disk {
	w.health.Lock()
	defer w.health.Unlock()
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	found, asleep, err := withSmartctl(ctx)
	if err != nil {
		found = systemDisks(ctx)
	}
	w.mu.Lock()
	for _, old := range w.disks { // a sleeping drive isn't woken up just to ask
		if asleep > 0 && !slices.ContainsFunc(found, func(d Disk) bool { return d.Serial == old.Serial && d.Name == old.Name }) {
			found = append(found, old)
			asleep--
		}
	}
	w.disks = found
	w.mu.Unlock()
	if w.Lights {
		statusLight(slices.ContainsFunc(found, func(d Disk) bool { return d.Health == Worn || d.Health == Failing }))
	}
	return w.Disks()
}

// Run checks the drives now and then, until ctx ends.
func (w *Watch) Run(ctx context.Context) {
	for {
		w.Look(ctx)
		select {
		case <-ctx.Done():
			return
		case <-time.After(healthEvery):
		}
	}
}

// report is the part of smartctl's answer that matters here.
type report struct {
	Model    string `json:"model_name"`
	Serial   string `json:"serial_number"`
	Capacity struct {
		Bytes int64 `json:"bytes"`
	} `json:"user_capacity"`
	Status *struct {
		Passed bool `json:"passed"`
	} `json:"smart_status"`
	Temperature struct {
		Current int `json:"current"`
	} `json:"temperature"`
	On struct {
		Hours int64 `json:"hours"`
	} `json:"power_on_time"`
	ATA struct {
		Table []struct {
			ID  int `json:"id"`
			Raw struct {
				Value int64 `json:"value"`
			} `json:"raw"`
		} `json:"table"`
	} `json:"ata_smart_attributes"`
	NVMe *struct {
		Warning int   `json:"critical_warning"`
		Used    int   `json:"percentage_used"`
		Errors  int64 `json:"media_errors"`
	} `json:"nvme_smart_health_information_log"`
}

// withSmartctl uses the program of smartmontools. The YourBook system has it;
// on other computers it is used if it is there.
func withSmartctl(ctx context.Context) (all []Disk, asleep int, err error) {
	out, err := exec.CommandContext(ctx, "smartctl", "--scan", "--json=c").Output()
	if err != nil {
		return nil, 0, err
	}
	var scan struct {
		Devices []struct {
			Name string `json:"name"`
			Type string `json:"type"`
		} `json:"devices"`
	}
	if err := json.Unmarshal(out, &scan); err != nil {
		return nil, 0, err
	}
	all = []Disk{}
	for _, d := range scan.Devices {
		// "standby" leaves a sleeping drive asleep. The exit code has a bit for
		// each thing that is wrong with the drive, so only the answer counts.
		out, _ := exec.CommandContext(ctx, "smartctl", "--json=c", "--all", "--nocheck=standby", "--device="+d.Type, d.Name).Output()
		var r report
		if json.Unmarshal(out, &r) != nil || r.Model == "" && r.Serial == "" {
			asleep++
			continue
		}
		all = append(all, judge(r))
	}
	if len(all) == 0 && asleep == 0 {
		return nil, 0, errors.New("no drive answered")
	}
	return all, asleep, nil
}

func judge(r report) Disk {
	d := Disk{Name: r.Model, Serial: r.Serial, Size: r.Capacity.Bytes, Health: Unknown, Celsius: r.Temperature.Current, Hours: r.On.Hours}
	if r.Status != nil {
		d.Health = Good
	}
	worse := func(to Health, why string) {
		if d.Health != Failing {
			d.Health = to
		}
		if d.Why != "" {
			d.Why += "; "
		}
		d.Why += why
	}
	// Sectors that were replaced, can't be read, or could not be repaired:
	// drives with any of these fail far more often than others.
	for _, a := range r.ATA.Table {
		if what := map[int]string{5: "replaced", 197: "can't be read for now", 198: "can't be read"}[a.ID]; what != "" && a.Raw.Value > 0 {
			worse(Worn, fmt.Sprintf("%d places on it: %s", a.Raw.Value, what))
		}
	}
	if n := r.NVMe; n != nil {
		if n.Errors > 0 {
			worse(Worn, fmt.Sprintf("%d reading errors", n.Errors))
		}
		if n.Used >= 90 {
			worse(Worn, fmt.Sprintf("%d%% of its expected life is used", n.Used))
		}
		if n.Warning != 0 {
			worse(Failing, "the drive itself gives a warning")
		}
	}
	if r.Status != nil && !r.Status.Passed {
		worse(Failing, "the drive itself expects to fail")
	}
	hot := 60
	if r.NVMe != nil {
		hot = 80 // these run hotter, and slow themselves down in time
	}
	if d.Celsius >= hot {
		worse(Worn, fmt.Sprintf("it is very hot (%d °C)", d.Celsius))
	}
	return d
}

func named(parts ...string) string {
	return strings.Join(strings.Fields(strings.Join(parts, " ")), " ")
}

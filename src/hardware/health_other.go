//go:build !windows

package hardware

import (
	"context"
	"encoding/json"
	"os/exec"
	"runtime"
)

// systemDisks asks macOS, which judges its drives itself. Linux needs smartctl.
func systemDisks(ctx context.Context) []Disk {
	all := []Disk{}
	if runtime.GOOS != "darwin" {
		return all
	}
	out, err := exec.CommandContext(ctx, "system_profiler", "-json", "SPNVMeDataType", "SPSerialATADataType").Output()
	if err != nil {
		return all
	}
	type item struct {
		Name   string `json:"_name"`
		Model  string `json:"device_model"`
		Serial string `json:"device_serial"`
		State  string `json:"smart_status"`
		Size   int64  `json:"size_in_bytes"`
		Items  []item `json:"_items"`
	}
	var found map[string][]item
	if json.Unmarshal(out, &found) != nil {
		return all
	}
	var walk func([]item)
	walk = func(list []item) {
		for _, i := range list {
			walk(i.Items)
			if i.State == "" {
				continue
			}
			d := Disk{Name: named(i.Model), Serial: named(i.Serial), Size: i.Size, Health: Unknown}
			if i.State == "Verified" {
				d.Health = Good
			} else if i.State == "Failing" {
				d.Health, d.Why = Failing, "macOS says it is failing"
			}
			if d.Name == "" {
				d.Name = named(i.Name)
			}
			all = append(all, d)
		}
	}
	for _, list := range found {
		walk(list)
	}
	return all
}

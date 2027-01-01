//go:build (linux && !android) || darwin

package awake

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const can = true

// hold uses the system's own program, which lets go when YourBook ends.
func hold(ctx context.Context) {
	name, args := "systemd-inhibit", []string{"--what=sleep:idle", "--who=YourBook", "--why=This computer is a YourBook box", "--mode=block", "cat"}
	if runtime.GOOS == "darwin" {
		name, args = "caffeinate", []string{"-s", "cat"} // -s: only while plugged in
	}
	for ctx.Err() == nil {
		if onBattery() {
			select {
			case <-ctx.Done():
			case <-time.After(time.Minute):
			}
			continue
		}
		plugged, unplugged := context.WithCancel(ctx)
		go func() {
			for plugged.Err() == nil {
				select {
				case <-plugged.Done():
				case <-time.After(time.Minute):
					if onBattery() {
						unplugged()
					}
				}
			}
		}()
		cmd := exec.CommandContext(plugged, name, args...)
		// "cat" ends when its input closes, even if YourBook is killed.
		in, err := cmd.StdinPipe()
		if err != nil || cmd.Start() != nil {
			unplugged()
			return
		}
		began := time.Now()
		_ = cmd.Wait()
		in.Close()
		unplugged()
		if time.Since(began) < 50*time.Second {
			return // not allowed here
		}
	}
}

// onBattery looks at what Linux says. On a Mac, caffeinate does that itself.
func onBattery() bool {
	all, _ := filepath.Glob("/sys/class/power_supply/*/status")
	for _, file := range all {
		dir := filepath.Dir(file)
		if kind(dir, "type") == "Battery" && kind(dir, "scope") != "Device" && kind(dir, "status") == "Discharging" {
			return true
		}
	}
	return false
}

func kind(dir, name string) string {
	data, _ := os.ReadFile(filepath.Join(dir, name)) // not every one has all of them
	return strings.TrimSpace(string(data))
}

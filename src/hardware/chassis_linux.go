package hardware

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// The fans of a NAS are run by its own board, which keeps working whatever the
// system does, so YourBook doesn't touch them. It reads how hot the machine is,
// and does less when that is too much. Lights are used where Linux knows them.

// hottest gives the temperature of the hottest part, in °C, or 0.
func hottest() int {
	top := 0
	for _, pattern := range []string{"/sys/class/thermal/thermal_zone*/temp", "/sys/class/hwmon/hwmon*/temp*_input"} {
		all, _ := filepath.Glob(pattern)
		for _, f := range all {
			n, err := strconv.Atoi(line(f))
			if n /= 1000; err == nil && n > top && n < 130 { // more is a broken sensor
				top = n
			}
		}
	}
	return top
}

// statusLight blinks when a drive needs attention, and is steady otherwise. It
// is only for machines that are a YourBook box and nothing else.
func statusLight(alarm bool) {
	all, _ := filepath.Glob("/sys/class/leds/*")
	for _, led := range all {
		name := strings.ToLower(filepath.Base(led))
		if !strings.HasSuffix(name, ":status") && !strings.HasSuffix(name, ":power") && name != "act" && name != "pwr" {
			continue
		}
		trigger := "default-on"
		if alarm {
			trigger = "timer"
		} else if name == "act" {
			trigger = "mmc0"
		}
		_ = os.WriteFile(led+"/trigger", []byte(trigger), 0) // a light that can't is no problem
	}
}

package hardware

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

func look(c *Computer) {
	if data, err := os.ReadFile("/proc/cpuinfo"); err == nil {
		for line := range strings.Lines(string(data)) {
			key, value, _ := strings.Cut(line, ":")
			switch key = strings.TrimSpace(key); {
			case key == "model name" && c.CPU == "", key == "Model", key == "Hardware" && c.CPU == "":
				c.CPU = strings.TrimSpace(value)
			}
		}
	}
	if data, err := os.ReadFile("/proc/meminfo"); err == nil {
		if f := strings.Fields(string(data)); len(f) > 1 {
			n, _ := strconv.ParseInt(f[1], 10, 64)
			c.Memory = n << 10
		}
	}
	makers := map[string]string{"0x8086": "Intel", "0x10de": "NVIDIA", "0x1002": "AMD"}
	cards, _ := filepath.Glob("/sys/class/drm/card?/device/vendor")
	for _, card := range cards {
		if maker := makers[line(card)]; maker != "" && !strings.Contains(c.Graphics, maker) {
			c.Graphics = strings.TrimSpace(c.Graphics + " " + maker)
		}
	}
}

func line(path string) string {
	data, _ := os.ReadFile(path)
	return strings.TrimSpace(string(data))
}

func lookPower(c *Computer) {
	all, _ := filepath.Glob("/sys/class/power_supply/*")
	battery, mains := false, false
	for _, p := range all {
		switch line(p + "/type") {
		case "Battery":
			// Mice and keyboards have one too, but not for the whole system.
			if line(p+"/scope") != "Device" {
				battery = true
				state := line(p + "/status")
				mains = mains || state == "Charging" || state == "Full" || state == "Not charging"
			}
		case "Mains", "USB":
			mains = mains || line(p+"/online") == "1"
		}
	}
	c.Battery, c.OnPower = battery, !battery || mains
}

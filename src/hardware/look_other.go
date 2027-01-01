//go:build !linux && !windows

package hardware

import (
	"os/exec"
	"strconv"
	"strings"
)

// look asks sysctl, which macOS and the BSDs have.
func look(c *Computer) {
	ask := func(name string) string {
		out, _ := exec.Command("sysctl", "-n", name).Output()
		return strings.TrimSpace(string(out))
	}
	if c.CPU = ask("machdep.cpu.brand_string"); c.CPU == "" {
		c.CPU = ask("hw.model")
	}
	for _, name := range []string{"hw.memsize", "hw.physmem"} {
		if n, err := strconv.ParseInt(ask(name), 10, 64); err == nil && c.Memory == 0 {
			c.Memory = n
		}
	}
	if strings.HasPrefix(c.CPU, "Apple") {
		c.Graphics = "Apple"
	}
}

func lookPower(c *Computer) {
	out, err := exec.Command("pmset", "-g", "batt").Output()
	if err != nil {
		return
	}
	c.Battery = strings.Contains(string(out), "InternalBattery")
	c.OnPower = !c.Battery || strings.Contains(string(out), "AC Power")
}

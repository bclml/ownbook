//go:build !windows && !android

package netinfo

import (
	"context"
	"os/exec"
	"strings"
	"time"
)

// Only Linux desktops with NetworkManager can say.
func metered() bool {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "nmcli", "-g", "GENERAL.METERED", "device", "show").Output()
	return err == nil && strings.Contains("\n"+string(out), "\nyes")
}

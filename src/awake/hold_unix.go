//go:build (linux && !android) || darwin

package awake

import (
	"context"
	"os/exec"
	"runtime"
	"time"
)

const can = true

// hold uses the system's own program, which lets go when Ownbook ends.
func hold(ctx context.Context) {
	name, args := "systemd-inhibit", []string{"--what=sleep:idle", "--who=Ownbook", "--why=This computer is an Ownbook box", "--mode=block", "cat"}
	if runtime.GOOS == "darwin" {
		name, args = "caffeinate", []string{"-s", "cat"} // -s: only while plugged in
	}
	for ctx.Err() == nil {
		cmd := exec.CommandContext(ctx, name, args...)
		// "cat" ends when its input closes, even if Ownbook is killed.
		in, err := cmd.StdinPipe()
		if err != nil || cmd.Start() != nil {
			return
		}
		began := time.Now()
		_ = cmd.Wait()
		in.Close()
		if time.Since(began) < time.Minute {
			return // not allowed here
		}
	}
}

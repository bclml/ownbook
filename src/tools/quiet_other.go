//go:build !windows

package tools

import "os/exec"

// quiet puts "nice" in front, which makes a program give way to others.
func quiet(cmd *exec.Cmd) {
	if nice, err := exec.LookPath("nice"); err == nil {
		cmd.Args = append([]string{"nice", "-n", "10", cmd.Path}, cmd.Args[1:]...)
		cmd.Path = nice
	}
}

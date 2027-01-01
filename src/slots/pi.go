package slots

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
)

// A Raspberry Pi has no GRUB. Its firmware reads config.txt at every start, and
// tryboot.txt instead when Linux asks for it while restarting, just once. So
// config.txt names the copy that works, and tryboot.txt the one to try.
const (
	piConfig = "/boot/stick/config.txt"
	piOnce   = "/boot/stick/tryboot.txt"
	piFiles  = "/usr/local/lib/yourbook/pi-files"
)

func isPi() bool {
	_, err := os.Stat(piConfig)
	return err == nil
}

// piWith changes which folder the firmware uses.
func piWith(config, slot string) string {
	var b strings.Builder
	for line := range strings.Lines(config) {
		if strings.HasPrefix(line, "os_prefix=") {
			line = "os_prefix=" + slot + "/\n"
		}
		b.WriteString(line)
	}
	return b.String()
}

// put replaces a small file so that a power cut leaves the old or the new one.
func put(file, text string) error {
	f, err := os.Create(file + ".new")
	if err != nil {
		return err
	}
	_, err = f.WriteString(text)
	if err = errors.Join(err, f.Sync(), f.Close()); err != nil {
		return err
	}
	return os.Rename(file+".new", file)
}

func piKeep(slot string) error {
	old, err := os.ReadFile(piConfig)
	if err != nil {
		return err
	}
	if text := piWith(string(old), slot); text != string(old) {
		if err := put(piConfig, text); err != nil {
			return err
		}
	}
	return piForget()
}

func piForget() error {
	if err := os.Remove(piOnce); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// piTry takes the new system's own start files out of it.
func piTry(ctx context.Context, device, slot string) error {
	dir, err := os.MkdirTemp("/run/yourbook", "new-system")
	if err != nil {
		return err
	}
	defer os.Remove(dir)
	if out, err := exec.CommandContext(ctx, "mount", "-o", "ro", device, dir).CombinedOutput(); err != nil {
		return fmt.Errorf("open the new system: %s", strings.TrimSpace(string(out)))
	}
	out, err := exec.CommandContext(ctx, piFiles, dir, "/boot/stick", slot).CombinedOutput()
	if err != nil {
		err = fmt.Errorf("prepare the new system: %s", strings.TrimSpace(string(out)))
	}
	if err = errors.Join(err, exec.Command("umount", dir).Run()); err != nil {
		return err
	}
	config, err := os.ReadFile(piConfig)
	if err != nil {
		return err
	}
	return put(piOnce, piWith(string(config), slot)+"cmdline=try.txt\n")
}

// Restart restarts the machine, and tries a new system if there is one.
func Restart() error {
	if _, err := os.Stat(piOnce); err == nil {
		return exec.Command("systemctl", "reboot", "--reboot-argument=0 tryboot").Run()
	}
	return exec.Command("systemctl", "reboot").Run()
}

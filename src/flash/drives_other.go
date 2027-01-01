//go:build !windows && !linux

package flash

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
)

func plist(ctx context.Context, into any, args ...string) error {
	out, err := exec.CommandContext(ctx, "diskutil", args...).Output()
	if err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, "plutil", "-convert", "json", "-o", "-", "-")
	cmd.Stdin = bytes.NewReader(out)
	if out, err = cmd.Output(); err != nil {
		return err
	}
	return json.Unmarshal(out, into)
}

func drives(ctx context.Context) ([]Drive, error) {
	if runtime.GOOS != "darwin" {
		return nil, errors.New("drives can be made on Windows, macOS and Linux")
	}
	var list struct {
		WholeDisks []string
	}
	if err := plist(ctx, &list, "list", "-plist", "external", "physical"); err != nil {
		return nil, err
	}
	all := []Drive{}
	for _, name := range list.WholeDisks {
		var d struct {
			MediaName, DeviceIdentifier, BusProtocol string
			TotalSize                                int64
			Internal                                 bool
		}
		if plist(ctx, &d, "info", "-plist", name) != nil || d.Internal {
			continue
		}
		// rdisk is the same drive without macOS's memory in between: much faster.
		all = append(all, Drive{ID: "/dev/r" + name, Name: strings.TrimSpace(d.MediaName), Serial: d.BusProtocol, Size: d.TotalSize})
	}
	return all, nil
}

func erase(ctx context.Context, d Drive) (*os.File, error) {
	if err := exec.CommandContext(ctx, "diskutil", "unmountDisk", "force", strings.Replace(d.ID, "/dev/r", "/dev/", 1)).Run(); err != nil {
		return nil, errors.New("the drive is in use; close what is using it")
	}
	return os.OpenFile(d.ID, os.O_RDWR, 0)
}

func finish(ctx context.Context, d Drive) error {
	_ = exec.CommandContext(ctx, "diskutil", "eject", strings.Replace(d.ID, "/dev/r", "/dev/", 1)).Run()
	return nil
}

func asAdministrator(ctx context.Context, program string, args ...string) error {
	words := []string{"'" + strings.ReplaceAll(program, "'", `'\''`) + "'"}
	for _, a := range args {
		words = append(words, "'"+strings.ReplaceAll(a, "'", `'\''`)+"'")
	}
	return exec.CommandContext(ctx, "osascript", "-e", "do shell script "+strconv.Quote(strings.Join(words, " "))+" with administrator privileges").Run()
}

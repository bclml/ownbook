package flash

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"slices"
	"strings"
)

type device struct {
	Path     string   `json:"path"`
	Kind     string   `json:"type"`
	Model    string   `json:"model"`
	Serial   string   `json:"serial"`
	Size     int64    `json:"size"`
	Bus      string   `json:"tran"`
	Mounted  []string `json:"mountpoints"`
	Children []device `json:"children"`
}

func (d device) mounts() (all []string) {
	for _, m := range d.Mounted {
		if m != "" {
			all = append(all, m)
		}
	}
	for _, c := range d.Children {
		all = append(all, c.mounts()...)
	}
	return all
}

func look(ctx context.Context) ([]device, error) {
	out, err := exec.CommandContext(ctx, "lsblk", "--json", "--bytes", "--output", "PATH,TYPE,MODEL,SERIAL,SIZE,TRAN,MOUNTPOINTS").Output()
	if err != nil {
		return nil, err
	}
	var list struct {
		Devices []device `json:"blockdevices"`
	}
	return list.Devices, json.Unmarshal(out, &list)
}

// A drive that holds any part of this computer's own system is never offered.
var own = []string{"/", "/boot", "/boot/efi", "/home", "/usr", "/var", "/srv", "[SWAP]"}

func drives(ctx context.Context) ([]Drive, error) {
	list, err := look(ctx)
	if err != nil {
		return nil, err
	}
	all := []Drive{}
	for _, d := range list {
		card := strings.HasPrefix(d.Path, "/dev/mmcblk") && !strings.Contains(d.Path, "boot")
		if d.Kind != "disk" || d.Bus != "usb" && !card || slices.ContainsFunc(d.mounts(), func(m string) bool { return slices.Contains(own, m) }) {
			continue
		}
		all = append(all, Drive{ID: d.Path, Name: strings.TrimSpace(d.Model), Serial: strings.TrimSpace(d.Serial), Size: d.Size})
	}
	return all, nil
}

func erase(ctx context.Context, d Drive) (*os.File, error) {
	list, err := look(ctx)
	if err != nil {
		return nil, err
	}
	for _, o := range list {
		if o.Path != d.ID {
			continue
		}
		for _, m := range o.mounts() {
			if err := exec.CommandContext(ctx, "umount", m).Run(); err != nil {
				return nil, errors.New("the drive is in use; close what is using it")
			}
		}
	}
	return os.OpenFile(d.ID, os.O_RDWR|os.O_EXCL, 0)
}

func finish(ctx context.Context, d Drive) error {
	_ = exec.CommandContext(ctx, "partprobe", d.ID).Run() // only refreshes what is shown
	return nil
}

func asAdministrator(ctx context.Context, program string, args ...string) error {
	return exec.CommandContext(ctx, "pkexec", append([]string{program}, args...)...).Run()
}

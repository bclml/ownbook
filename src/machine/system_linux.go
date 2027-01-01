package machine

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/bclml/ownbook/src/olddisks"
	"github.com/bclml/ownbook/src/store"
)

// These match scripts/system, which builds the stick.
const (
	marker     = "/etc/ownbook-system" // exists only on the Ownbook system
	stickLabel = "ownbook-data"        // the stick's own storage
	diskLabel  = "ownbook-disks"       // the storage made by Replace
	dosFile    = "/run/ownbook-dos"    // the drive and part the system is on, by name
	movedFile  = "/run/ownbook/stick/moved-to"
	holdAt     = "/run/ownbook/hold"
	oldAt      = "/run/ownbook/old"
)

type computer struct {
	undo []func() error // for Shut, newest last
}

// ThisComputer returns the real thing. It refuses to work on any other Linux.
func ThisComputer() (System, error) {
	if _, err := os.Stat(marker); err != nil {
		return nil, errors.New("this works only on the Ownbook system")
	}
	return &computer{}, nil
}

func command(name string, args ...string) (string, error) {
	out, err := exec.Command(name, args...).Output()
	if err != nil {
		why := err.Error()
		var exit *exec.ExitError
		if errors.As(err, &exit) && len(exit.Stderr) > 0 {
			why = strings.TrimSpace(string(exit.Stderr))
		}
		return "", fmt.Errorf("%s: %s", name, why)
	}
	return strings.TrimSpace(string(out)), nil
}

// device is a line of lsblk.
type device struct {
	Path     string   `json:"path"`
	Kind     string   `json:"type"`
	FS       string   `json:"fstype"`
	Label    string   `json:"label"`
	UUID     string   `json:"uuid"`
	Size     int64    `json:"size"`
	Model    string   `json:"model"`
	Children []device `json:"children"`
}

// devices asks for NAME although it isn't used: without it lsblk doesn't put the
// parts of a disk inside that disk, but next to it.
func devices(paths ...string) ([]device, error) {
	out, err := command("lsblk", append([]string{"--json", "--bytes", "--output", "NAME,PATH,TYPE,FSTYPE,LABEL,UUID,SIZE,MODEL"}, paths...)...)
	if err != nil {
		return nil, err
	}
	var list struct {
		Devices []device `json:"blockdevices"`
	}
	err = json.Unmarshal([]byte(out), &list)
	return list.Devices, err
}

func (d device) has(label string) bool {
	return d.Label == label || slices.ContainsFunc(d.Children, func(c device) bool { return c.has(label) })
}

// ours lists the disks that belong to the Ownbook system itself.
func ours() (map[string]bool, error) {
	list, err := devices()
	if err != nil {
		return nil, err
	}
	out, stick := map[string]bool{}, false
	_, moved := os.Stat(movedFile)
	dos, _ := os.ReadFile(dosFile) // only there when it was started from DOS
	for _, d := range list {
		if d.Kind == "part" { // then no disk would be known by what is on it
			return nil, errors.New("can't tell which part belongs to which disk")
		}
		mine := d.has(stickLabel) || slices.Contains(strings.Fields(string(dos)), filepath.Base(d.Path))
		stick = stick || mine
		out[d.Path] = mine || moved == nil && d.has(diskLabel)
	}
	if !stick {
		// Without this, the stick itself could be taken for an old disk.
		return nil, errors.New("can't tell which disk Ownbook started from")
	}
	return out, nil
}

func (c *computer) Disks() ([]olddisks.Disk, error) {
	mine, err := ours()
	if err != nil {
		return nil, err
	}
	all, err := olddisks.Disks()
	return slices.DeleteFunc(all, func(d olddisks.Disk) bool { return mine[d.Path] }), err
}

// writable are the kinds of drives that can take files this large.
var writable = []string{"ext4", "xfs", "btrfs", "ntfs", "exfat"}

func (c *computer) Volumes() ([]Volume, error) {
	mine, err := ours()
	if err != nil {
		return nil, err
	}
	list, err := devices()
	if err != nil {
		return nil, err
	}
	out := []Volume{}
	for _, disk := range list {
		if disk.Kind != "disk" || mine[disk.Path] {
			continue
		}
		for _, d := range append([]device{disk}, disk.Children...) {
			if d.UUID != "" && slices.Contains(writable, d.FS) {
				name := strings.TrimSpace(d.Label + " " + disk.Model)
				out = append(out, Volume{ID: d.UUID, Name: name, Free: d.Size, Disk: disk.Path})
			}
		}
	}
	return out, nil
}

func (c *computer) Hold(v Volume) (string, error) {
	volumes, err := c.Volumes()
	if err != nil {
		return "", err
	}
	// Copies of a drive share its ID, so there must be exactly one.
	found := slices.DeleteFunc(volumes, func(o Volume) bool { return o.ID != v.ID })
	if len(found) != 1 {
		return "", errors.New("the drive for the copy is not connected, or there are two that look the same")
	}
	if found[0].Disk != v.Disk {
		return "", errors.New("the drive for the copy has moved to another connector; choose it again")
	}
	list, err := devices(v.Disk)
	if err != nil {
		return "", err
	}
	path, kind := "", ""
	for _, d := range append(list, list[0].Children...) {
		if d.UUID == v.ID {
			path, kind = d.Path, d.FS
		}
	}
	if path == "" {
		return "", errors.New("the drive for the copy is not connected")
	}
	// It can be open already, or another drive that was chosen before.
	if open, err := command("findmnt", "--noheadings", "--output", "SOURCE", "--mountpoint", holdAt); err == nil && open != "" {
		if open == path {
			return holdAt, nil
		}
		if _, err := command("umount", holdAt); err != nil {
			return "", err
		}
	}
	// The system write-protects every disk when it starts. Only this one is
	// let go: the disk first, then the part that is used.
	for _, p := range []string{v.Disk, path} {
		if _, err := command("blockdev", "--setrw", p); err != nil {
			return "", err
		}
	}
	if kind == "ntfs" {
		kind = "ntfs3"
	}
	if err := os.MkdirAll(holdAt, 0o700); err != nil {
		return "", err
	}
	_, err = command("mount", "-t", kind, "-o", "noatime,nosuid,nodev,noexec", path, holdAt)
	return holdAt, err
}

func (c *computer) Shut() error {
	for len(c.undo) > 0 {
		last := len(c.undo) - 1
		if err := c.undo[last](); err != nil {
			return err
		}
		c.undo = c.undo[:last]
	}
	return nil
}

func (c *computer) later(name string, args ...string) {
	c.undo = append(c.undo, func() error { _, err := command(name, args...); return err })
}

// Open puts the copies together the way the old system did (RAID, LVM), and
// opens every file system in them. Each layer is read-only.
func (c *computer) Open(images []string) ([]Folder, error) {
	if err := c.Shut(); err != nil {
		return nil, err
	}
	loops := []string{}
	for _, image := range images {
		loop, err := command("losetup", "--read-only", "--partscan", "--find", "--show", image)
		if err != nil {
			return nil, err
		}
		c.later("losetup", "--detach", loop)
		loops = append(loops, loop)
	}
	if _, err := command("udevadm", "settle"); err != nil {
		return nil, err
	}
	// The old disks are still connected and look exactly the same, so every
	// tool is told to look only at the copies.
	config, err := os.CreateTemp("", "mdadm")
	if err != nil {
		return nil, err
	}
	defer os.Remove(config.Name())
	if _, err := config.WriteString("DEVICE /dev/loop*\nAUTO +all\nHOMEHOST <ignore>\n"); err != nil {
		return nil, err
	}
	if err := config.Close(); err != nil {
		return nil, err
	}
	// mdadm also fails when there is no RAID, or for one of several. Anything
	// that stays unopened is reported below.
	said, _ := exec.Command("mdadm", "--assemble", "--scan", "--readonly", "--run", "--verbose", "--config="+config.Name()).CombinedOutput()
	if arrays, err := filepath.Glob("/sys/block/md*"); err == nil {
		for _, a := range arrays {
			c.later("mdadm", "--stop", "/dev/"+filepath.Base(a))
		}
	}
	only := `devices { use_devicesfile=0 filter=["a|^/dev/loop|","a|^/dev/md|","r|.*|"] }`
	if groups, err := command("vgs", "--config", only, "--noheadings", "--options", "vg_name"); err == nil {
		for _, group := range strings.Fields(groups) {
			lock := fmt.Sprintf(`%s activation { read_only_volume_list=["%s"] }`, only, group)
			if _, err := command("vgchange", "--config", lock, "--activate", "y", "--activationmode", "degraded", group); err == nil {
				c.later("vgchange", "--config", only, "--activate", "n", group)
			}
		}
	}
	if _, err := command("udevadm", "settle"); err != nil {
		return nil, err
	}
	list, err := devices(loops...)
	if err != nil {
		return nil, err
	}
	return c.show(list, why(string(said)))
}

// why is the last part of what a tool said, for a message.
func why(said string) string {
	said = strings.Join(strings.FieldsFunc(said, func(r rune) bool { return r == '\n' || r == '\r' }), "; ")
	if said == "" {
		return ""
	}
	return " (" + said[max(0, len(said)-600):] + ")"
}

// show opens every file system under these devices.
func (c *computer) show(list []device, why string) ([]Folder, error) {
	// Btrfs remembers every disk it has seen by ID. Forget the old disks, or
	// it could open those instead of the copies.
	_, _ = command("btrfs", "device", "scan", "--forget")
	out, seen := []Folder{}, map[string]bool{}
	var members []string // parts of Btrfs volumes
	var walk func([]device, func(device))
	walk = func(list []device, do func(device)) {
		for _, d := range list {
			do(d)
			walk(d.Children, do)
		}
	}
	walk(list, func(d device) {
		if d.FS == "btrfs" && !slices.Contains(members, d.Path) {
			members = append(members, d.Path)
			_, _ = command("btrfs", "device", "scan", d.Path)
		}
	})
	walk(list, func(d device) {
		key := d.Path
		if d.FS == "btrfs" {
			key = d.UUID // one volume can be on several disks
		}
		if seen[key] {
			return
		}
		seen[key] = true
		options := ""
		switch d.FS {
		case "":
			if d.Kind == "part" && len(d.Children) == 0 && d.Size > 64<<20 {
				out = append(out, Folder{Name: d.Path, Problem: "Ownbook doesn't know what is on this part of the disk"})
			}
			return
		case "swap":
			return
		case "linux_raid_member", "LVM2_member":
			if len(d.Children) == 0 {
				out = append(out, Folder{Name: d.Path, Problem: "it is one part of a group of disks that could not be put together" + why})
			}
			return
		case "ext2", "ext3", "ext4":
			options = ",noload"
		case "xfs":
			options = ",norecovery,nouuid"
		case "btrfs":
			options = ",rescue=nologreplay"
		case "vfat", "exfat", "squashfs", "iso9660", "ntfs":
		default:
			out = append(out, Folder{Name: d.Path, Problem: "Ownbook can't open " + d.FS + " yet"})
			return
		}
		kind := d.FS
		if kind == "ntfs" {
			kind = "ntfs3"
		}
		name := strings.Trim(strings.Map(plain, d.Label), "-")
		if base := filepath.Base(d.Path); name == "" || slices.ContainsFunc(out, func(f Folder) bool { return f.Name == name }) {
			name = strings.Trim(name+"-"+base, "-")
		}
		at := filepath.Join(oldAt, name)
		err := os.MkdirAll(at, 0o700)
		if err == nil {
			_, err = command("mount", "-t", kind, "-o", "ro,nosuid,nodev,noexec"+options, d.Path, at)
		}
		if err != nil {
			out = append(out, Folder{Name: name, Problem: err.Error()})
			return
		}
		c.later("umount", at)
		out = append(out, Folder{Name: name, Path: at})
	})
	return out, nil
}

func plain(r rune) rune {
	if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' {
		return r
	}
	return '-'
}

// Replace ERASES the disks. Two or more keep two copies of everything, so one
// can fail.
func (c *computer) Replace(paths []string) error {
	known, err := c.Disks()
	if err != nil {
		return err
	}
	for _, p := range paths {
		if !slices.ContainsFunc(known, func(d olddisks.Disk) bool { return d.Path == p }) {
			return fmt.Errorf("%s is not one of the old disks", p)
		}
		// Refuses a disk that is in use, such as the one with the copy.
		if _, err := olddisks.Describe(p); err != nil {
			return err
		}
	}
	for _, p := range paths {
		if _, err := command("blockdev", "--setrw", p); err != nil {
			return err
		}
	}
	args := []string{"--force", "--label", diskLabel, "--data", "single", "--metadata", "dup"}
	if len(paths) > 1 {
		args = []string{"--force", "--label", diskLabel, "--data", "raid1", "--metadata", "raid1"}
	}
	if _, err := command("mkfs.btrfs", append(args, paths...)...); err != nil {
		return err
	}
	id, err := command("blkid", "--probe", "--match-tag", "UUID", "--output", "value", paths[0])
	if err != nil {
		return err
	}
	// The next start moves the box's own files from the stick to the disks.
	return store.Replace(movedFile, []byte(id+"\n"))
}

func (c *computer) Restart() error { _, err := command("systemctl", "reboot"); return err }

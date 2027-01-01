package olddisks

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

// Disks lists the whole disks in this machine.
func Disks() ([]Disk, error) { return disksIn("/sys/block") }

func disksIn(dir string) ([]Disk, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var out []Disk
	for _, e := range entries {
		// Left out: what Linux builds itself on top of disks, and CD drives.
		made := false
		for _, kind := range []string{"loop", "ram", "zram", "dm-", "md", "sr", "fd", "nbd"} {
			made = made || strings.HasPrefix(e.Name(), kind)
		}
		at := filepath.Join(dir, e.Name())
		blocks, err := strconv.ParseInt(line(at, "size"), 10, 64)
		if made || err != nil || blocks <= 0 {
			continue
		}
		d := Disk{Path: "/dev/" + e.Name(), Size: blocks * 512, Model: line(at, "device/model"), Removable: line(at, "removable") == "1"}
		if d.Serial = line(at, "device/serial"); d.Serial == "" {
			d.Serial = line(at, "serial")
		}
		if page, err := os.ReadFile(filepath.Join(at, "device/vpd_pg80")); d.Serial == "" && err == nil && len(page) > 4 {
			d.Serial = strings.TrimSpace(strings.Trim(string(page[4:]), "\x00"))
		}
		if d.Serial == "" {
			d.Serial = line(at, "device/wwid")
		}
		out = append(out, d)
	}
	return out, nil
}

func line(dir, name string) string {
	data, _ := os.ReadFile(filepath.Join(dir, name))
	return strings.TrimSpace(string(data))
}

// openOld opens a disk for reading. Linux refuses while any part of it is in
// use (mounted, or joined in a RAID), when a copy couldn't be exact.
func openOld(path string) (*os.File, int64, error) { return openWhole(path, os.O_RDONLY) }

func openWhole(path string, how int) (*os.File, int64, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, 0, err
	}
	device := info.Mode()&os.ModeDevice != 0
	if device {
		if info.Mode()&os.ModeCharDevice != 0 {
			return nil, 0, fmt.Errorf("%s is not a disk", path)
		}
		real, err := filepath.EvalSymlinks(path)
		if err != nil {
			return nil, 0, err
		}
		if _, err := os.Stat("/sys/class/block/" + filepath.Base(real) + "/partition"); err == nil {
			return nil, 0, fmt.Errorf("%s is part of a disk; choose the whole disk", path)
		}
		how |= unix.O_EXCL
	} else if !info.Mode().IsRegular() {
		return nil, 0, fmt.Errorf("%s is not a disk", path)
	}
	f, err := os.OpenFile(path, how, 0)
	if errors.Is(err, unix.EBUSY) {
		return nil, 0, fmt.Errorf("%s is in use. Choose a folder on another disk, and disconnect this one first", path)
	}
	if err != nil {
		return nil, 0, err
	}
	length, err := f.Seek(0, io.SeekEnd)
	if err != nil {
		return nil, 0, errors.Join(err, f.Close())
	}
	return f, length, nil
}

func openTarget(path string, need int64) (*os.File, error) {
	if info, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		return newFile(path, need)
	} else if err != nil {
		return nil, err
	} else if info.Mode()&os.ModeDevice == 0 {
		return nil, fmt.Errorf("%s already exists", path)
	}
	f, length, err := openWhole(path, os.O_RDWR)
	if err != nil {
		return nil, err
	}
	if length < need {
		return nil, errors.Join(fmt.Errorf("%s is smaller than the old disk", path), f.Close())
	}
	return f, nil
}

func forget(f *os.File) { _ = unix.Fadvise(int(f.Fd()), 0, 0, unix.FADV_DONTNEED) }

func freeSpace(folder string) (int64, error) {
	var s unix.Statfs_t
	if err := unix.Statfs(folder, &s); err != nil {
		return 0, err
	}
	return int64(s.Bavail) * int64(s.Bsize), nil
}

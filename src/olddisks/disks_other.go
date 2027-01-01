//go:build !linux

package olddisks

import (
	"errors"
	"os"
)

// Real disks are only handled on Linux, which the YourBook system for NAS
// devices uses. Elsewhere this works with disk images, for testing.

// Disks is not available here.
func Disks() ([]Disk, error) {
	return nil, errors.New("looking at whole disks works only on Linux")
}

func openOld(path string) (*os.File, int64, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, 0, err
	}
	if !info.Mode().IsRegular() {
		return nil, 0, errors.New("whole disks work only on Linux")
	}
	f, err := os.Open(path)
	return f, info.Size(), err
}

func openTarget(path string, need int64) (*os.File, error) { return newFile(path, need) }

func forget(*os.File) {}

func freeSpace(string) (int64, error) { return 1 << 62, nil }

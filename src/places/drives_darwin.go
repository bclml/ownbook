package places

import (
	"os"
	"path/filepath"
	"slices"
)

func drives() []string {
	// The computer's own drive appears here as a link, which mounted leaves out.
	return slices.DeleteFunc(mounted("/Volumes"), func(p string) bool {
		target, err := os.Readlink(p)
		return err == nil && target == "/"
	})
}

func driveName(path string) string { return filepath.Base(path) }

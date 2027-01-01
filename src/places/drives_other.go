//go:build !windows && !darwin && !android

package places

import (
	"os"
	"path/filepath"
)

func drives() []string {
	user := filepath.Base(os.Getenv("HOME"))
	return mounted("/media/"+user, "/run/media/"+user, "/mnt")
}

func driveName(path string) string { return filepath.Base(path) }

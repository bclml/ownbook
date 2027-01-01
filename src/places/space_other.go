//go:build !windows && !openbsd && !netbsd

package places

import "golang.org/x/sys/unix"

// Free is how many bytes can still be written in a folder's drive.
func Free(path string) (int64, error) {
	var s unix.Statfs_t
	if err := unix.Statfs(path, &s); err != nil {
		return 0, err
	}
	return int64(s.Bavail) * int64(s.Bsize), nil
}

package places

import "golang.org/x/sys/unix"

func free(path string) (int64, error) {
	var s unix.Statvfs_t
	if err := unix.Statvfs(path, &s); err != nil {
		return 0, err
	}
	return int64(s.Bavail * s.Frsize), nil
}

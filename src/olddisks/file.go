package olddisks

import "os"

// newFile makes the file for putting a disk back into an image. It never
// replaces a file.
func newFile(path string, size int64) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return nil, err
	}
	return f, f.Truncate(size)
}

// Describe looks at one disk, or disk image, by its path.
func Describe(path string) (Disk, error) {
	f, size, err := openOld(path)
	if err != nil {
		return Disk{}, err
	}
	return Disk{Path: path, Size: size}, f.Close()
}

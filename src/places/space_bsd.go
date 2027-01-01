//go:build openbsd || netbsd

package places

// Free is how many bytes can still be written in a folder's drive.
func Free(path string) (int64, error) { return free(path) }

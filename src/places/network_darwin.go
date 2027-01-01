package places

import "golang.org/x/sys/unix"

// Network lists network drives that are connected now.
func Network() []Folder {
	out := []Folder{}
	n, err := unix.Getfsstat(nil, unix.MNT_NOWAIT)
	if err != nil {
		return out
	}
	all := make([]unix.Statfs_t, n)
	if n, err = unix.Getfsstat(all, unix.MNT_NOWAIT); err != nil {
		return out
	}
	for _, m := range all[:min(n, len(all))] {
		switch unix.ByteSliceToString(m.Fstypename[:]) {
		case "smbfs", "nfs", "afpfs", "webdav":
			out = append(out, Folder{Name: shareName(unix.ByteSliceToString(m.Mntfromname[:])), Path: unix.ByteSliceToString(m.Mntonname[:])})
		}
	}
	return out
}

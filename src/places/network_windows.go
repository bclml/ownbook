package places

import (
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var getConnection = windows.NewLazySystemDLL("mpr.dll").NewProc("WNetGetConnectionW")

// Network lists network drives this computer is set up to use. They are not
// opened here, because one that is off can take a long time to answer.
func Network() []Folder {
	out := []Folder{}
	mask, err := windows.GetLogicalDrives()
	if err != nil {
		return out
	}
	for i := range 26 {
		letter := string(rune('A'+i)) + ":"
		root, err := windows.UTF16PtrFromString(letter + `\`)
		if err != nil || mask&(1<<i) == 0 || windows.GetDriveType(root) != windows.DRIVE_REMOTE {
			continue
		}
		f := Folder{Name: "Drive " + letter[:1], Path: letter + `\`}
		// The server's own name still works if the letter changes.
		name, err := windows.UTF16PtrFromString(letter)
		buf := make([]uint16, 1024)
		size := uint32(len(buf))
		if err == nil && getConnection.Find() == nil {
			if r, _, _ := syscall.SyscallN(getConnection.Addr(), uintptr(unsafe.Pointer(name)), uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size))); r == 0 {
				f.Path = windows.UTF16ToString(buf)
				f.Name = shareName(f.Path)
			}
		}
		out = append(out, f)
	}
	return out
}

package places

import (
	"os"
	"strings"

	"golang.org/x/sys/windows"
)

func drives() []string {
	mask, err := windows.GetLogicalDrives()
	if err != nil {
		return nil
	}
	out := []string{}
	for i := range 26 {
		root := string(rune('A'+i)) + `:\`
		if mask&(1<<i) == 0 || strings.EqualFold(root[:2], os.Getenv("SystemDrive")) {
			continue
		}
		name, err := windows.UTF16PtrFromString(root)
		if err != nil {
			continue
		}
		// Network drives and discs can be slow to answer or read-only.
		if kind := windows.GetDriveType(name); kind != windows.DRIVE_FIXED && kind != windows.DRIVE_REMOVABLE {
			continue
		}
		if _, err := os.Stat(root); err == nil {
			out = append(out, root)
		}
	}
	return out
}

func driveName(path string) string { return "Drive " + path[:1] }

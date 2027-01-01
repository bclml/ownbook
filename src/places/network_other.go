//go:build !windows && !darwin

package places

import (
	"os"
	"strings"
)

// Network lists network drives that are connected now.
func Network() []Folder {
	table, err := os.ReadFile("/proc/self/mounts")
	if err != nil {
		return []Folder{}
	}
	return networkMounts(string(table))
}

func networkMounts(table string) []Folder {
	out := []Folder{}
	unescape := strings.NewReplacer(`\040`, " ", `\011`, "\t", `\012`, "\n", `\134`, `\`)
	for line := range strings.Lines(table) {
		fields := strings.Fields(line)
		if len(fields) < 3 {
			continue
		}
		switch fields[2] {
		case "cifs", "smb3", "nfs", "nfs4", "fuse.sshfs", "davfs", "fuse.rclone":
			out = append(out, Folder{Name: shareName(unescape.Replace(fields[0])), Path: unescape.Replace(fields[1])})
		}
	}
	return out
}

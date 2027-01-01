package places

import (
	"os"
	"path/filepath"
	"strings"
)

// Found is a backup that was already here. YourBook shows these and never
// changes them.
type Found struct {
	Kind     string `json:"kind"`
	Path     string `json:"path"`
	YourBook bool   `json:"yourbook"` // can be restored here
}

const yourbookMarker = "ownbook-backup"

// Backups looks for backups in the places where programs usually put them: two
// folders deep on every drive, and in a few folders of this person.
func Backups() []Found {
	out := []Found{}
	seen := map[string]bool{}
	add := func(kind, path string) {
		if !seen[path] && len(out) < 200 {
			seen[path] = true
			out = append(out, Found{Kind: kind, Path: path, YourBook: kind == "YourBook"})
		}
	}
	var look func(dir string, depth int)
	look = func(dir string, depth int) {
		entries, err := os.ReadDir(dir)
		if err != nil || len(entries) > 5000 {
			return // not ours to read, or not a backup drive
		}
		if kind := kindOfFolder(entries); kind != "" {
			add(kind, dir)
			return
		}
		for _, e := range entries {
			path := filepath.Join(dir, e.Name())
			if kind := kindOfName(e.Name(), e.IsDir()); kind != "" {
				add(kind, path)
			} else if e.IsDir() && depth > 0 && !strings.HasPrefix(e.Name(), ".") && !strings.HasPrefix(e.Name(), "$") {
				look(path, depth-1)
			}
		}
	}
	for _, d := range drives() {
		look(d, 2)
	}
	if own, err := os.UserHomeDir(); err == nil {
		look(own, 1)
		for _, phone := range []string{
			filepath.Join(own, "Apple", "MobileSync", "Backup"),
			filepath.Join(os.Getenv("APPDATA"), "Apple Computer", "MobileSync", "Backup"),
			filepath.Join(own, "Library", "Application Support", "MobileSync", "Backup"),
		} {
			if entries, err := os.ReadDir(phone); err == nil && len(entries) > 0 {
				add("iPhone or iPad", phone)
			}
		}
	}
	return out
}

func kindOfFolder(entries []os.DirEntry) string {
	has := map[string]bool{}
	for _, e := range entries {
		has[e.Name()] = true
	}
	switch {
	case has[yourbookMarker]:
		return "YourBook"
	case has["config"] && has["data"] && has["keys"] && has["snapshots"] && has["index"]:
		return "restic"
	case has["config"] && has["data"] && has["README"] && has["nonce"]:
		return "Borg"
	}
	return ""
}

func kindOfName(name string, dir bool) string {
	lower := strings.ToLower(name)
	if dir {
		switch {
		case name == "Backups.backupdb", strings.HasSuffix(lower, ".sparsebundle"), strings.HasSuffix(lower, ".backupbundle"):
			return "Time Machine"
		case name == "FileHistory":
			return "Windows File History"
		case name == "WindowsImageBackup":
			return "Windows system image"
		case strings.HasSuffix(lower, ".hbk"):
			return "Synology Hyper Backup"
		}
		return ""
	}
	switch filepath.Ext(lower) {
	case ".mrimg":
		return "Macrium Reflect"
	case ".tib", ".tibx":
		return "Acronis"
	case ".vbk":
		return "Veeam"
	}
	if strings.HasPrefix(lower, "duplicati-") {
		return "Duplicati"
	}
	return ""
}

package places

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
)

// Cloud lists the folders that other programs keep in step with online storage
// on this computer. Backing those up needs no extra sign-in: the person already
// signed in to the other program.
func Cloud() []Folder {
	out := []Folder{}
	add := func(name, path string) {
		if path == "" || !filepath.IsAbs(path) {
			return
		}
		if info, err := os.Stat(path); err != nil || !info.IsDir() {
			return
		}
		for _, f := range out {
			if strings.EqualFold(f.Path, path) {
				return
			}
		}
		out = append(out, Folder{name, path})
	}
	add("OneDrive", os.Getenv("OneDriveConsumer"))
	add("OneDrive for work", os.Getenv("OneDriveCommercial"))
	add("OneDrive", os.Getenv("OneDrive"))
	own, err := os.UserHomeDir()
	if err != nil {
		return out
	}
	// Dropbox writes down where its folders are.
	for _, dir := range []string{filepath.Join(os.Getenv("LOCALAPPDATA"), "Dropbox"), filepath.Join(os.Getenv("APPDATA"), "Dropbox"), filepath.Join(own, ".dropbox")} {
		data, err := os.ReadFile(filepath.Join(dir, "info.json"))
		if err != nil {
			continue
		}
		var info map[string]struct{ Path string }
		if json.Unmarshal(data, &info) == nil {
			add("Dropbox", info["personal"].Path)
			add("Dropbox for work", info["business"].Path)
		}
	}
	// Google Drive shows up as a drive of its own, or as a folder.
	for _, d := range append(drives(), own) {
		add("Google Drive", filepath.Join(d, "My Drive"))
	}
	add("iCloud Drive", filepath.Join(own, "iCloudDrive"))
	add("iCloud Photos", filepath.Join(own, "Pictures", "iCloud Photos"))
	add("iCloud Drive", filepath.Join(own, "Library", "Mobile Documents", "com~apple~CloudDocs"))
	entries, _ := os.ReadDir(filepath.Join(own, "Library", "CloudStorage"))
	for _, e := range entries {
		path := filepath.Join(own, "Library", "CloudStorage", e.Name())
		switch name, _, _ := strings.Cut(e.Name(), "-"); name {
		case "GoogleDrive":
			add("Google Drive", filepath.Join(path, "My Drive"))
		case "OneDrive":
			add("OneDrive", path)
		case "Dropbox":
			add("Dropbox", path)
		}
	}
	return out
}

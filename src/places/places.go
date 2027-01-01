// Package places finds the folders and drives people usually want, so that
// nobody has to type a path.
package places

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode"
)

// Folder is somewhere people keep their things.
type Folder struct {
	Name string `json:"name"`
	Path string `json:"path"`
}

// Drive is somewhere a backup could go.
type Drive struct {
	Name  string `json:"name"`
	Path  string `json:"path"`
	Store string `json:"store"` // a folder that is free to use for a backup
	Main  bool   `json:"main"`  // the drive this computer runs from
}

// Home is where a person looks for their own folders: their home folder, or a
// phone's shared storage.
func Home() (string, error) { return personal() }

// Folders lists the usual personal folders that exist here.
func Folders() []Folder {
	out := []Folder{}
	own, err := personal()
	if err != nil {
		return out
	}
	for _, name := range folderNames {
		// Windows often moves these into OneDrive.
		for _, root := range []string{os.Getenv("OneDrive"), own} {
			if root == "" {
				continue
			}
			path := filepath.Join(root, name)
			if info, err := os.Stat(path); err == nil && info.IsDir() {
				out = append(out, Folder{name, path})
				break
			}
		}
	}
	return out
}

// Drives lists drives, other drives first, with a backup folder for a person.
func Drives(person string) []Drive {
	out := []Drive{}
	folder := "Ownbook backup " + plain(person)
	for _, path := range drives() {
		out = append(out, Drive{Name: driveName(path), Path: path, Store: unused(filepath.Join(path, folder))})
	}
	if own, err := roomy(); err == nil {
		out = append(out, Drive{Name: thisComputer, Path: own, Store: unused(filepath.Join(own, folder)), Main: true})
	}
	return out
}

// plain keeps only characters that are safe in a folder name.
func plain(name string) string {
	name = strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == ' ' || r == '-' {
			return r
		}
		return -1
	}, name)
	r := []rune(strings.TrimSpace(name))
	if len(r) == 0 {
		return "mine"
	}
	return strings.TrimSpace(string(r[:min(len(r), 40)]))
}

func unused(path string) string {
	for n := 1; n < 100; n++ {
		try := path
		if n > 1 {
			try += " " + strconv.Itoa(n)
		}
		if entries, err := os.ReadDir(try); os.IsNotExist(err) || err == nil && len(entries) == 0 {
			return try
		}
	}
	return path
}

// shareName turns \\nas\photos, //nas/photos or nas:/photos into "photos on nas".
func shareName(address string) string {
	parts := strings.FieldsFunc(address, func(r rune) bool { return r == '/' || r == '\\' })
	if len(parts) < 2 {
		return address
	}
	server := strings.TrimSuffix(parts[0], ":")
	server = server[strings.LastIndex(server, "@")+1:] // leave out a user's name
	return parts[len(parts)-1] + " on " + server
}

// mounted lists the folders inside the places where drives appear.
func mounted(parents ...string) []string {
	out := []string{}
	for _, parent := range parents {
		entries, err := os.ReadDir(parent)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if e.IsDir() {
				out = append(out, filepath.Join(parent, e.Name()))
			}
		}
	}
	slices.Sort(out)
	return out
}

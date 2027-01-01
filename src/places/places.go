// Package places finds the folders and drives people usually want, so that
// nobody has to type a path.
package places

import (
	"cmp"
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
	Name   string `json:"name"`
	Path   string `json:"path"`
	Store  string `json:"store"`  // a folder that is free to use for a backup
	Folder string `json:"folder"` // for everyone's backups
	Main   bool   `json:"main"`   // the drive this computer runs from
	Free   int64  `json:"free"`   // bytes, 0 if it is not known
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

// littleRoom is too little for anyone's photos.
const littleRoom = 20 << 30

// Drives lists drives with a backup folder for a person, best choice first:
// another drive than the one the computer runs from, with the most room.
func Drives(person string) []Drive {
	out := []Drive{}
	folder := "YourBook backup " + plain(person)
	add := func(name, path string, main bool) {
		free, _ := Free(path) // 0 if it is not known
		out = append(out, Drive{Name: name, Path: path, Folder: filepath.Join(path, boxFolder), Store: unused(filepath.Join(path, folder)), Main: main, Free: free})
	}
	for _, path := range drives() {
		add(driveName(path), path, false)
	}
	if own, err := roomy(); err == nil {
		add(thisComputer, own, true)
	}
	rank := func(d Drive) int {
		switch {
		case d.Free < littleRoom:
			return 2
		case d.Main:
			return 1
		}
		return 0
	}
	slices.SortStableFunc(out, func(a, b Drive) int { return cmp.Or(cmp.Compare(rank(a), rank(b)), cmp.Compare(b.Free, a.Free)) })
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

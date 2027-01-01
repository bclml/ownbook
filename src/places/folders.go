package places

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// boxFolder is where backups go on a drive unless someone chooses a folder.
const boxFolder = "YourBook"

// Inside is a free folder for a person inside another one. Taken lists folders
// that are spoken for but not made yet.
func Inside(folder, person string, taken []string) string {
	for n := 1; ; n++ {
		name := plain(person)
		if n > 1 {
			name += " " + strconv.Itoa(n)
		}
		path := filepath.Join(folder, name)
		if slices.ContainsFunc(taken, func(t string) bool { return strings.EqualFold(t, path) }) {
			continue
		}
		if entries, err := os.ReadDir(path); n >= 100 || os.IsNotExist(err) || err == nil && len(entries) == 0 {
			return path
		}
	}
}

// Look is what is in a folder, for choosing one.
type Look struct {
	Path    string   `json:"path"`   // "" for the list of drives
	Parent  string   `json:"parent"` // "" goes back to the drives
	Top     bool     `json:"top"`    // a whole drive
	Folders []Folder `json:"folders"`
	Free    []int64  `json:"free"` // of each drive
}

// In lists the folders in a folder, or the drives if path is "".
func In(path string) (Look, error) {
	look := Look{Folders: []Folder{}}
	if path == "" {
		for _, d := range Drives("") {
			look.Folders = append(look.Folders, Folder{d.Name, d.Path})
			look.Free = append(look.Free, d.Free)
		}
		return look, nil
	}
	if !filepath.IsAbs(path) {
		return look, errors.New("choose a folder")
	}
	look.Path = filepath.Clean(path)
	entries, err := os.ReadDir(look.Path)
	if err != nil {
		return look, errors.New("this folder can't be opened")
	}
	for _, d := range Drives("") {
		look.Top = look.Top || strings.EqualFold(filepath.Clean(d.Path), look.Path)
	}
	if !look.Top {
		look.Parent = filepath.Dir(look.Path)
	}
	for _, e := range entries {
		if e.IsDir() && !hidden(e) {
			look.Folders = append(look.Folders, Folder{e.Name(), filepath.Join(look.Path, e.Name())})
		}
	}
	slices.SortFunc(look.Folders, func(a, b Folder) int { return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)) })
	return look, nil
}

func hidden(e os.DirEntry) bool {
	name := e.Name()
	return strings.HasPrefix(name, ".") || strings.HasPrefix(name, "$") || name == "System Volume Information" || name == "lost+found"
}

// New makes a folder inside another one.
func New(in, name string) (string, error) {
	name = strings.TrimSpace(name)
	if !filepath.IsAbs(in) || name == "" || name != plain(name) {
		return "", errors.New("use only letters, numbers, spaces and - in the name")
	}
	path := filepath.Join(in, name)
	if err := os.Mkdir(path, 0o700); err != nil {
		return "", errors.New("the folder can't be made here")
	}
	return path, nil
}

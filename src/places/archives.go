package places

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Archive is a download from a site, which can be in several parts.
type Archive struct {
	Name  string    `json:"name"`
	Site  string    `json:"site"` // empty if its name doesn't say
	Paths []string  `json:"paths"`
	Size  int64     `json:"size"`
	Time  time.Time `json:"time"`
}

var (
	partNumber = regexp.MustCompile(`(?i)[-_]\d{1,3}\.zip$`)
	reddit     = regexp.MustCompile(`(?i)^export_.+_\d{8}`)
	sites      = map[string]string{"takeout-": "Google", "facebook-": "Facebook", "instagram-": "Instagram", "tiktok": "TikTok", "twitter-": "X"}
)

// Archives lists zip files among the downloads, newest first.
func Archives() []Archive {
	out := []Archive{}
	own, err := os.UserHomeDir()
	if err != nil {
		return out
	}
	byName := map[string]*Archive{}
	for _, folder := range []string{"Downloads", "Desktop"} {
		dir := filepath.Join(own, folder)
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			info, err := e.Info()
			if err != nil || !info.Mode().IsRegular() || !strings.EqualFold(filepath.Ext(e.Name()), ".zip") {
				continue
			}
			site := ""
			for start, name := range sites {
				if strings.HasPrefix(strings.ToLower(e.Name()), start) {
					site = name
				}
			}
			if reddit.MatchString(e.Name()) {
				site = "Reddit"
			}
			name := strings.TrimSuffix(e.Name(), filepath.Ext(e.Name()))
			if site == "Google" { // large ones end in -001, -002 and so on
				name = partNumber.ReplaceAllString(e.Name(), "")
			}
			a := byName[dir+name]
			if a == nil {
				a = &Archive{Name: name, Site: site}
				byName[dir+name] = a
			}
			a.Paths = append(a.Paths, filepath.Join(dir, e.Name()))
			a.Size += info.Size()
			if info.ModTime().After(a.Time) {
				a.Time = info.ModTime()
			}
		}
	}
	for _, a := range byName {
		out = append(out, *a)
	}
	slices.SortFunc(out, func(a, b Archive) int {
		if (a.Site == "") != (b.Site == "") { // ones we know come first
			if a.Site == "" {
				return 1
			}
			return -1
		}
		return b.Time.Compare(a.Time)
	})
	return out[:min(len(out), 12)]
}

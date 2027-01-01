// Package library shows everything a person has, from every computer and every
// imported archive, as one collection sorted by date.
package library

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/bclml/yourbook/src/archive"
	"github.com/bclml/yourbook/src/backup"
	"github.com/bclml/yourbook/src/media"
	"github.com/bclml/yourbook/src/servers"
)

// Item is one photo, video or document, however many copies of it there are.
type Item struct {
	ID          string     `json:"id"`
	Name        string     `json:"name"`
	Kind        media.Kind `json:"kind"`
	Size        int64      `json:"size"`
	Date        time.Time  `json:"date"`
	Description string     `json:"description,omitempty"`
	Albums      []string   `json:"albums,omitempty"`
	From        []string   `json:"from"`
	Latitude    float64    `json:"latitude,omitempty"`
	Longitude   float64    `json:"longitude,omitempty"`
	// Linked means the only copy YourBook knows of is on a server. It is not
	// in the backup.
	Linked bool `json:"linked,omitempty"`
	// Versions are other copies of a photo that only look the same.
	Versions []Version `json:"versions,omitempty"`
	// Song is what a music file says about itself.
	Song *media.Song `json:"song,omitempty"`

	file  backup.File
	on    string // the server's folder, if linked
	there servers.File
	exact bool // the date is when it was made, not when a copy was saved
	find  string
}

// File is the stored content.
func (i *Item) File() backup.File { return i.file }

// OnServer says where the content is, if it is not in the backup.
func (i *Item) OnServer() (folder string, f servers.File, linked bool) {
	return i.on, i.there, i.Linked
}

// Path is the name the file was kept under.
func (i *Item) Path() string {
	if i.Linked {
		return i.there.Path
	}
	return i.file.Path
}

// Server is a folder whose files are shown but not copied.
type Server struct {
	Name, Folder string
	Files        []servers.File
}

// Library is a person's whole collection at one moment.
type Library struct {
	items []*Item // newest first
	byID  map[string]*Item
	seen  map[looks]*Item // every copy
}

// HomeName is what the box's own computer is called.
const HomeName = "This box"

// Build makes one collection. Exact copies become one item, which keeps the
// best of what each copy knew. Known is what was learned about items so far.
func Build(snaps []backup.Snapshot, linked []Server, known map[string]Fact) *Library {
	l := &Library{byID: map[string]*Item{}, seen: map[looks]*Item{}}
	for _, s := range snaps {
		from := cmp.Or(s.Import, s.Computer, HomeName)
		for _, f := range s.Files {
			if f.Size == 0 || s.Import != "" && archive.Hidden(f.Path) {
				continue
			}
			l.add(f, from, s.Import != "")
		}
	}
	l.addServers(linked)
	l.stack(known)
	for _, i := range l.items {
		words := append([]string{i.Name, i.Description, i.Date.Format("2006-01-02 January 2006")}, i.Albums...)
		for _, v := range i.Versions {
			words = append(words, v.Name)
		}
		if i.Song = known[i.ID].Song; i.Song != nil {
			words = append(words, i.Song.Title, i.Song.Artist, i.Song.Album)
		}
		i.find = strings.ToLower(strings.Join(append(words, i.From...), "\n")) + "\n" + known[i.ID].Words
	}
	slices.SortFunc(l.items, func(a, b *Item) int {
		return cmp.Or(b.Date.Compare(a.Date), cmp.Compare(a.Name, b.Name), cmp.Compare(a.ID, b.ID))
	})
	return l
}

// idOf names an item by its content. The kind is part of it, so that a renamed
// copy can't be shown as something it isn't.
func idOf(f backup.File) string {
	h := sha256.New()
	for _, p := range f.Pieces {
		h.Write([]byte(p))
	}
	return string(media.KindOf(path.Base(f.Path))) + "-" + hex.EncodeToString(h.Sum(nil)[:16])
}

// IDOf gives the ID of a file's content.
func (l *Library) IDOf(f backup.File) string { return idOf(f) }

func (l *Library) add(f backup.File, from string, imported bool) {
	name := path.Base(f.Path)
	kind, id := media.KindOf(name), idOf(f)
	i, ok := l.byID[id]
	if !ok {
		i = &Item{ID: id, Name: name, Kind: kind, Size: f.Size, file: f}
		l.byID[id] = i
		l.items = append(l.items, i)
	}
	l.seen[looksOf(f.Path, f.Size, f.Modified)] = i
	date, exact := f.Taken, !f.Taken.IsZero()
	if !exact {
		date = f.Modified
	}
	// A date from the camera or a site beats a file date, and the earliest
	// file date is the closest to the original.
	if i.Date.IsZero() || exact && !i.exact || exact == i.exact && date.Before(i.Date) {
		i.Date, i.exact = date, exact
	}
	if !slices.Contains(i.From, from) {
		i.From = append(i.From, from)
	}
	if a := f.About; a != nil {
		if imported && a.Title != "" && !ok {
			i.Name = a.Title
		}
		i.Description = cmp.Or(i.Description, a.Description)
		if i.Latitude == 0 && i.Longitude == 0 {
			i.Latitude, i.Longitude = a.Latitude, a.Longitude
		}
		for _, album := range a.Albums {
			if !slices.Contains(i.Albums, album) {
				i.Albums = append(i.Albums, album)
			}
		}
	}
}

// ServerID names a file on a server. A changed file gets a new name, so an old
// small picture is never shown for it.
func ServerID(folder string, f servers.File) string {
	sum := sha256.Sum256([]byte(strings.Join([]string{folder, f.Path, strconv.FormatInt(f.Size, 10), f.Modified.Format(time.RFC3339Nano)}, "\x00")))
	return string(media.KindOf(f.Path)) + "-s" + hex.EncodeToString(sum[:16])
}

// looks is how a copy on a server is recognised without reading all of it. It
// only decides what is shown once; nothing is ever deleted because of it.
type looks struct {
	name string
	size int64
	time int64 // some drives round to 2 seconds
}

func looksOf(file string, size int64, modified time.Time) looks {
	return looks{strings.ToLower(path.Base(file)), size, modified.Unix() / 2}
}

func (l *Library) addServers(linked []Server) {
	for _, s := range linked {
		for _, f := range s.Files {
			key := looksOf(f.Path, f.Size, f.Modified)
			if i, ok := l.seen[key]; ok {
				if !slices.Contains(i.From, s.Name) {
					i.From = append(i.From, s.Name)
				}
				continue
			}
			i := &Item{
				ID: ServerID(s.Folder, f), Name: path.Base(f.Path), Kind: media.KindOf(f.Path), Size: f.Size,
				Date: f.Modified, From: []string{s.Name}, Linked: true, on: s.Folder, there: f,
			}
			if !f.Taken.IsZero() {
				i.Date = f.Taken
			}
			// Folders on a server are usually how people sorted their photos.
			if dir := path.Base(path.Dir(f.Path)); dir != "." && (i.Kind == media.Photo || i.Kind == media.Video) {
				i.Albums = []string{dir}
			}
			l.seen[key], l.byID[i.ID] = i, i
			l.items = append(l.items, i)
		}
	}
}

// Item finds one item.
func (l *Library) Item(id string) (*Item, bool) {
	i, ok := l.byID[id]
	return i, ok
}

// Query chooses part of a library. Empty fields leave nothing out.
type Query struct {
	Kind, Album, From, Words string
	Skip, Limit              int
}

// Answer is one page of results, with the choices for narrowing them.
type Answer struct {
	Items  []*Item            `json:"items"`
	Total  int                `json:"total"`
	Counts map[media.Kind]int `json:"counts"` // of everything
	Albums []string           `json:"albums"`
	From   []string           `json:"from"`
}

const maxPage = 300

// Find answers a query.
func (l *Library) Find(q Query) Answer {
	out := Answer{Items: []*Item{}, Counts: map[media.Kind]int{}, Albums: []string{}, From: []string{}}
	albums, from := map[string]bool{}, map[string]bool{}
	words := strings.Fields(strings.ToLower(q.Words))
	limit := min(max(q.Limit, 1), maxPage)
	for _, i := range l.items {
		out.Counts[i.Kind]++
		for _, a := range i.Albums {
			albums[a] = true
		}
		for _, f := range i.From {
			from[f] = true
		}
		if q.Kind != "" && string(i.Kind) != q.Kind || q.Kind == "" && i.Kind == media.Other ||
			q.Album != "" && !slices.Contains(i.Albums, q.Album) || q.From != "" && !slices.Contains(i.From, q.From) ||
			slices.ContainsFunc(words, func(w string) bool { return !strings.Contains(i.find, w) }) {
			continue
		}
		if out.Total >= q.Skip && len(out.Items) < limit {
			out.Items = append(out.Items, i)
		}
		out.Total++
	}
	for a := range albums {
		out.Albums = append(out.Albums, a)
	}
	for f := range from {
		out.From = append(out.From, f)
	}
	slices.Sort(out.Albums)
	slices.Sort(out.From)
	return out
}

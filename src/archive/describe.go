package archive

import (
	"context"
	"encoding/json"
	"io"
	"maps"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/bclml/yourbook/src/backup"
)

type known struct {
	backup.About
	taken time.Time
}

func (k known) empty() bool {
	return k.Title == "" && k.Description == "" && len(k.Albums) == 0 && k.Latitude == 0 && k.Longitude == 0
}

// describe reads the archive's own notes about its files.
func (r *reading) describe(ctx context.Context) map[string]known {
	out := map[string]known{}
	albums := map[string]string{} // by folder
	inFolder := map[string][]string{}
	for _, e := range r.entries {
		if !Hidden(e.name) {
			inFolder[path.Dir(e.name)] = append(inFolder[path.Dir(e.name)], e.name)
		}
	}
	for _, e := range r.entries {
		if ctx.Err() != nil || !strings.EqualFold(path.Ext(e.name), ".json") || e.size > maxNotes {
			continue
		}
		data, err := readAll(e)
		if err != nil {
			continue // reported when the file itself is brought in
		}
		if r.report.Site != "Google" {
			var any any
			if json.Unmarshal(data, &any) == nil {
				r.meta(any, "", out, 0)
			}
			continue
		}
		var g googleNote
		if json.Unmarshal(data, &g) != nil {
			continue
		}
		if g.Taken.Seconds == "" {
			if g.Title != "" && !yearFolder.MatchString(g.Title) {
				albums[path.Dir(e.name)] = g.Title
			}
			continue
		}
		if name := describedBy(e.name, inFolder[path.Dir(e.name)]); name != "" {
			out[name] = g.known()
		}
	}
	if r.report.Site == "Google" {
		shareNotes(out, inFolder)
	}
	for folder, title := range albums {
		for _, name := range inFolder[folder] {
			k := out[name]
			k.Albums = append(k.Albums, title)
			out[name] = k
		}
	}
	return out
}

func readAll(e entry) ([]byte, error) {
	in, err := e.open()
	if err != nil {
		return nil, err
	}
	defer in.Close()
	return io.ReadAll(io.LimitReader(in, maxNotes))
}

var yearFolder = regexp.MustCompile(`^Photos from \d{4}$`)

type googleNote struct {
	Title       string `json:"title"`
	Description string `json:"description"`
	Taken       struct {
		Seconds string `json:"timestamp"`
	} `json:"photoTakenTime"`
	Place struct {
		Latitude  float64 `json:"latitude"`
		Longitude float64 `json:"longitude"`
	} `json:"geoData"`
}

func (g googleNote) known() known {
	return known{backup.About{
		Title: g.Title, Description: g.Description, Latitude: g.Place.Latitude, Longitude: g.Place.Longitude,
	}, seconds(g.Taken.Seconds)}
}

func seconds(text string) time.Time {
	n, err := strconv.ParseInt(text, 10, 64)
	if err != nil {
		return time.Time{}
	}
	return instant(n)
}

// instant ignores dates no one could mean, which would break the sorting.
func instant(n int64) time.Time {
	if n == 0 || n < -3_000_000_000 || n > 7_000_000_000 {
		return time.Time{}
	}
	return time.Unix(n, 0).UTC()
}

const (
	noteSuffix = ".supplemental-metadata"
	// Google cuts long names, so that the start is all there is to go by.
	cutLength = 40
)

var copyNumber = regexp.MustCompile(`\(\d+\)$`)

// describedBy finds the photo a Google note is about. The note for IMG(1).jpg
// is called IMG.jpg(1).json or IMG.jpg.supplemental-metadata(1).json, and any
// of it can be cut short.
func describedBy(note string, files []string) string {
	dir, base := path.Split(note)
	base = strings.TrimSuffix(base, path.Ext(base))
	number := copyNumber.FindString(base)
	base = strings.TrimSuffix(base, number)
	numbered := func(name string) string {
		ext := path.Ext(name)
		return dir + strings.TrimSuffix(name, ext) + number + ext
	}
	tries := []string{base}
	if dot := strings.LastIndex(base, "."); dot > 0 && strings.HasPrefix(noteSuffix, base[dot:]) {
		tries = append(tries, base[:dot])
	}
	for _, try := range tries {
		if name := numbered(try); slices.Contains(files, name) {
			return name
		}
	}
	for _, try := range tries {
		if len(try) < cutLength {
			continue
		}
		for _, name := range files {
			stem := strings.TrimSuffix(path.Base(name), path.Ext(name))
			if copyNumber.FindString(stem) == number && strings.HasPrefix(path.Base(name), try) {
				return name
			}
		}
	}
	return ""
}

// shareNotes covers edited copies and the short videos of moving photos, which
// have no note of their own.
func shareNotes(out map[string]known, inFolder map[string][]string) {
	for _, files := range inFolder {
		byStem := map[string]string{}
		for _, name := range files {
			if _, ok := out[name]; ok {
				byStem[strings.TrimSuffix(name, path.Ext(name))] = name
			}
		}
		for _, name := range files {
			if _, ok := out[name]; ok {
				continue
			}
			stem := strings.TrimSuffix(name, path.Ext(name))
			from, ok := byStem[stem]
			if dash := strings.LastIndex(stem, "-"); !ok && dash > 0 {
				// "-edited" is translated into the owner's language.
				number := copyNumber.FindString(stem)
				from, ok = byStem[stem[:dash]+number]
			}
			if ok {
				k := out[from]
				k.Title, k.Albums = "", slices.Clone(k.Albums)
				out[name] = k
			}
		}
	}
}

const maxDepth = 40

// meta walks the notes of Facebook and Instagram. Both describe a photo with an
// object that has its file's address and date, somewhere inside many layouts.
func (r *reading) meta(v any, album string, out map[string]known, depth int) {
	if depth > maxDepth {
		return
	}
	switch v := v.(type) {
	case []any:
		for _, each := range v {
			r.meta(each, album, out, depth+1)
		}
	case map[string]any:
		if _, isAlbum := v["photos"].([]any); isAlbum {
			if name := words(v["name"]); name != "" {
				album = name
			}
		}
		if uri, ok := v["uri"].(string); ok {
			if name := r.find(uri); name != "" {
				out[name] = out[name].with(v, album)
			}
		}
		for _, key := range slices.Sorted(maps.Keys(v)) {
			r.meta(v[key], album, out, depth+1)
		}
	}
}

func (k known) with(v map[string]any, album string) known {
	if n, ok := v["creation_timestamp"].(float64); ok && k.taken.IsZero() {
		k.taken = instant(int64(n))
	}
	if k.Description == "" {
		if k.Description = words(v["description"]); k.Description == "" {
			k.Description = words(v["title"])
		}
	}
	if album != "" && !slices.Contains(k.Albums, album) {
		k.Albums = append(k.Albums, album)
	}
	return k
}

// find looks up an address, which may leave out the archive's top folders.
func (r *reading) find(uri string) string {
	uri = strings.TrimPrefix(path.Clean("/"+uri), "/")
	if _, ok := r.byName[uri]; ok {
		return uri
	}
	if r.byEnd == nil {
		r.byEnd = map[string]string{}
		for name := range r.byName {
			for rest := name; ; {
				_, after, ok := strings.Cut(rest, "/")
				if !ok {
					break
				}
				rest = after
				if strings.Contains(rest, "/") { // a bare file name could be anyone's
					r.byEnd[rest] = name
				}
			}
		}
	}
	return r.byEnd[uri]
}

// words repairs Meta's text, where every byte was written as its own letter.
func words(v any) string {
	s, _ := v.(string)
	raw := make([]byte, 0, len(s))
	for _, c := range s {
		if c > 0xff {
			return s
		}
		raw = append(raw, byte(c))
	}
	if utf8.Valid(raw) {
		return string(raw)
	}
	return s
}

// dateInName reads the time out of X's numbering of posts.
func dateInName(site, name string) time.Time {
	if site != "X" || !strings.Contains(path.Dir(name), "media") {
		return time.Time{}
	}
	number, _, _ := strings.Cut(path.Base(name), "-")
	id, err := strconv.ParseInt(number, 10, 64)
	if err != nil || id < 1<<40 {
		return time.Time{}
	}
	return time.UnixMilli(id>>22 + 1288834974657).UTC()
}

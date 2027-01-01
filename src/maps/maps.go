package maps

import (
	"bufio"
	"cmp"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/bclml/yourbook/src/store"
)

// Map is one that the household has.
type Map struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Size   int64  `json:"size"`
	Box    Box    `json:"box"`
	Detail int    `json:"detail"`
	Vector bool   `json:"vector"`
	Find   bool   `json:"find"` // its names can be searched
}

// Progress is how far a download is.
type Progress struct {
	Name    string  `json:"name,omitempty"`
	Step    string  `json:"step,omitempty"` // looking, downloading, names
	Part    float64 `json:"part"`
	Problem string  `json:"problem,omitempty"`
}

type have struct {
	Map
	path string
	file *os.File
	pack *pack
}

// Shelf holds the maps of everyone who uses the box. Maps aren't private, so
// they are not locked.
type Shelf struct {
	dir  string
	mu   sync.Mutex
	maps map[string]*have
	now  Progress
	stop context.CancelFunc
}

const (
	kind     = ".pmtiles"
	nameFile = "names.json"
	nameKind = ".names"
)

// Open finds the maps in a folder. People may put files there themselves.
func Open(dir string) *Shelf {
	s := &Shelf{dir: dir, maps: map[string]*have{}}
	s.Look()
	return s
}

// Look finds maps that were added or removed by hand.
func (s *Shelf) Look() {
	s.mu.Lock()
	defer s.mu.Unlock()
	names := map[string]string{}
	if data, err := os.ReadFile(filepath.Join(s.dir, nameFile)); err == nil {
		_ = json.Unmarshal(data, &names) // then the file names are shown
	}
	files, _ := filepath.Glob(filepath.Join(s.dir, "*"+kind))
	here := map[string]bool{}
	for _, path := range files {
		id := strings.TrimSuffix(filepath.Base(path), kind)
		here[id] = true
		if s.maps[id] != nil {
			continue
		}
		f, err := os.Open(path)
		if err != nil {
			continue
		}
		p, err := open(f)
		info, err2 := f.Stat()
		if err != nil || err2 != nil {
			f.Close()
			continue
		}
		_, err = os.Stat(path + nameKind)
		s.maps[id] = &have{Map{id, cmp.Or(names[id], id), info.Size(), p.h.box, int(p.h.max), p.h.kind == vector, err == nil}, path, f, p}
	}
	for id, m := range s.maps {
		if !here[id] {
			m.file.Close()
			delete(s.maps, id)
		}
	}
}

// List gives the maps, and what is being downloaded.
func (s *Shelf) List() ([]Map, Progress) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []Map{}
	for _, m := range s.maps {
		out = append(out, m.Map)
	}
	slices.SortFunc(out, func(a, b Map) int { return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)) })
	return out, s.now
}

// Tile gives one tile from the smallest map that has it. It is empty if none
// does.
func (s *Shelf) Tile(z, x, y uint32) ([]byte, error) {
	if z > 22 || x>>z > 0 || y>>z > 0 {
		return nil, errors.New("no such place")
	}
	s.mu.Lock()
	all := []*have{}
	for _, m := range s.maps {
		if m.Vector {
			all = append(all, m)
		}
	}
	s.mu.Unlock()
	slices.SortFunc(all, func(a, b *have) int { return cmp.Compare(a.Size, b.Size) })
	for _, m := range all {
		if data, err := m.pack.tile(z, x, y); err == nil && len(data) > 0 {
			return data, nil
		}
	}
	return nil, nil
}

// Size tells how much a region would be, before it is downloaded.
func (s *Shelf) Tiles(b Box, detail int) (int, error) {
	ids, err := b.tiles(uint32(max(0, min(detail, most))))
	return len(ids), err
}

// Fetch downloads a region in the background.
func (s *Shelf) Fetch(ctx context.Context, name string, b Box, detail int) error {
	name = strings.TrimSpace(name)
	if name == "" || utf8.RuneCountInString(name) > 100 {
		return errors.New("give the map a name")
	}
	if _, err := s.Tiles(b, detail); err != nil {
		return err
	}
	if err := os.MkdirAll(s.dir, 0o755); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stop != nil {
		return errors.New("a map is being downloaded already")
	}
	ctx, stop := context.WithCancel(ctx)
	s.stop, s.now = stop, Progress{Name: name, Step: "looking"}
	go func() {
		err := s.fetch(ctx, name, b, uint32(max(0, min(detail, most))))
		stop()
		s.mu.Lock()
		s.stop, s.now = nil, Progress{}
		if err != nil && !errors.Is(err, context.Canceled) {
			s.now = Progress{Name: name, Problem: err.Error()}
		}
		s.mu.Unlock()
		s.Look()
	}()
	return nil
}

func (s *Shelf) tell(step string, part float64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.now.Step, s.now.Part = step, part
}

func (s *Shelf) fetch(ctx context.Context, name string, b Box, detail uint32) error {
	from, err := newest(ctx)
	if err != nil {
		return err
	}
	id := strings.ToLower(strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' {
			return r
		}
		return '-'
	}, name))
	path := filepath.Join(s.dir, id+kind)
	for n := 2; ; n++ {
		if _, err := os.Stat(path); err != nil {
			break
		}
		path = filepath.Join(s.dir, id+"-"+strconv.Itoa(n)+kind)
	}
	if err := extract(ctx, from, b, detail, path, s.tell); err != nil {
		return err
	}
	if err := s.name(strings.TrimSuffix(filepath.Base(path), kind), name); err != nil {
		return err
	}
	return s.index(ctx, path)
}

func (s *Shelf) index(ctx context.Context, path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	p, err := open(f)
	if err != nil {
		return err
	}
	return index(ctx, p, path+nameKind, func(part float64) { s.tell("names", part) })
}

func (s *Shelf) name(id, name string) error {
	names, file := map[string]string{}, filepath.Join(s.dir, nameFile)
	if data, err := os.ReadFile(file); err == nil {
		_ = json.Unmarshal(data, &names)
	}
	if names[id] = name; name == "" {
		delete(names, id)
	}
	data, err := json.Marshal(names)
	if err != nil {
		return err
	}
	return store.Replace(file, data)
}

// Stop ends a download.
func (s *Shelf) Stop() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stop != nil {
		s.stop()
	}
	s.now.Problem = ""
}

// Drop deletes a map.
func (s *Shelf) Drop(id string) error {
	s.mu.Lock()
	m := s.maps[id]
	if m == nil {
		s.mu.Unlock()
		return errors.New("that map is gone")
	}
	delete(s.maps, id)
	s.mu.Unlock()
	err := errors.Join(m.file.Close(), os.Remove(m.path), s.name(id, ""))
	if m.Find {
		err = errors.Join(err, os.Remove(m.path+nameKind))
	}
	return err
}

// Spot is a place on the map.
type Spot struct {
	Name string  `json:"name"`
	Kind string  `json:"kind"`
	Lon  float64 `json:"lon"`
	Lat  float64 `json:"lat"`
}

// Find looks for names. Near is where the person is looking, as lon and lat.
func (s *Shelf) Find(typed string, near [2]float64) []Spot {
	words := strings.Fields(strings.ToLower(typed))
	out := []Spot{}
	if len(words) == 0 || len(typed) > 200 {
		return out
	}
	s.mu.Lock()
	files := []string{}
	for _, m := range s.maps {
		if m.Find {
			files = append(files, m.path+nameKind)
		}
	}
	s.mu.Unlock()
	rank := func(p Spot) float64 {
		d := math.Hypot(p.Lat-near[1], (p.Lon-near[0])*math.Cos(near[1]*math.Pi/180)) * 111 // km
		if strings.EqualFold(p.Name, strings.TrimSpace(typed)) {
			d -= 200
		}
		switch p.Kind {
		case "locality", "city", "town", "village":
			d -= 100
		}
		return d
	}
	for _, file := range files {
		_ = eachLine(file, func(line string) { // a damaged list only finds less
			name, rest, _ := strings.Cut(line, "\t")
			low := strings.ToLower(name)
			for _, w := range words {
				if !strings.Contains(low, w) {
					return
				}
			}
			p := strings.Split(rest, "\t")
			if len(p) != 3 {
				return
			}
			lon, err1 := strconv.ParseFloat(p[1], 64)
			lat, err2 := strconv.ParseFloat(p[2], 64)
			if err1 == nil && err2 == nil {
				out = append(out, Spot{name, p[0], lon, lat})
			}
			if len(out) > 4000 {
				slices.SortFunc(out, func(a, b Spot) int { return cmp.Compare(rank(a), rank(b)) })
				out = out[:100]
			}
		})
	}
	slices.SortFunc(out, func(a, b Spot) int { return cmp.Compare(rank(a), rank(b)) })
	return out[:min(len(out), 30)]
}

func eachLine(file string, do func(string)) error {
	f, err := os.Open(file)
	if err != nil {
		return err
	}
	defer f.Close()
	z, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	r := bufio.NewReader(z)
	for {
		line, err := r.ReadString('\n')
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		do(strings.TrimSuffix(line, "\n"))
	}
}

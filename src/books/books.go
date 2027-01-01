package books

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/bclml/yourbook/src/store"
)

const (
	kind     = ".zim"
	listFile = "books.json"
)

// Book is one that the household has.
type Book struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	About string `json:"about"`
	Date  string `json:"date"`
	Size  int64  `json:"size"`
	Path  string `json:"path"`
	Home  string `json:"home"` // address of its first page
}

// Found is an article.
type Found struct {
	Book  string `json:"book"`
	Title string `json:"title"`
	URL   string `json:"url"`
}

type have struct {
	Book
	zim  *zim
	file *os.File
}

// Shelf holds the books of everyone who uses the box.
type Shelf struct {
	dir   string
	mu    sync.Mutex
	books map[string]*have // by path
	paths []string         // of books elsewhere on this computer
}

// Open finds the books in a folder, and those that were added from elsewhere.
func Open(dir string) *Shelf {
	s := &Shelf{dir: dir, books: map[string]*have{}}
	if data, err := os.ReadFile(filepath.Join(dir, listFile)); err == nil {
		_ = json.Unmarshal(data, &s.paths) // then they have to be added again
	}
	s.Look()
	return s
}

var notID = regexp.MustCompile(`[^a-zA-Z0-9_.-]+`)

// Look finds books that were added or removed by hand.
func (s *Shelf) Look() {
	s.mu.Lock()
	defer s.mu.Unlock()
	files, _ := filepath.Glob(filepath.Join(s.dir, "*"+kind))
	files = append(files, s.paths...)
	for path, b := range s.books {
		if _, err := os.Stat(path); err != nil || !slices.Contains(files, path) {
			b.file.Close()
			delete(s.books, path)
		}
	}
	for _, path := range files {
		if s.books[path] == nil {
			if b, err := read(path); err == nil { // a damaged one isn't shown
				for first, n := b.ID, 2; s.book(b.ID) != nil; n++ { // the same name in another folder
					b.ID = fmt.Sprintf("%s-%d", first, n)
				}
				s.books[path] = b
			}
		}
	}
}

func read(path string) (*have, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	z, err := open(f)
	if err != nil {
		return nil, errors.Join(err, f.Close())
	}
	about := func(name string) string {
		i, _, err := z.find('M', name)
		if err != nil {
			return ""
		}
		data, err := z.data(i)
		if err != nil || len(data) > 1000 {
			return ""
		}
		return strings.ToValidUTF8(string(data), "")
	}
	id := strings.TrimSuffix(filepath.Base(path), kind)
	b := &have{Book{ID: notID.ReplaceAllString(id, "-"), Title: about("Title"), About: about("Description"), Date: about("Date"), Size: int64(z.size), Path: path}, z, f}
	if b.Title == "" {
		b.Title = id
	}
	if i, err := z.entry(z.home); err == nil {
		if i, err = z.follow(i); err == nil {
			b.Home = i.url
		}
	}
	return b, nil
}

// List gives the books.
func (s *Shelf) List() []Book {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []Book{}
	for _, b := range s.books {
		out = append(out, b.Book)
	}
	slices.SortFunc(out, func(a, b Book) int { return strings.Compare(strings.ToLower(a.Title), strings.ToLower(b.Title)) })
	return out
}

// Add uses a book from where it is on this computer.
func (s *Shelf) Add(path string) error {
	path = strings.Trim(strings.TrimSpace(path), `"`)
	if !filepath.IsAbs(path) || !strings.EqualFold(filepath.Ext(path), kind) {
		return errors.New("choose a file that ends in .zim")
	}
	b, err := read(path)
	if err != nil {
		return err
	}
	if err := b.file.Close(); err != nil {
		return err
	}
	s.mu.Lock()
	if !slices.Contains(s.paths, path) {
		s.paths = append(s.paths, path)
	}
	err = s.save()
	s.mu.Unlock()
	s.Look()
	return err
}

func (s *Shelf) save() error { // the caller holds mu
	data, err := json.Marshal(s.paths)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(s.dir, 0o755); err != nil {
		return err
	}
	return store.Replace(filepath.Join(s.dir, listFile), data)
}

// Remove takes a book off the shelf. The file stays where it is.
func (s *Shelf) Remove(id string) error {
	s.mu.Lock()
	b := s.book(id)
	if b == nil {
		s.mu.Unlock()
		return errors.New("that book is gone")
	}
	n := slices.Index(s.paths, b.Path)
	if n < 0 {
		s.mu.Unlock()
		return errors.New("this book is in YourBook's own folder. Delete the file there: " + b.Path)
	}
	s.paths = slices.Delete(s.paths, n, n+1)
	err := s.save()
	s.mu.Unlock()
	s.Look()
	return err
}

func (s *Shelf) book(id string) *have { // the caller holds mu
	for _, b := range s.books {
		if b.ID == id {
			return b
		}
	}
	return nil
}

// Page opens a page or picture of a book.
func (s *Shelf) Page(id, url string) (kind string, in io.ReadSeeker, err error) {
	s.mu.Lock()
	b := s.book(id)
	s.mu.Unlock()
	if b == nil {
		return "", nil, errors.New("that book is gone")
	}
	i, _, err := b.zim.find(b.zim.articles(), url)
	if err != nil && !b.zim.newStyle && len(url) > 2 && url[1] == '/' { // old books name the part: I/picture.png
		i, _, err = b.zim.find(url[0], url[2:])
	}
	if err != nil {
		return "", nil, err
	}
	if i, err = b.zim.follow(i); err != nil {
		return "", nil, err
	}
	in, err = b.zim.reader(i)
	return i.kind, in, err
}

// Find looks for articles whose title starts with the words, in every book.
func (s *Shelf) Find(typed string) []Found {
	out := []Found{}
	if len(typed) > 200 {
		return out
	}
	s.mu.Lock()
	all := []*have{}
	for _, b := range s.books {
		all = append(all, b)
	}
	s.mu.Unlock()
	slices.SortFunc(all, func(a, b *have) int { return strings.Compare(a.Title, b.Title) })
	for _, b := range all {
		for _, i := range b.zim.search(typed, 20) {
			out = append(out, Found{b.ID, i.title, i.url})
		}
	}
	return out
}
